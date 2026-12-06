package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/internal/stack"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/gorilla/websocket"
)

func isExpectedDisconnect(err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived, websocket.CloseAbnormalClosure) {
		return true
	}
	errStr := strings.ToLower(err.Error())
	return strings.Contains(errStr, "broken pipe") ||
		strings.Contains(errStr, "connection reset by peer") ||
		strings.Contains(errStr, "use of closed network connection") ||
		strings.Contains(errStr, "close sent") ||
		strings.Contains(errStr, "closed by client")
}

func (a *Agent) websocketUpgrader() *websocket.Upgrader {
	return &websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool {
			return websocketOriginAllowed(r, a.cfg.TrustedOrigins)
		},
	}
}

type WSWriter struct {
	Conn *websocket.Conn
}

func (w *WSWriter) Write(p []byte) (n int, err error) {
	err = w.Conn.WriteMessage(websocket.TextMessage, p)
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

type ExecMessage struct {
	Type string `json:"type"` // "input", "resize"
	Data string `json:"data,omitempty"`
	Rows int    `json:"rows,omitempty"`
	Cols int    `json:"cols,omitempty"`
}

func (a *Agent) detectContainerShell(ctx context.Context, containerID, preferred string) string {
	var candidates []string
	if preferred != "" && preferred != "auto" {
		// The shell value lands in exec Cmd argv; only the fixed allowlist is
		// accepted (also enforced at the API boundary in handleStreamExec).
		if !validateShellArg(preferred) {
			return ""
		}
		candidates = []string{preferred}
	} else {
		candidates = append([]string(nil), shellCandidates...)
	}

	for _, shellCmd := range candidates {
		probeConfig := types.ExecConfig{
			AttachStdout: false,
			AttachStderr: false,
			Tty:          false,
			Cmd:          []string{shellCmd, "-c", "exit 0"},
		}
		execResp, err := a.dockerClient().ContainerExecCreate(ctx, containerID, probeConfig)
		if err != nil {
			continue
		}

		probeCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		err = a.dockerClient().ContainerExecStart(probeCtx, execResp.ID, types.ExecStartCheck{})
		cancel()
		if err != nil {
			continue
		}

		inspect, err := a.dockerClient().ContainerExecInspect(ctx, execResp.ID)
		if err == nil && inspect.ExitCode == 0 {
			return shellCmd
		}
	}
	return ""
}

// handleStreamExec handles interactive container shell
func (a *Agent) handleStreamExec(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing container ID", http.StatusBadRequest)
		return
	}

	// Validate the shell parameter at the API boundary, before upgrading:
	// it lands in exec Cmd argv and must stay within the fixed allowlist.
	preferredShell := r.URL.Query().Get("shell")
	if !validateShellArg(preferredShell) {
		http.Error(w, "Invalid shell", http.StatusBadRequest)
		return
	}

	ws, err := a.websocketUpgrader().Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	// Client->agent frames are small input/resize JSON messages.
	ws.SetReadLimit(64 << 10)

	if _, err := a.dockerClient().ContainerInspect(context.Background(), id); err != nil {
		ws.WriteJSON(map[string]string{"error": "Container not found"})
		return
	}

	shellCmd := a.detectContainerShell(context.Background(), id, preferredShell)
	if shellCmd == "" {
		wsWriter := &WSWriter{Conn: ws}
		msg := "\r\n\x1b[1;33m[Conman] ⚠️ No Shell Found in Container\x1b[0m\r\n\r\n" +
			"\x1b[90mThis container appears to be built from a \x1b[1;37mscratch\x1b[0;90m or \x1b[1;37mdistroless\x1b[0;90m image without an internal shell (/bin/sh, /bin/bash, /bin/ash).\r\n\r\n" +
			"Interactive terminal sessions require an installed shell binary inside the container.\r\n" +
			"Containers packaging standalone static binaries (such as Dozzle, Traefik, or pure Go/Rust images) do not provide a shell.\x1b[0m\r\n\r\n"
		_, _ = wsWriter.Write([]byte(msg))
		return
	}

	execConfig := types.ExecConfig{
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Tty:          true,
		Cmd:          []string{shellCmd},
	}

	execIDResp, err := a.dockerClient().ContainerExecCreate(context.Background(), id, execConfig)
	if err != nil {
		ws.WriteJSON(map[string]string{"error": err.Error()})
		return
	}

	attachConfig := types.ExecStartCheck{
		Tty: true,
	}
	resp, err := a.dockerClient().ContainerExecAttach(context.Background(), execIDResp.ID, attachConfig)
	if err != nil {
		ws.WriteJSON(map[string]string{"error": err.Error()})
		return
	}
	defer resp.Close()

	go func() {
		wsWriter := &WSWriter{Conn: ws}
		_, _ = io.Copy(wsWriter, resp.Reader)
	}()

	for {
		_, msg, err := ws.ReadMessage()
		if err != nil {
			break
		}

		var execMsg ExecMessage
		if err := json.Unmarshal(msg, &execMsg); err != nil {
			continue
		}

		if execMsg.Type == "resize" {
			_ = a.dockerClient().ContainerExecResize(context.Background(), execIDResp.ID, container.ResizeOptions{
				Height: uint(execMsg.Rows),
				Width:  uint(execMsg.Cols),
			})
		} else if execMsg.Type == "input" {
			_, _ = resp.Conn.Write([]byte(execMsg.Data))
		}
	}
}

type FileEntry struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	ModTime string `json:"mod_time"`
	IsDir   bool   `json:"is_dir"`
}

func isValidFileMode(mode string) bool {
	if len(mode) < 9 || len(mode) > 11 {
		return false
	}
	first := mode[0]
	if first != '-' && first != 'd' && first != 'l' && first != 'c' && first != 'b' && first != 's' && first != 'p' {
		return false
	}
	for _, ch := range mode[1:9] {
		if ch != 'r' && ch != 'w' && ch != 'x' && ch != '-' && ch != 's' && ch != 't' && ch != 'S' && ch != 'T' {
			return false
		}
	}
	return true
}

func listContainerFilesViaArchive(ctx context.Context, cli *client.Client, containerID, targetPath string) ([]FileEntry, error) {
	cleanTarget := path.Clean("/" + strings.TrimPrefix(targetPath, "/"))
	if cleanTarget == "." {
		cleanTarget = "/"
	}

	reader, _, err := cli.CopyFromContainer(ctx, containerID, cleanTarget)
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	tarReader := tar.NewReader(reader)
	files := []FileEntry{}
	seen := make(map[string]bool)

	prefix := strings.TrimPrefix(cleanTarget, "/")
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}

	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}

		rawName := strings.TrimPrefix(header.Name, "/")
		if rawName == "" || rawName == "." {
			continue
		}

		relPath := rawName
		if prefix != "" && strings.HasPrefix(rawName, prefix) {
			relPath = strings.TrimPrefix(rawName, prefix)
		} else if prefix != "" && rawName == strings.TrimSuffix(prefix, "/") {
			// Target folder itself
			continue
		}

		relPath = strings.Trim(relPath, "/")
		if relPath == "" {
			continue
		}

		parts := strings.Split(relPath, "/")
		childName := parts[0]
		if seen[childName] {
			continue
		}
		seen[childName] = true

		isDir := header.Typeflag == tar.TypeDir || len(parts) > 1
		modeStr := header.FileInfo().Mode().String()

		files = append(files, FileEntry{
			Name:    childName,
			Size:    header.Size,
			Mode:    modeStr,
			ModTime: header.ModTime.Format("2006-01-02 15:04"),
			IsDir:   isDir,
		})
	}

	sort.Slice(files, func(i, j int) bool {
		if files[i].IsDir != files[j].IsDir {
			return files[i].IsDir
		}
		return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name)
	})

	return files, nil
}

// handleListFiles lists files in a container with native archive fallback for scratch/distroless containers
func (a *Agent) handleListFiles(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing container ID", http.StatusBadRequest)
		return
	}

	targetPath := r.URL.Query().Get("path")
	if targetPath == "" {
		targetPath = "/"
	}

	w.Header().Set("Content-Type", "application/json")

	// Try standard "ls -lan" first
	execConfig := types.ExecConfig{
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          []string{"ls", "-lan", targetPath},
	}

	execIDResp, err := a.dockerClient().ContainerExecCreate(context.Background(), id, execConfig)
	if err == nil {
		resp, attachErr := a.dockerClient().ContainerExecAttach(context.Background(), execIDResp.ID, types.ExecStartCheck{})
		if attachErr == nil {
			defer resp.Close()
			var outBuf bytes.Buffer
			var errBuf bytes.Buffer
			_, _ = stdcopy.StdCopy(&outBuf, &errBuf, resp.Reader)

			outStr := outBuf.String()
			errStr := errBuf.String()

			lsFailed := strings.Contains(outStr, "OCI runtime exec failed") ||
				strings.Contains(outStr, "executable file not found in $PATH") ||
				strings.Contains(errStr, "executable file not found in $PATH") ||
				strings.Contains(errStr, "OCI runtime exec failed")

			if !lsFailed {
				files := []FileEntry{}
				lines := strings.Split(outStr, "\n")

				for _, line := range lines {
					line = strings.TrimSpace(line)
					if line == "" || strings.HasPrefix(line, "total") {
						continue
					}

					fields := strings.Fields(line)
					if len(fields) < 9 || !isValidFileMode(fields[0]) {
						continue
					}

					mode := fields[0]
					isDir := strings.HasPrefix(mode, "d")
					name := strings.Join(fields[8:], " ")
					modTime := strings.Join(fields[5:8], " ")

					var size int64
					if parsed, err := strconv.ParseInt(fields[4], 10, 64); err == nil {
						size = parsed
					}

					files = append(files, FileEntry{
						Name:    name,
						Size:    size,
						Mode:    mode,
						ModTime: modTime,
						IsDir:   isDir,
					})
				}

				if len(files) > 0 {
					json.NewEncoder(w).Encode(files)
					return
				}
			}
		}
	}

	// Fallback for scratch/distroless containers via Docker native Archive API
	archiveFiles, archiveErr := listContainerFilesViaArchive(context.Background(), a.dockerClient(), id, targetPath)
	if archiveErr != nil {
		http.Error(w, archiveErr.Error(), http.StatusBadRequest)
		return
	}

	json.NewEncoder(w).Encode(archiveFiles)
}

// handleDownloadFile streams a file or directory tarball from container
func (a *Agent) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	targetPath := r.URL.Query().Get("path")
	if id == "" || targetPath == "" {
		http.Error(w, "Missing container ID or path", http.StatusBadRequest)
		return
	}

	reader, _, err := a.dockerClient().CopyFromContainer(context.Background(), id, targetPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer reader.Close()

	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s.tar\"", filepath.Base(targetPath)))
	_, _ = io.Copy(w, reader)
}

// handleUploadFile extracts uploaded file into container via tar archive stream
func (a *Agent) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	id := r.URL.Query().Get("id")
	targetDir := r.URL.Query().Get("path")
	if id == "" {
		http.Error(w, "Missing container ID", http.StatusBadRequest)
		return
	}
	if targetDir == "" {
		targetDir = "/"
	}

	var fileHeaderName string
	var fileContent []byte

	// Hard-cap the request body so a client cannot stream an unbounded upload
	// (multipart parsing buffers to disk; the direct-body fallback reads it all).
	r.Body = http.MaxBytesReader(w, r.Body, 110<<20)

	// Try parsing multipart form first (up to 100MB)
	err := r.ParseMultipartForm(100 << 20)
	if err == nil && r.MultipartForm != nil && len(r.MultipartForm.File) > 0 {
		for _, headers := range r.MultipartForm.File {
			if len(headers) > 0 {
				fileHeaderName = filepath.Base(headers[0].Filename)
				var file multipart.File
				file, err = headers[0].Open()
				if err != nil {
					http.Error(w, fmt.Sprintf("Failed to open uploaded file: %v", err), http.StatusBadRequest)
					return
				}
				fileContent, err = io.ReadAll(file)
				file.Close()
				if err != nil {
					http.Error(w, fmt.Sprintf("Failed to read file: %v", err), http.StatusInternalServerError)
					return
				}
				break
			}
		}
	} else {
		// Fallback: direct body upload with ?filename=
		fileHeaderName = r.URL.Query().Get("filename")
		if fileHeaderName == "" {
			fileHeaderName = "upload.bin"
		}
		fileHeaderName = filepath.Base(fileHeaderName)
		fileContent, err = io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, fmt.Sprintf("Failed to read body: %v", err), http.StatusInternalServerError)
			return
		}
	}

	if len(fileHeaderName) == 0 || len(fileContent) == 0 {
		http.Error(w, "No file content uploaded", http.StatusBadRequest)
		return
	}

	// Package file into a TAR archive in-memory
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)

	header := &tar.Header{
		Name:    fileHeaderName,
		Mode:    0644,
		Size:    int64(len(fileContent)),
		ModTime: time.Now(),
	}

	if err := tw.WriteHeader(header); err != nil {
		http.Error(w, fmt.Sprintf("Failed to write tar header: %v", err), http.StatusInternalServerError)
		return
	}
	if _, err := tw.Write(fileContent); err != nil {
		http.Error(w, fmt.Sprintf("Failed to write tar body: %v", err), http.StatusInternalServerError)
		return
	}
	if err := tw.Close(); err != nil {
		http.Error(w, fmt.Sprintf("Failed to finalize tar: %v", err), http.StatusInternalServerError)
		return
	}

	// Copy into container
	err = a.dockerClient().CopyToContainer(
		context.Background(),
		id,
		targetDir,
		&tarBuf,
		types.CopyToContainerOptions{
			AllowOverwriteDirWithFile: true,
		},
	)
	if err != nil {
		http.Error(w, fmt.Sprintf("Docker CopyToContainer failed: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":   "success",
		"message":  fmt.Sprintf("File %s successfully uploaded to %s", fileHeaderName, targetDir),
		"filename": fileHeaderName,
		"size":     len(fileContent),
	})
}

// UpdateContainerRequest holds resource constraints and restart policies for live container tuning
type UpdateContainerRequest struct {
	Memory        int64  `json:"memory"`         // In bytes, 0 for unlimited
	MemorySwap    int64  `json:"memory_swap"`    // In bytes, -1 for unlimited, 0 unset
	CPUShares     int64  `json:"cpu_shares"`     // Relative weight (e.g. 1024)
	CPUQuota      int64  `json:"cpu_quota"`      // Microseconds quota per period
	CPUPeriod     int64  `json:"cpu_period"`     // Microseconds period (e.g. 100000)
	NanoCPUs      int64  `json:"nano_cpus"`      // CPU quota in units of 10^-9 CPUs
	RestartPolicy string `json:"restart_policy"` // "no", "always", "unless-stopped", "on-failure"
}

// handleUpdateContainer dynamically updates container resources (docker update) without container recreation
func (a *Agent) handleUpdateContainer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing container ID", http.StatusBadRequest)
		return
	}

	var req UpdateContainerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("Invalid update payload: %v", err), http.StatusBadRequest)
		return
	}

	updateConfig := container.UpdateConfig{
		Resources: container.Resources{
			Memory:     req.Memory,
			MemorySwap: req.MemorySwap,
			CPUShares:  req.CPUShares,
			CPUQuota:   req.CPUQuota,
			CPUPeriod:  req.CPUPeriod,
			NanoCPUs:   req.NanoCPUs,
		},
	}

	if req.RestartPolicy != "" {
		updateConfig.RestartPolicy = container.RestartPolicy{
			Name: container.RestartPolicyMode(req.RestartPolicy),
		}
	}

	resp, err := a.dockerClient().ContainerUpdate(context.Background(), id, updateConfig)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to update container: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":   "success",
		"warnings": resp.Warnings,
		"message":  "Container resources updated successfully",
	})
}

// handleStreamLogs streams container logs via WebSocket
func (a *Agent) handleStreamLogs(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing container ID", http.StatusBadRequest)
		return
	}

	tail := r.URL.Query().Get("tail")
	if tail == "" {
		tail = "100"
	}
	since := r.URL.Query().Get("since")

	// Upgrade to WebSocket first — any error before this sends a plain HTTP error
	ws, err := a.websocketUpgrader().Upgrade(w, r, nil)
	if err != nil {
		log.Printf("Upgrade error: %v", err)
		return
	}
	defer ws.Close()
	// Logs relay only reads occasional client control messages.
	ws.SetReadLimit(1 << 20)

	// Create log stream options
	opts := container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     true,
		Tail:       tail,
		Timestamps: true,
		Since:      since,
	}

	// Connect to Docker logs
	reader, err := a.dockerClient().ContainerLogs(context.Background(), id, opts)
	if err != nil {
		ws.WriteMessage(websocket.TextMessage, []byte("Error getting logs: "+err.Error()))
		return
	}
	defer reader.Close()

	// Multiplex stdout/stderr into the WebSocket
	// Using a custom writer that strips headers if strictly needed,
	// but stdcopy is for writing to two streams.
	// For simple text streaming, we can just read the stdcopy frame headers and payload.
	// Or closer: use stdcopy to write to our WS Writer.

	wsWriter := &WSWriter{Conn: ws}

	// stdcopy.StdCopy demultiplexes the stream.
	// We want to merge them into the websocket.
	_, err = stdcopy.StdCopy(wsWriter, wsWriter, reader)
	if err != nil && !isExpectedDisconnect(err) {
		log.Printf("Stream error: %v", err)
	}
}

// handleStreamStats streams container stats via WebSocket
func (a *Agent) handleStreamStats(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing container ID", http.StatusBadRequest)
		return
	}

	ws, err := a.websocketUpgrader().Upgrade(w, r, nil)
	if err != nil {
		log.Printf("Upgrade error: %v", err)
		return
	}
	defer ws.Close()
	// Stats relay only reads occasional client control messages.
	ws.SetReadLimit(1 << 20)

	stats, err := a.dockerClient().ContainerStats(context.Background(), id, true)
	if err != nil {
		ws.WriteMessage(websocket.TextMessage, []byte("Error getting stats: "+err.Error()))
		return
	}
	defer stats.Body.Close()

	// Stats are streamed as JSON objects
	wsWriter := &WSWriter{Conn: ws}
	_, err = io.Copy(wsWriter, stats.Body)
	if err != nil && !isExpectedDisconnect(err) {
		log.Printf("Stats stream error: %v", err)
	}
}

// handleInspectContainer returns detailed container info
func (a *Agent) handleInspectContainer(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing ID", http.StatusBadRequest)
		return
	}

	info, err := a.dockerClient().ContainerInspect(context.Background(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(info)
}

func sanitizeImageID(rawID string) string {
	id := rawID
	for i := 0; i < 3; i++ {
		if strings.Contains(id, "%") {
			if unescaped, err := url.QueryUnescape(id); err == nil && unescaped != "" {
				id = unescaped
			} else {
				break
			}
		} else {
			break
		}
	}
	return strings.TrimSpace(id)
}

// handleInspectImage returns detailed image info
func (a *Agent) handleInspectImage(w http.ResponseWriter, r *http.Request) {
	id := sanitizeImageID(r.URL.Query().Get("id"))
	if id == "" {
		http.Error(w, "Missing ID", http.StatusBadRequest)
		return
	}

	info, _, err := a.dockerClient().ImageInspectWithRaw(context.Background(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(info)
}

// handleInspectNetwork returns detailed network info
func (a *Agent) handleInspectNetwork(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing ID", http.StatusBadRequest)
		return
	}

	info, err := a.dockerClient().NetworkInspect(context.Background(), id, types.NetworkInspectOptions{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(info)
}

// handleInspectVolume returns detailed volume info
func (a *Agent) handleInspectVolume(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "Missing name", http.StatusBadRequest)
		return
	}

	info, err := a.dockerClient().VolumeInspect(context.Background(), name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(info)
}

// handleSystemDF returns system disk usage
func (a *Agent) handleSystemDF(w http.ResponseWriter, r *http.Request) {
	usage, err := a.dockerClient().DiskUsage(context.Background(), types.DiskUsageOptions{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(usage)
}

// handlePruneContainers removes stopped containers
func (a *Agent) handlePruneContainers(w http.ResponseWriter, r *http.Request) {
	report, err := a.dockerClient().ContainersPrune(context.Background(), filters.Args{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"containers_deleted": report.ContainersDeleted,
		"space_reclaimed":    report.SpaceReclaimed,
	})
}

// handlePruneImages removes unused images (both dangling layers and unreferenced tagged images)
func (a *Agent) handlePruneImages(w http.ResponseWriter, r *http.Request) {
	pruneFilters := filters.NewArgs()
	danglingParam := r.URL.Query().Get("dangling")
	if danglingParam == "true" || danglingParam == "1" {
		pruneFilters.Add("dangling", "true")
	} else {
		// By default or with all=true, prune all unused images not in use by containers
		pruneFilters.Add("dangling", "false")
	}

	report, err := a.dockerClient().ImagesPrune(context.Background(), pruneFilters)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"images_deleted":  report.ImagesDeleted,
		"space_reclaimed": report.SpaceReclaimed,
	})
}

// handlePruneVolumes removes unused volumes
func (a *Agent) handlePruneVolumes(w http.ResponseWriter, r *http.Request) {
	report, err := a.dockerClient().VolumesPrune(context.Background(), filters.Args{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"volumes_deleted": report.VolumesDeleted,
		"space_reclaimed": report.SpaceReclaimed,
	})
}

// handlePruneNetworks removes unused networks
func (a *Agent) handlePruneNetworks(w http.ResponseWriter, r *http.Request) {
	report, err := a.dockerClient().NetworksPrune(context.Background(), filters.Args{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"networks_deleted": report.NetworksDeleted,
	})
}

// handleSystemPrune removes all unused containers, images, networks, and volumes
func (a *Agent) handleSystemPrune(w http.ResponseWriter, r *http.Request) {
	ctx := context.Background()
	results := map[string]any{}

	if cr, err := a.dockerClient().ContainersPrune(ctx, filters.Args{}); err == nil {
		results["containers_deleted"] = cr.ContainersDeleted
		results["containers_space"] = cr.SpaceReclaimed
	}
	if ir, err := a.dockerClient().ImagesPrune(ctx, filters.Args{}); err == nil {
		results["images_deleted"] = ir.ImagesDeleted
		results["images_space"] = ir.SpaceReclaimed
	}
	if vr, err := a.dockerClient().VolumesPrune(ctx, filters.Args{}); err == nil {
		results["volumes_deleted"] = vr.VolumesDeleted
		results["volumes_space"] = vr.SpaceReclaimed
	}
	if nr, err := a.dockerClient().NetworksPrune(ctx, filters.Args{}); err == nil {
		results["networks_deleted"] = nr.NetworksDeleted
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(results)
}

func (a *Agent) handleDuplicateNetwork(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing ID", http.StatusBadRequest)
		return
	}

	ctx := context.Background()
	source, err := a.dockerClient().NetworkInspect(ctx, id, types.NetworkInspectOptions{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	ipam := network.IPAM{
		Driver: source.IPAM.Driver,
	}

	options := make(map[string]string)
	for k, v := range source.Options {
		if k != "com.docker.network.bridge.name" {
			options[k] = v
		}
	}

	createOpts := types.NetworkCreate{
		CheckDuplicate: true,
		Driver:         source.Driver,
		Scope:          source.Scope,
		EnableIPv6:     source.EnableIPv6,
		IPAM:           &ipam,
		Internal:       source.Internal,
		Attachable:     source.Attachable,
		Ingress:        source.Ingress,
		ConfigOnly:     source.ConfigOnly,
		Options:        options,
		Labels:         source.Labels,
	}

	newName := source.Name + "-copy"

	resp, err := a.dockerClient().NetworkCreate(ctx, newName, createOpts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(resp)
}

func (a *Agent) handleConnectNetwork(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing network ID", http.StatusBadRequest)
		return
	}

	var req struct {
		ContainerID string `json:"container_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Printf("ConnectNetwork: invalid body: %v", err)
		http.Error(w, "Invalid body", http.StatusBadRequest)
		return
	}
	log.Printf("ConnectNetwork: connecting container %s to network %s", req.ContainerID, id)

	err := a.dockerClient().NetworkConnect(context.Background(), id, req.ContainerID, nil)
	if err != nil {
		log.Printf("ConnectNetwork: failed: %v", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// handleStartContainer starts a container
func (a *Agent) handleStartContainer(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing ID", http.StatusBadRequest)
		return
	}
	if a.runtime == nil {
		http.Error(w, conmanruntime.ErrNotSupported.Error(), http.StatusNotImplemented)
		return
	}
	if err := a.runtime.ContainerStart(r.Context(), id); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, conmanruntime.ErrNotSupported) {
			status = http.StatusNotImplemented
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleStopContainer stops a container with system protection
func (a *Agent) handleStopContainer(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing ID", http.StatusBadRequest)
		return
	}
	if a.runtime == nil {
		http.Error(w, conmanruntime.ErrNotSupported.Error(), http.StatusNotImplemented)
		return
	}

	// Protect Conman's own containers from being stopped from the panel
	if info, err := a.runtime.InspectContainer(r.Context(), id); err == nil && info != nil {
		if isConmanProtectedContainer(info.Name, info.Image) {
			http.Error(w, "Cannot stop Conman core system container from within the panel", http.StatusForbidden)
			return
		}
	}

	if err := a.runtime.ContainerStop(r.Context(), id, nil); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, conmanruntime.ErrNotSupported) {
			status = http.StatusNotImplemented
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleRestartContainer restarts a container
func (a *Agent) handleRestartContainer(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing ID", http.StatusBadRequest)
		return
	}
	if a.runtime == nil {
		http.Error(w, conmanruntime.ErrNotSupported.Error(), http.StatusNotImplemented)
		return
	}
	if err := a.runtime.ContainerRestart(r.Context(), id, nil); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, conmanruntime.ErrNotSupported) {
			status = http.StatusNotImplemented
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func isConmanProtectedContainer(name string, imageStr string) bool {
	cleanName := strings.TrimPrefix(strings.ToLower(name), "/")
	if strings.HasPrefix(cleanName, "conman-") || cleanName == "conman" || strings.HasPrefix(cleanName, "conman_") {
		return true
	}
	cleanImg := strings.ToLower(imageStr)
	if strings.Contains(cleanImg, "conman-server") ||
		strings.Contains(cleanImg, "conman-agent") ||
		strings.Contains(cleanImg, "conman-backend") ||
		strings.Contains(cleanImg, "conman-frontend") ||
		strings.Contains(cleanImg, "conman-local-agent") ||
		strings.HasPrefix(cleanImg, "conman:") ||
		strings.HasPrefix(cleanImg, "conman/") {
		return true
	}
	return false
}

func isConmanProtectedImage(id string, tags []string) bool {
	for _, tag := range tags {
		cleanTag := strings.ToLower(tag)
		if strings.HasPrefix(cleanTag, "conman-server") ||
			strings.HasPrefix(cleanTag, "conman-agent") ||
			strings.HasPrefix(cleanTag, "conman-backend") ||
			strings.HasPrefix(cleanTag, "conman-frontend") ||
			strings.HasPrefix(cleanTag, "conman-local-agent") ||
			strings.HasPrefix(cleanTag, "conman:") ||
			strings.HasPrefix(cleanTag, "conman/") ||
			cleanTag == "conman" {
			return true
		}
	}
	cleanID := strings.ToLower(id)
	return strings.Contains(cleanID, "conman-server") || strings.Contains(cleanID, "conman-agent")
}

// handleRemoveContainer removes a container with system protection
func (a *Agent) handleRemoveContainer(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing ID", http.StatusBadRequest)
		return
	}
	if a.runtime == nil {
		http.Error(w, conmanruntime.ErrNotSupported.Error(), http.StatusNotImplemented)
		return
	}

	// Protect Conman's own containers from self-destruction
	if info, err := a.runtime.InspectContainer(r.Context(), id); err == nil && info != nil {
		if isConmanProtectedContainer(info.Name, info.Image) {
			http.Error(w, "Cannot remove Conman core system container from within the panel", http.StatusForbidden)
			return
		}
	}

	// Force remove? Usually good for UI.
	err := a.runtime.RemoveContainer(r.Context(), id, true)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, conmanruntime.ErrNotSupported) {
			status = http.StatusNotImplemented
		}
		http.Error(w, err.Error(), status)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// handleRemoveImage removes an image with system protection
func (a *Agent) handleRemoveImage(w http.ResponseWriter, r *http.Request) {
	id := sanitizeImageID(r.URL.Query().Get("id"))
	if id == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Missing image ID"})
		return
	}

	// Protect Conman's own images from removal
	if info, _, err := a.dockerClient().ImageInspectWithRaw(context.Background(), id); err == nil {
		if isConmanProtectedImage(info.ID, info.RepoTags) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(map[string]string{"error": "Cannot remove Conman core system image from within the panel"})
			return
		}
	}

	_, err := a.dockerClient().ImageRemove(context.Background(), id, image.RemoveOptions{Force: true})
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		errMsg := err.Error()
		if strings.Contains(strings.ToLower(errMsg), "used by running container") || strings.Contains(strings.ToLower(errMsg), "is being used") {
			errMsg = "Image is currently in use by one or more active containers. Stop and remove the containers first."
		}
		json.NewEncoder(w).Encode(map[string]string{"error": errMsg})
		return
	}

	w.WriteHeader(http.StatusOK)
}

// handleRemoveNetwork removes a network
func (a *Agent) handleRemoveNetwork(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing ID", http.StatusBadRequest)
		return
	}

	// Inspect network to prevent deleting predefined Docker networks
	info, err := a.dockerClient().NetworkInspect(context.Background(), id, types.NetworkInspectOptions{})
	if err == nil {
		netName := strings.ToLower(strings.TrimSpace(info.Name))
		if netName == "bridge" || netName == "host" || netName == "none" || info.Driver == "null" || info.Driver == "host" {
			http.Error(w, fmt.Sprintf("Predefined Docker network '%s' cannot be removed", info.Name), http.StatusBadRequest)
			return
		}
	}

	err = a.dockerClient().NetworkRemove(context.Background(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// handleRemoveVolume removes a volume
func (a *Agent) handleRemoveVolume(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "Missing name", http.StatusBadRequest)
		return
	}

	err := a.dockerClient().VolumeRemove(context.Background(), name, true)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// handleCheckImageUpdate checks if a newer version of the image is available
func (a *Agent) handleCheckImageUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	id := sanitizeImageID(r.URL.Query().Get("id"))
	if id == "" {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"update_available": false,
			"error":            "Missing image ID",
		})
		return
	}

	// Inspect local image to get repo tag
	info, _, err := a.dockerClient().ImageInspectWithRaw(context.Background(), id)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"update_available": false,
			"error":            fmt.Sprintf("Failed to inspect image: %v", err),
		})
		return
	}

	if len(info.RepoTags) == 0 {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"update_available": false,
			"error":            "Image has no repository tags",
		})
		return
	}

	tag := info.RepoTags[0]
	if tag == "<none>:<none>" || strings.HasPrefix(tag, "<none>") {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"update_available": false,
			"error":            "Untagged image layer",
		})
		return
	}

	parts := strings.Split(tag, ":")
	if len(parts) == 1 {
		tag = parts[0] + ":latest"
	}

	dist, err := a.dockerClient().DistributionInspect(context.Background(), tag, "")
	if err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"update_available": false,
			"current_tag":      tag,
			"error":            fmt.Sprintf("Registry check: %v", err),
		})
		return
	}

	remoteDigest := dist.Descriptor.Digest.String()
	updateAvailable := true

	for _, localDigest := range info.RepoDigests {
		if strings.Contains(localDigest, remoteDigest) {
			updateAvailable = false
			break
		}
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"update_available": updateAvailable,
		"current_tag":      tag,
		"available_tag":    tag,
		"remote_digest":    remoteDigest,
	})
}

// handlePullImage pulls a docker image
func (a *Agent) handlePullImage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Image string `json:"image"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if req.Image == "" {
		http.Error(w, "Missing image name", http.StatusBadRequest)
		return
	}

	// Pull the image
	// Note: ImagePull usually streams output.
	out, err := a.dockerClient().ImagePull(context.Background(), req.Image, image.PullOptions{})
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to pull image: %v", err), http.StatusInternalServerError)
		return
	}
	defer out.Close()

	// Stream output to client
	w.Header().Set("Content-Type", "application/json") // Docker pull output is effectively a stream of JSON objects
	if _, err := io.Copy(w, out); err != nil {
		log.Printf("Error streaming pull output: %v", err)
	}
}

// -- Stack Management Handlers --

// handleListStacks uses "docker compose ls --format json" but since that requires project name awareness,
// we will instead list containers and group them by "com.docker.compose.project" label.
// This is more robust for "discovery" of existing stacks.
func (a *Agent) getStackStorage() *stack.Storage {
	if a.stackStore == nil {
		a.stackStore = stack.NewStorage("")
	}
	return a.stackStore
}

// loadStackRegistry reads the persisted map of stack name → config file path.
// A returned error means the registry state is unknown (corrupt/unreadable);
// callers must NOT treat that as "empty" and must not prune or rewrite based
// on it.
func (a *Agent) loadStackRegistry() (map[string]string, error) {
	return stack.LoadRegistry(a.getStackStorage().BaseDir)
}

// saveStackRegistry persists the registry to disk atomically.
func (a *Agent) saveStackRegistry(reg map[string]string) error {
	return stack.SaveRegistry(a.getStackStorage().BaseDir, reg)
}

// updateStackRegistry atomically applies a read-modify-write to the registry.
// If the registry is corrupt the mutation is skipped and the error returned.
func (a *Agent) updateStackRegistry(mutate func(reg map[string]string)) error {
	return stack.UpdateRegistry(a.getStackStorage().BaseDir, mutate)
}

// stackDirForConfig returns the directory containing a compose config file.
// Compose reports these paths the way the *daemon host* spells them, so a
// Windows engine yields `C:\proj\docker-compose.yml`; splitting only on `/`
// would return the whole string as the "directory" and every os.Stat on it
// would fail.
func stackDirForConfig(configPath string) string {
	// configPath may be comma-separated; take the first
	if idx := strings.Index(configPath, ","); idx > 0 {
		configPath = configPath[:idx]
	}
	configPath = strings.TrimSpace(configPath)
	if configPath == "" {
		return ""
	}
	// Cut at whichever separator appears last so both `/` and `\` work.
	if idx := strings.LastIndexAny(configPath, `/\`); idx > 0 {
		return configPath[:idx]
	}
	return configPath
}

func (a *Agent) handleListStacks(w http.ResponseWriter, r *http.Request) {
	containers, err := a.dockerClient().ContainerList(context.Background(), container.ListOptions{All: true})
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to list containers: %v", err), http.StatusInternalServerError)
		return
	}

	type Stack struct {
		Name        string `json:"Name"`
		Status      string `json:"Status"`
		Services    int    `json:"Services"`
		ConfigFiles string `json:"ConfigFiles"`
	}

	stacks := make(map[string]*Stack)

	for _, c := range containers {
		projectName := c.Labels["com.docker.compose.project"]
		if projectName == "" {
			continue
		}

		if _, exists := stacks[projectName]; !exists {
			stacks[projectName] = &Stack{
				Name:   projectName,
				Status: "active",
			}
		}

		stacks[projectName].Services++

		if c.State != "running" {
			if stacks[projectName].Status == "active" {
				stacks[projectName].Status = "partial"
			}
		}

		if cfg := c.Labels["com.docker.compose.project.config_files"]; cfg != "" {
			stacks[projectName].ConfigFiles = cfg
		}
	}

	// Persist any newly discovered config paths into the registry.
	// Prune entries whose directories no longer exist on disk.
	// If the registry cannot be read (corrupt/unreadable) we must NOT prune
	// or rewrite it, or a torn write would wipe all known stacks.
	reg, regErr := a.loadStackRegistry()
	changed := false

	if regErr != nil {
		log.Printf("Stack registry unreadable, skipping registry update/prune: %v", regErr)
	}

	if regErr == nil {
		// Add newly discovered stacks
		for name, s := range stacks {
			if s.ConfigFiles != "" {
				// Same translation the config endpoint uses, so the list and the
				// editor never disagree about where a stack's files are.
				if dir, ok := a.usableStackPath(stackDirForConfig(s.ConfigFiles)); ok {
					if reg[name] != dir {
						reg[name] = dir
						changed = true
					}
				}
			}
		}

		// Prune stacks whose directories have been deleted
		for name, dir := range reg {
			if _, err := os.Stat(dir); err != nil {
				delete(reg, name)
				changed = true
				// Also remove conman-managed copy if it existed
				a.getStackStorage().DeleteStackDir(name)
				os.RemoveAll(fmt.Sprintf("/tmp/conman-stacks/%s", name))
			}
		}

		if changed {
			if err := a.saveStackRegistry(reg); err != nil {
				log.Printf("Failed to save stack registry: %v", err)
			}
		}
	}

	// Include stopped stacks from registry that have no running containers
	if regErr == nil {
		for name, dir := range reg {
			if _, exists := stacks[name]; !exists {
				stacks[name] = &Stack{
					Name:        name,
					Status:      "exited",
					Services:    0,
					ConfigFiles: dir,
				}
			}
		}
	} else {
		// Registry is unknown; rebuild the view from running containers only.
	}

	result := make([]*Stack, 0, len(stacks))
	for _, s := range stacks {
		result = append(result, s)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

// resolveStackDir returns the directory for a stack by checking the registry,
// conman-managed path, and falling back to the config label from containers.
func (a *Agent) resolveStackDir(name string) string {
	// 1. Check registry (skip when registry state is unknown)
	if reg, err := a.loadStackRegistry(); err == nil {
		if dir, ok := reg[name]; ok {
			if _, err := os.Stat(dir); err == nil {
				return dir
			}
		}
	} else {
		log.Printf("Stack registry unreadable while resolving stack %q: %v", name, err)
	}
	// 2. Check conman-managed persistent path
	managed := a.getStackStorage().GetStackDir(name)
	if _, err := os.Stat(managed); err == nil {
		return managed
	}
	// 3. Fallback to legacy /tmp/conman-stacks path
	legacy := fmt.Sprintf("/tmp/conman-stacks/%s", name)
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	// 4. Ask the runtime where compose itself put the project, but only return
	// it if we can actually use it: callers treat a non-empty result as a
	// directory they may read and write.
	if dir, readable := a.stackDirFromLabels(context.Background(), name); readable {
		return dir
	}
	return ""
}

// stackDirFromLabels asks the runtime where Compose put a project's files.
//
// A stack brought up with `docker compose up` and never through Conman is in
// neither the registry nor managed storage, so the agent used to answer "not
// found" even though the engine knows exactly where the files are: every
// container of the project carries the working directory and config paths
// Compose used.
//
// `dir` is whatever the engine reported and `readable` says whether this
// process can actually use it. They differ routinely: the engine spells paths
// the way its own host does, so an agent running in a container that has not
// been mounted onto that path gets a real path it cannot read. Keeping the two
// apart is what lets the API say "the files are at X, which I have not been
// given" instead of the misleading "not found".
func (a *Agent) stackDirFromLabels(ctx context.Context, name string) (string, bool) {
	dir, _, readable := a.stackFromLabels(ctx, name)
	return dir, readable
}

// stackFromLabels reports where a project's files are and which compose file to
// read. `dir` is the project directory and `composeFile` the manifest itself —
// the label names the exact file, which matters because a project is free to use
// a name no candidate list contains (`docker-compose.prod.yml`). Both are in this
// process's own terms: if the engine's spelling had to be remapped through
// CONMAN_STACK_PATH_MAPS, the mapped paths are the ones returned.
//
// `readable` is false when neither spelling could be used. `dir` is then still
// what the engine reported, so the API can name the path an operator needs to
// mount instead of claiming the stack does not exist.
func (a *Agent) stackFromLabels(ctx context.Context, name string) (dir, composeFile string, readable bool) {
	if a.runtime == nil {
		return "", "", false
	}
	containers, err := a.runtime.ListContainers(ctx, true)
	if err != nil {
		log.Printf("Runtime listing failed while resolving stack %q from labels: %v", name, err)
		return "", "", false
	}

	// working_dir is preferred: it is the project root, so a `.env` next to a
	// compose file in a subdirectory is still found. config_files is the
	// fallback for engines that set one label but not the other.
	var engineDir, engineFile string
	for _, c := range containers {
		if c.Labels["com.docker.compose.project"] != name {
			continue
		}
		if engineDir == "" {
			engineDir = strings.TrimSpace(c.Labels["com.docker.compose.project.working_dir"])
		}
		if engineFile == "" {
			// config_files is a comma-separated list when the project was started
			// with several -f flags; the first is the base manifest.
			first, _, _ := strings.Cut(c.Labels["com.docker.compose.project.config_files"], ",")
			engineFile = strings.TrimSpace(first)
		}
		if engineDir != "" {
			break
		}
	}

	dir = engineDir
	if dir == "" {
		dir = stackDirForConfig(engineFile)
	}
	if dir == "" {
		return "", "", false
	}

	// The engine's path may be unreadable here, which is normal for a
	// containerised agent; CONMAN_STACK_PATH_MAPS says where it was mounted.
	mapped, ok := a.usableStackPath(dir)
	if !ok {
		return dir, "", false
	}
	// The label knows which manifest Compose actually started, and no candidate
	// list could guess `docker-compose.prod.yml` — so carry that name across,
	// translated by the same mapping that moved the directory.
	file := engineFile
	if mapped != dir {
		file = mapStackPath(engineFile)
	}
	if file != "" && (!strings.HasPrefix(normalizeStackPath(file), normalizeStackPath(mapped)) || !fileExists(file)) {
		file = ""
	}
	return mapped, a.readableComposeFile(mapped, file), true
}

// readableComposeFile picks the manifest to show: the one the engine actually
// started the project with when this process can read it, otherwise the usual
// names in the project directory.
func (a *Agent) readableComposeFile(dir, engineFile string) string {
	if engineFile != "" && fileExists(engineFile) {
		return engineFile
	}
	for _, c := range composeFileCandidates {
		if p := filepath.Join(dir, c); fileExists(p) {
			return p
		}
	}
	return ""
}

// mapStackPath translates a path the engine reported into the path this process
// can use, using CONMAN_STACK_PATH_MAPS ("HOST=AGENT" pairs separated by commas
// or semicolons, longest prefix wins). Engine paths are spelled by its own host,
// so a Windows engine reports `C:\proj\web` while the operator may have mounted
// that directory at `/stacks/web` inside the agent.
//
// Returns "" when no mapping applies. Only label-discovered paths are mapped:
// registry and managed-storage directories were written by this process, so they
// are already in its own terms.
func mapStackPath(enginePath string) string {
	spec := strings.TrimSpace(os.Getenv("CONMAN_STACK_PATH_MAPS"))
	if spec == "" {
		return ""
	}
	want := normalizeStackPath(enginePath)
	bestKey, bestTo := "", ""
	for _, pair := range strings.FieldsFunc(spec, func(r rune) bool { return r == ',' || r == ';' }) {
		from, to, ok := strings.Cut(pair, "=")
		if !ok {
			log.Printf("Ignoring malformed CONMAN_STACK_PATH_MAPS entry %q: expected HOST=AGENT", pair)
			continue
		}
		from, to = strings.TrimSpace(from), strings.TrimSpace(to)
		if from == "" || to == "" {
			log.Printf("Ignoring malformed CONMAN_STACK_PATH_MAPS entry %q: expected HOST=AGENT", pair)
			continue
		}
		key := normalizeStackPath(from)
		if !strings.HasPrefix(want, key) {
			continue
		}
		// A prefix match must land on a directory boundary: `/stack` must not
		// claim `/stackother/web`.
		if rest := want[len(key):]; rest != "" && !strings.HasPrefix(rest, "/") {
			continue
		}
		if len(key) > len(bestKey) {
			bestKey, bestTo = key, to
		}
	}
	if bestKey == "" {
		return ""
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(want[len(bestKey):], "/"), "\\")
	if rest == "" {
		return bestTo
	}
	return filepath.Join(bestTo, filepath.FromSlash(rest))
}

// normalizeStackPath folds path spellings so the same directory compares equal
// however it was written: `\` becomes `/`, a leading drive letter loses its colon
// and case (`C:\proj` -> `c/proj`), and surrounding separators are dropped. The
// rest of the path keeps its case, because on a Linux engine `Proj` and `proj`
// are different directories.
func normalizeStackPath(p string) string {
	// Not filepath.ToSlash: the agent is usually a Linux binary whose idea of a
	// separator is `/`, so it would leave the backslashes of a Windows engine's
	// path untouched.
	p = strings.TrimSpace(strings.ReplaceAll(p, `\`, `/`))
	if len(p) >= 2 && p[1] == ':' && isASCIILetter(p[0]) {
		p = strings.ToLower(string(p[0])) + p[2:]
	}
	return strings.Trim(p, "/")
}

func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// usableStackPath translates a path the engine reported into one this process can
// read, honouring CONMAN_STACK_PATH_MAPS. ok is false when neither spelling is a
// directory the agent can open; path is then still the engine's answer, which is
// what an operator needs in order to fix the mount.
func (a *Agent) usableStackPath(enginePath string) (path string, ok bool) {
	if enginePath == "" {
		return "", false
	}
	if isDir(enginePath) {
		return enginePath, true
	}
	if mapped := mapStackPath(enginePath); mapped != "" && isDir(mapped) {
		return mapped, true
	}
	return enginePath, false
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// composeFileCandidates are the manifest names Compose itself looks for, in the
// order Compose would pick them.
var composeFileCandidates = []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}

// composeArgs builds a "docker compose ..." argv for a stack directory.
//
// Subcommand arguments go last; the `-f` flags Compose needs for a multi-file
// stack are global options and so must precede the subcommand. A single-file
// stack contributes nothing here, keeping the argv byte-identical to the one
// this agent has always produced - see stack.ComposeFileSet.ArgsWithOverrides.
func composeArgs(files stack.ComposeFileSet, subcommand ...string) []string {
	args := append([]string{"compose"}, files.ArgsWithOverrides()...)
	return append(args, subcommand...)
}

// handleCreateStack accepts docker-compose content and runs "docker compose up"
func (a *Agent) handleCreateStack(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           string                 `json:"name"`
		ComposeContent string                 `json:"compose_content"`
		EnvContent     string                 `json:"env_content"`
		ExtraFiles     []stack.StackFileEntry `json:"extra_files"`
		RemoveFiles    []string               `json:"remove_files"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if req.Name == "" || req.ComposeContent == "" {
		http.Error(w, "Name and ComposeContent are required", http.StatusBadRequest)
		return
	}

	if !stack.ValidStackName(req.Name) {
		http.Error(w, "Invalid stack name: only [A-Za-z0-9._-] characters are allowed", http.StatusBadRequest)
		return
	}

	// Validate and stage the support-file changes before the compose/env pair is
	// written. GetStackDir is the same pure function WriteStackFiles uses, so the
	// directory being staged into is the one the stack is about to occupy; a
	// request rejected here must leave no trace of either.
	extraTxn, err := stack.BeginExtraFiles(a.getStackStorage().GetStackDir(req.Name), req.ExtraFiles, req.RemoveFiles)
	if err != nil {
		http.Error(w, fmt.Sprintf("Invalid file changes: %v", err), http.StatusBadRequest)
		return
	}

	spec, err := a.getStackStorage().WriteStackFiles(req.Name, req.ComposeContent, req.EnvContent, "managed")
	if err != nil {
		_ = extraTxn.Rollback()
		http.Error(w, fmt.Sprintf("Failed to write stack files: %v", err), http.StatusInternalServerError)
		return
	}
	stackDir := spec.Directory

	fileSet := stack.ResolveComposeFiles(stackDir)
	stack.LogComposeFileWarnings(req.Name, fileSet)
	cmd := exec.Command("docker", composeArgs(fileSet, "up", "-d")...)
	cmd.Dir = stackDir
	output, err := cmd.CombinedOutput()
	if err != nil {
		_ = extraTxn.Rollback()
		http.Error(w, fmt.Sprintf("Docker Compose failed: %s\nOutput: %s", err, string(output)), http.StatusInternalServerError)
		return
	}
	if err := extraTxn.Commit(); err != nil {
		log.Printf("stack %q: deployed, but stale transaction staging could not be cleared: %v", req.Name, err)
	}

	// Register the stack
	if err := a.updateStackRegistry(func(reg map[string]string) {
		reg[req.Name] = stackDir
	}); err != nil {
		log.Printf("Failed to update stack registry for %q: %v", req.Name, err)
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "deployed", "output": string(output)})
}

// handleUpStack runs "docker compose up -d" on an existing stack
func (a *Agent) handleUpStack(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "Missing stack name", http.StatusBadRequest)
		return
	}
	if !stack.ValidStackName(name) {
		http.Error(w, "Invalid stack name", http.StatusBadRequest)
		return
	}

	stackDir := a.resolveStackDir(name)
	if stackDir == "" {
		http.Error(w, "Stack directory not found", http.StatusNotFound)
		return
	}

	fileSet := stack.ResolveComposeFiles(stackDir)
	stack.LogComposeFileWarnings(name, fileSet)
	cmd := exec.Command("docker", composeArgs(fileSet, "up", "-d")...)
	cmd.Dir = stackDir
	output, err := cmd.CombinedOutput()
	if err != nil {
		http.Error(w, fmt.Sprintf("Docker Compose Up failed: %v\nOutput: %s", err, string(output)), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "started", "output": string(output)})
}

// handleRestartStack runs "docker compose restart" on a stack
func (a *Agent) handleRestartStack(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "Missing stack name", http.StatusBadRequest)
		return
	}
	if !stack.ValidStackName(name) {
		http.Error(w, "Invalid stack name", http.StatusBadRequest)
		return
	}

	stackDir := a.resolveStackDir(name)
	if stackDir == "" {
		http.Error(w, "Stack directory not found", http.StatusNotFound)
		return
	}

	fileSet := stack.ResolveComposeFiles(stackDir)
	stack.LogComposeFileWarnings(name, fileSet)
	cmd := exec.Command("docker", composeArgs(fileSet, "restart")...)
	cmd.Dir = stackDir
	output, err := cmd.CombinedOutput()
	if err != nil {
		http.Error(w, fmt.Sprintf("Docker Compose Restart failed: %v\nOutput: %s", err, string(output)), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "restarted", "output": string(output)})
}

// handleRemoveStack runs "docker compose down"
func (a *Agent) handleRemoveStack(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "Missing stack name", http.StatusBadRequest)
		return
	}
	if !stack.ValidStackName(name) {
		http.Error(w, "Invalid stack name", http.StatusBadRequest)
		return
	}

	stackDir := a.resolveStackDir(name)
	if stackDir != "" {
		fileSet := stack.ResolveComposeFiles(stackDir)
		stack.LogComposeFileWarnings(name, fileSet)
		cmd := exec.Command("docker", composeArgs(fileSet, "down")...)
		cmd.Dir = stackDir
		if out, err := cmd.CombinedOutput(); err != nil {
			http.Error(w, fmt.Sprintf("Docker Compose Down failed: %v\nOutput: %s", err, string(out)), http.StatusInternalServerError)
			return
		}
		// Clean up conman-managed dir (but not external dirs)
		managed := a.getStackStorage().GetStackDir(name)
		legacyManaged := fmt.Sprintf("/tmp/conman-stacks/%s", name)
		if stackDir == managed || stackDir == legacyManaged {
			a.getStackStorage().DeleteStackDir(name)
			os.RemoveAll(legacyManaged)
		}
	} else {
		// Fallback: try project-name-based down
		cmd := exec.Command("docker", "compose", "-p", name, "down")
		if out, err := cmd.CombinedOutput(); err != nil {
			http.Error(w, fmt.Sprintf("Stack config not found and generic down failed: %v\nOutput: %s", err, string(out)), http.StatusNotFound)
			return
		}
	}

	// Remove from registry
	if err := a.updateStackRegistry(func(reg map[string]string) {
		delete(reg, name)
	}); err != nil {
		log.Printf("Failed to update stack registry for %q: %v", name, err)
	}

	w.WriteHeader(http.StatusOK)
}

// handleContainerTop returns running processes inside a container
func (a *Agent) handleContainerTop(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "Missing ID", http.StatusBadRequest)
		return
	}
	psArgs := r.URL.Query().Get("ps_args")
	// ps_args is passed to the in-container ps as argv; validate each element
	// to block option injection and shell metacharacters.
	var psArgList []string
	if psArgs != "" {
		for _, arg := range strings.Fields(psArgs) {
			if !validatePsArgs(arg) {
				http.Error(w, "Invalid ps_args", http.StatusBadRequest)
				return
			}
			psArgList = append(psArgList, arg)
		}
	}

	var top container.ContainerTopOKBody
	var err error

	if len(psArgList) > 0 {
		top, err = a.dockerClient().ContainerTop(context.Background(), id, psArgList)
	} else {
		// Try standard -ef first, fallback to default if unsupported
		top, err = a.dockerClient().ContainerTop(context.Background(), id, []string{"-ef"})
		if err != nil {
			top, err = a.dockerClient().ContainerTop(context.Background(), id, nil)
		}
	}

	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(top)
}

// handleScanImage triggers a Trivy vulnerability scan on an image on the agent node
func (a *Agent) handleScanImage(w http.ResponseWriter, r *http.Request) {
	imageRef := r.URL.Query().Get("image")
	if imageRef == "" {
		imageRef = r.URL.Query().Get("id")
	}
	if imageRef == "" {
		http.Error(w, "Missing image or id query parameter", http.StatusBadRequest)
		return
	}
	// imageRef lands in the trivy container's argv ("docker run ... image
	// <ref>"); reject leading dashes / out-of-charset values before exec.
	if err := validateImageReference(imageRef); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validateTrivyImageReference(a.cfg.TrivyImage); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()

	var stdout, stderr bytes.Buffer
	// An offline scan reads only the database already mounted in the cache
	// volume. Without this a disconnected host spends the whole 3-minute
	// window failing to download a database, which makes "scanning works
	// air-gapped" a claim we could not make.
	cmd := exec.CommandContext(ctx, "docker", trivyScanArgs(a.cfg.TrivyImage, imageRef, a.cfg.TrivyOffline)...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errMsg := stderr.String()
		if errMsg == "" {
			errMsg = err.Error()
		}
		http.Error(w, fmt.Sprintf("Trivy scan failed: %s", errMsg), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write(stdout.Bytes())
}

// handleStackConfig handles GET and POST/PUT for reading and live-reconciling stack configs
func (a *Agent) handleStackConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		name := r.URL.Query().Get("name")
		if name == "" {
			http.Error(w, "Missing 'name' query parameter", http.StatusBadRequest)
			return
		}
		if !stack.ValidStackName(name) {
			http.Error(w, "Invalid stack name", http.StatusBadRequest)
			return
		}

		// Try reading from Conman managed storage first
		composeContent, envContent, spec, err := a.getStackStorage().ReadStackFiles(name)
		stackDir := a.getStackStorage().GetStackDir(name)

		// If not found in managed storage, ask the runtime where Compose put the
		// project, so a stack brought up with `docker compose up` outside Conman
		// is still readable.
		if err != nil {
			resolvedDir, composeFile, readable := a.stackFromLabels(r.Context(), name)
			if resolvedDir == "" {
				http.Error(w, fmt.Sprintf("Stack %q configuration not found: %v", name, err), http.StatusNotFound)
				return
			}
			if !readable {
				// "We do not know where this is" and "we know where it is but were
				// never mounted onto it" need different fixes; the second is the
				// usual one for a containerised agent.
				http.Error(w, fmt.Sprintf(
					"Stack %q lives in %s on the Docker host, which this agent cannot read. "+
						"Mount that directory into the agent container to edit this stack's files.",
					name, resolvedDir), http.StatusNotFound)
				return
			}
			stackDir = resolvedDir

			if composeFile == "" {
				http.Error(w, fmt.Sprintf("No compose file found in %s", resolvedDir), http.StatusNotFound)
				return
			}
			composeBytes, readErr := os.ReadFile(composeFile)
			if readErr != nil {
				http.Error(w, fmt.Sprintf("Could not read %s: %v", composeFile, readErr), http.StatusInternalServerError)
				return
			}
			composeContent = string(composeBytes)

			// Try reading .env
			if envBytes, readErr := os.ReadFile(filepath.Join(resolvedDir, ".env")); readErr == nil {
				envContent = string(envBytes)
			}
		}

		// The UI needs to know which files exist before it can offer to edit
		// them, and "extra_files: true" is how an old agent (which ignores the
		// fields) is detected instead of silently dropping the user's files.
		files, filesErr := stack.ListExtraFiles(stackDir)
		if filesErr != nil {
			log.Printf("stack %q: file inventory failed: %v", name, filesErr)
		}
		if files == nil {
			files = []stack.StackFileInventoryEntry{}
		}

		resp := map[string]interface{}{
			"name":            name,
			"compose_content": composeContent,
			"env_content":     envContent,
			"parsed_env":      stack.ParseEnvContent(envContent),
			"directory":       stackDir,
			"spec":            spec,
			"files":           files,
			"capabilities":    map[string]bool{"extra_files": true},
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)

	case http.MethodPost, http.MethodPut:
		var req stack.ReconcileRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, fmt.Sprintf("Invalid request body: %v", err), http.StatusBadRequest)
			return
		}

		if req.Name == "" {
			http.Error(w, "Field 'name' is required", http.StatusBadRequest)
			return
		}
		if !stack.ValidStackName(req.Name) {
			http.Error(w, "Invalid stack name: only [A-Za-z0-9._-] characters are allowed", http.StatusBadRequest)
			return
		}
		// API boundary: target_service reaches "docker compose up" argv.
		if req.TargetService != "" && !stack.ValidServiceName(req.TargetService) {
			http.Error(w, "Invalid target service: only [a-z0-9][a-z0-9_-] characters are allowed", http.StatusBadRequest)
			return
		}

		result, err := stack.ReconcileStack(r.Context(), a.getStackStorage(), req)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"error":  err.Error(),
				"result": result,
			})
			return
		}

		// Update registry with persistent stack directory
		if err := a.updateStackRegistry(func(reg map[string]string) {
			reg[req.Name] = a.getStackStorage().GetStackDir(req.Name)
		}); err != nil {
			log.Printf("Failed to update stack registry for %q: %v", req.Name, err)
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)

	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleStackConfigFile streams one support file out of a stack directory so the
// UI can show its contents lazily. The list endpoint deliberately omits
// contents (a stack may carry a 10 MB SQL seed); the editor fetches a file only
// when the operator clicks it.
func (a *Agent) handleStackConfigFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := r.URL.Query().Get("name")
	if name == "" {
		name = r.URL.Query().Get("stack")
	}
	if name == "" {
		http.Error(w, "Missing 'name' query parameter", http.StatusBadRequest)
		return
	}
	if !stack.ValidStackName(name) {
		http.Error(w, "Invalid stack name", http.StatusBadRequest)
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" {
		http.Error(w, "Missing 'path' query parameter", http.StatusBadRequest)
		return
	}

	stackDir := a.resolveStackDir(name)
	if stackDir == "" {
		http.Error(w, "Stack directory not found", http.StatusNotFound)
		return
	}

	content, binary, size, err := stack.ReadStackFile(stackDir, rel)
	if err != nil {
		http.Error(w, fmt.Sprintf("Cannot read %s: %v", rel, err), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"path":    rel,
		"content": content,
		"binary":  binary,
		"size":    size,
	})
}

// handleAdoptContainerToStack reverse-engineers a running container into a persistent stack
func (a *Agent) handleAdoptContainerToStack(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		ContainerID string `json:"container_id"`
		StackName   string `json:"stack_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("Invalid request body: %v", err), http.StatusBadRequest)
		return
	}

	if req.ContainerID == "" {
		http.Error(w, "Missing 'container_id' field", http.StatusBadRequest)
		return
	}

	inspect, err := a.dockerClient().ContainerInspect(r.Context(), req.ContainerID)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to inspect container: %v", err), http.StatusNotFound)
		return
	}

	stackName := strings.TrimSpace(req.StackName)
	if stackName == "" {
		stackName = strings.TrimPrefix(inspect.Name, "/")
	}
	if !stack.ValidStackName(stackName) {
		http.Error(w, "Invalid stack name: only [A-Za-z0-9._-] characters are allowed", http.StatusBadRequest)
		return
	}

	composeContent, envContent, err := stack.SynthesizeComposeFromInspect(stackName, &inspect)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to synthesize compose from container: %v", err), http.StatusInternalServerError)
		return
	}

	spec, err := a.getStackStorage().WriteStackFiles(stackName, composeContent, envContent, "adopted")
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to persist adopted stack files: %v", err), http.StatusInternalServerError)
		return
	}

	if err := a.updateStackRegistry(func(reg map[string]string) {
		reg[stackName] = spec.Directory
	}); err != nil {
		log.Printf("Failed to update stack registry for %q: %v", stackName, err)
	}

	resp := map[string]interface{}{
		"success":         true,
		"stack_name":      stackName,
		"compose_content": composeContent,
		"env_content":     envContent,
		"parsed_env":      stack.ParseEnvContent(envContent),
		"spec":            spec,
		"directory":       spec.Directory,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
