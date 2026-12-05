package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"conman-agent/internal/stack"
)

// Import / export endpoints.
//
// The flow is intentionally two-step: preview, then commit. Every comparable
// product (Portainer, Dockge, Coolify) deploys the moment you submit, so a wrong
// compose file is discovered by the deploy failing. Here the extracted tree is
// staged, validated and described first, and only the second call writes into
// managed storage.

// maxImportUpload caps an archive upload. stack.MaxArchiveTotalBytes then caps
// what may be extracted, so a compressed payload cannot buy extra disk.
const maxImportUpload = stack.MaxArchiveTotalBytes + (16 << 20)

// importRequest is the JSON body for the directory and git preview endpoints and
// for every commit call.
type importRequest struct {
	Name              string   `json:"name"`
	Directory         string   `json:"directory,omitempty"`
	URL               string   `json:"url,omitempty"`
	Ref               string   `json:"ref,omitempty"`
	Subdir            string   `json:"subdir,omitempty"`
	ComposeFile       string   `json:"compose_file,omitempty"`
	ExtraComposeFiles []string `json:"extra_compose_files,omitempty"`
	IncludeEnv        bool     `json:"include_env,omitempty"`
	Replace           bool     `json:"replace,omitempty"`
	ImportID          string   `json:"import_id,omitempty"`

	// Credentials are accepted only on the preview call and only for the
	// duration of the clone. They are never written to disk or echoed back.
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	PrivateKeyPEM string `json:"private_key,omitempty"`
	Passphrase    string `json:"passphrase,omitempty"`
}

func (r importRequest) options() stack.ImportOptions {
	return stack.ImportOptions{
		Name:              r.Name,
		ComposeFile:       r.ComposeFile,
		ExtraComposeFiles: r.ExtraComposeFiles,
		IncludeEnv:        r.IncludeEnv,
		Replace:           r.Replace,
		Reference:         r.Ref,
	}
}

func (r importRequest) auth() *stack.GitAuth {
	if r.Username == "" && r.Password == "" && r.PrivateKeyPEM == "" {
		return nil
	}
	return &stack.GitAuth{
		Username:      r.Username,
		Password:      r.Password,
		PrivateKeyPEM: r.PrivateKeyPEM,
		Passphrase:    r.Passphrase,
	}
}

func decodeImportRequest(w http.ResponseWriter, r *http.Request) (importRequest, bool) {
	var req importRequest
	// A private key is not a large payload; 4 KiB keys plus JSON fit far below
	// this cap, and the limit keeps a hostile body from being parsed.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body: "+err.Error(), http.StatusBadRequest)
		return req, false
	}
	return req, true
}

// stageAndPreview extracts (or walks) a source, builds the preview and registers
// it so a following commit can reuse it without re-uploading.
func (a *Agent) stageAndPreview(w http.ResponseWriter, kind string, st *stack.Source, opts stack.ImportOptions, ref, commit string) {
	a.stageAndPreviewRoot(w, kind, st, opts, ref, commit, "")
}

// stageAndPreviewRoot is stageAndPreview with an explicit cleanup root. A git
// import stages inside a temporary root that also holds the clone, so dropping
// the preview has to remove the root rather than just the staged tree.
func (a *Agent) stageAndPreviewRoot(w http.ResponseWriter, kind string, st *stack.Source, opts stack.ImportOptions, ref, commit, cleanupRoot string) {
	preview, err := a.stackStore.Preview(kind, st, opts, ref, commit, st.Refused())
	if err != nil {
		writeStackError(w, err)
		return
	}
	id, err := a.staging.Put(st.Dir(), cleanupRoot, kind, ref, commit, preview.RootPrefix)
	if err != nil {
		writeStackError(w, err)
		return
	}
	writeStackJSON(w, http.StatusOK, map[string]any{
		"import_id":  id,
		"preview":    preview,
		"expires_in": int(stack.StagingTTL.Seconds()),
	})
}

// handleImportArchivePreview accepts a zip upload and describes it.
func (a *Agent) handleImportArchivePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxImportUpload)
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		http.Error(w, "Failed to parse upload: "+err.Error(), http.StatusBadRequest)
		return
	}
	defer r.MultipartForm.RemoveAll()

	hdrs := r.MultipartForm.File["file"]
	if len(hdrs) == 0 {
		// A single unnamed file field is what a plain <input type=file> sends.
		for _, v := range r.MultipartForm.File {
			if len(v) > 0 {
				hdrs = v
				break
			}
		}
	}
	if len(hdrs) == 0 {
		http.Error(w, "No archive uploaded (send a multipart field named \"file\")", http.StatusBadRequest)
		return
	}
	if !strings.EqualFold(filepath.Ext(hdrs[0].Filename), ".zip") {
		http.Error(w, "Only .zip archives are supported", http.StatusBadRequest)
		return
	}
	f, err := hdrs[0].Open()
	if err != nil {
		http.Error(w, "Failed to read uploaded archive: "+err.Error(), http.StatusBadRequest)
		return
	}
	defer f.Close()

	opts := stack.ImportOptions{
		Name:              r.URL.Query().Get("name"),
		ComposeFile:       r.URL.Query().Get("compose_file"),
		IncludeEnv:        r.URL.Query().Get("include_env") == "true",
		Replace:           r.URL.Query().Get("replace") == "true",
		ExtraComposeFiles: splitList(r.URL.Query().Get("extra_compose_files")),
	}
	st, err := a.stackStore.StageZip(f, hdrs[0].Size)
	if err != nil {
		writeStackError(w, err)
		return
	}
	a.stageAndPreview(w, "archive", st, opts, "", "")
}

// handleImportDirectoryPreview stages an on-host directory. The path must fall
// inside CONMAN_IMPORT_ROOTS (or the agent's own storage root); without that
// allow-list, anyone able to reach the agent could copy /etc into a stack and
// download it back.
func (a *Agent) handleImportDirectoryPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	req, ok := decodeImportRequest(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(req.Directory) == "" {
		http.Error(w, "directory is required", http.StatusBadRequest)
		return
	}
	roots, err := a.importRoots()
	if err != nil {
		writeStackError(w, err)
		return
	}
	st, err := a.stackStore.StageDirectory(req.Directory, roots, req.options())
	if err != nil {
		writeStackError(w, err)
		return
	}
	a.stageAndPreview(w, "directory", st, req.options(), "", "")
}

// handleImportGitPreview clones a repository into staging and describes it.
func (a *Agent) handleImportGitPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	req, ok := decodeImportRequest(w, r)
	if !ok {
		return
	}
	// The clone lands in a fresh temporary directory owned by the staging store,
	// so a caller cannot point it at an arbitrary path.
	pattern := "conman-stack-git-*"
	tmp, err := os.MkdirTemp("", pattern)
	if err != nil {
		http.Error(w, "Failed to prepare staging: "+err.Error(), http.StatusInternalServerError)
		return
	}
	work := filepath.Join(tmp, "repo")

	roots, rootErr := a.importRoots()
	if rootErr != nil {
		http.Error(w, rootErr.Error(), http.StatusInternalServerError)
		return
	}

	src, err := stack.CloneTo(work, stack.GitCloneOptions{
		URL:        req.URL,
		Ref:        req.Ref,
		Subdir:     req.Subdir,
		Auth:       req.auth(),
		LocalRoots: roots,
	})
	// The clone is the only thing that needed the credential. Erase it now so no
	// later error path, log line or response can carry it.
	req.PrivateKeyPEM, req.Password, req.Passphrase = "", "", ""

	if err != nil {
		_ = os.RemoveAll(tmp)
		writeStackError(w, err)
		return
	}

	opts := req.options()
	// A repository should take its name from the repository, not from the temp
	// directory it happened to be cloned into.
	if opts.Name == "" {
		opts.Name = repoNameFromURL(req.URL)
	}
	st, err := a.stackStore.LoadStaged(src.Dir)
	if err != nil {
		_ = os.RemoveAll(tmp)
		writeStackError(w, err)
		return
	}
	// The staged tree lives inside tmp, which also holds the clone; the staging
	// store owns tmp for the lifetime of the preview.
	a.stageAndPreviewRoot(w, "git", st, opts, src.Ref, src.Commit, tmp)
}

// handleImportCommit installs a previously previewed import.
func (a *Agent) handleImportCommit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	req, ok := decodeImportRequest(w, r)
	if !ok {
		return
	}
	if req.ImportID == "" {
		http.Error(w, "import_id is required; call a preview endpoint first", http.StatusBadRequest)
		return
	}
	staged, ok := a.staging.Get(req.ImportID)
	if !ok {
		http.Error(w, "This preview has expired or was already used; run the preview again", http.StatusGone)
		return
	}

	opts := req.options()
	st, err := a.stackStore.LoadStaged(staged.Dir)
	if err != nil {
		writeStackError(w, err)
		return
	}
	preview, err := a.stackStore.Preview(staged.Kind, st, opts, staged.Ref, staged.Commit, nil)
	if err != nil {
		writeStackError(w, err)
		return
	}

	// Snapshot before replacing so a failed deploy can be rolled back with the
	// existing restore path rather than leaving a broken stack in place.
	// The stack already on disk is renamed aside by CommitImport, so the backup
	// has to be taken against the *existing* directory before that happens.
	var backupTaken bool
	if existing := a.resolveStackDir(preview.SuggestedName); existing != "" {
		if berr := stack.CreateStackBackup(existing); berr == nil {
			backupTaken = true
		} else {
			log.Printf("Import of %q proceeded without a backup: %v", preview.SuggestedName, berr)
		}
	}

	res, err := a.getStackStorage().CommitImport(&preview, staged.Dir, opts)
	if err != nil {
		writeStackError(w, err)
		return
	}
	a.staging.Drop(req.ImportID)

	if err := a.updateStackRegistry(func(reg map[string]string) {
		reg[res.Name] = res.Directory
	}); err != nil {
		log.Printf("Imported stack %q is on disk but the stack registry is unreadable: %v", res.Name, err)
	}

	resp := map[string]any{
		"status":  "imported",
		"stack":   res,
		"backup":  backupTaken,
		"message": "Imported. Deploy it to start the services.",
	}
	if len(res.OutsideSourceRoot) > 0 {
		resp["warning"] = fmt.Sprintf(
			"%d file(s) above the compose file's directory were not imported: %s",
			len(res.OutsideSourceRoot), strings.Join(res.OutsideSourceRoot, ", "))
	}
	writeStackJSON(w, http.StatusCreated, resp)
}

// handleExportArchiveSummary describes what an export would contain.
func (a *Agent) handleExportArchiveSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_, dir, ok := a.stackDirFromQuery(w, r)
	if !ok {
		return
	}
	opts := stack.ExportOptions{EnvPolicy: envPolicyFromRequest(r)}
	sum, err := stack.SummarizeExport(dir, opts)
	if err != nil {
		writeStackError(w, err)
		return
	}
	writeStackJSON(w, http.StatusOK, sum)
}

// handleExportArchive streams a stack directory as a zip download.
func (a *Agent) handleExportArchive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name, dir, ok := a.stackDirFromQuery(w, r)
	if !ok {
		return
	}
	opts := stack.ExportOptions{EnvPolicy: envPolicyFromRequest(r)}

	// The header must be set before the first write, and the filename is quoted
	// so a name containing a space cannot break the header.
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s.zip\"", name))
	if err := stack.WriteExportArchive(w, dir, opts); err != nil {
		// Headers are already sent, so this can only be logged.
		log.Printf("Failed to export stack %q: %v", name, err)
	}
}

// handleExportGit pushes a stack directory to a git remote.
func (a *Agent) handleExportGit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Name          string `json:"name"`
		URL           string `json:"url"`
		Ref           string `json:"ref"`
		Message       string `json:"message"`
		Author        string `json:"author"`
		Email         string `json:"email"`
		Force         bool   `json:"force"`
		IncludeEnv    bool   `json:"include_env"`
		Username      string `json:"username"`
		Password      string `json:"password"`
		PrivateKeyPEM string `json:"private_key"`
		Passphrase    string `json:"passphrase"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	// stackDirForName returns (name, dir, ok).
	_, dir, ok := a.stackDirForName(w, req.Name)
	if !ok {
		return
	}

	// Pushing copies the tree into a repository that outlives the stack, so the
	// environment has to be deliberately excluded the same way an archive export
	// excludes it. Without this the "push to my repo" button would leak .env to
	// whatever remote was configured.
	work, err := os.MkdirTemp("", "conman-git-export-*")
	if err != nil {
		http.Error(w, "Failed to prepare export: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer os.RemoveAll(work)

	src := dir
	if !req.IncludeEnv {
		filtered := filepath.Join(work, "tree")
		if err := copyStackTree(dir, filtered, false); err != nil {
			writeStackError(w, err)
			return
		}
		src = filtered
	}

	pushRoots, rootErr := a.importRoots()
	if rootErr != nil {
		http.Error(w, rootErr.Error(), http.StatusInternalServerError)
		return
	}

	commit, err := stack.PushDir(src, stack.GitPushOptions{
		URL:        req.URL,
		Ref:        req.Ref,
		Message:    req.Message,
		Author:     req.Author,
		Email:      req.Email,
		Force:      req.Force,
		LocalRoots: pushRoots,
		Auth: &stack.GitAuth{
			Username:      req.Username,
			Password:      req.Password,
			PrivateKeyPEM: req.PrivateKeyPEM,
			Passphrase:    req.Passphrase,
		},
	})
	if errors.Is(err, stack.ErrNothingToPush) {
		// The remote already holds exactly this tree. Pressing "push" twice has to
		// look like success, because that is what happened to the remote.
		writeStackJSON(w, http.StatusOK, map[string]string{"status": "unchanged", "commit": ""})
		return
	}
	if err != nil {
		writeStackError(w, err)
		return
	}
	writeStackJSON(w, http.StatusOK, map[string]string{"status": "pushed", "commit": commit})
}

// importRoots returns the directories a client may import from. An unset
// CONMAN_IMPORT_ROOTS means directory import is disabled, because the default
// cannot safely be "anything on this host".
func (a *Agent) importRoots() ([]string, error) {
	raw := strings.TrimSpace(os.Getenv("CONMAN_IMPORT_ROOTS"))
	if raw == "" {
		// The agent's own storage root is always importable: it is a tree the
		// agent itself wrote, which makes "duplicate this stack" work with no
		// configuration at all.
		return []string{a.getStackStorage().BaseDir}, nil
	}
	var roots []string
	for _, p := range filepath.SplitList(raw) {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, fmt.Errorf("invalid CONMAN_IMPORT_ROOTS entry %q: %w", p, err)
		}
		if real, rerr := filepath.EvalSymlinks(abs); rerr == nil {
			abs = real
		}
		roots = append(roots, abs)
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("CONMAN_IMPORT_ROOTS is set but contains no usable path")
	}
	return roots, nil
}

func (a *Agent) stackDirFromQuery(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	name := r.URL.Query().Get("name")
	return a.stackDirForName(w, name)
}

func (a *Agent) stackDirForName(w http.ResponseWriter, name string) (string, string, bool) {
	if name == "" {
		http.Error(w, "Missing stack name", http.StatusBadRequest)
		return "", "", false
	}
	if !stack.ValidStackName(name) {
		http.Error(w, "Invalid stack name", http.StatusBadRequest)
		return "", "", false
	}
	dir := a.resolveStackDir(name)
	if dir == "" {
		http.Error(w, "Stack directory not found", http.StatusNotFound)
		return "", "", false
	}
	return name, dir, true
}

func envPolicyFromRequest(r *http.Request) string {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("env"))) {
	case "include", "values":
		return stack.EnvExportInclude
	case "names", "example":
		return stack.EnvExportNames
	case "exclude", "":
		return stack.EnvExportExclude
	default:
		return stack.EnvExportExclude
	}
}

func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// repoNameFromURL derives a stack name from a clone URL's last path segment.
func repoNameFromURL(raw string) string {
	s := strings.TrimSuffix(strings.TrimSpace(raw), "/")
	if s == "" {
		return ""
	}
	if i := strings.LastIndexAny(s, "/:"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSuffix(s, ".git")
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = ""
	}
	return s
}

// copyStackTree copies a stack directory, optionally dropping the environment,
// into dst. Used by the git export so a push cannot carry secrets unless asked.
func copyStackTree(src, dst string, includeEnv bool) error {
	return filepath.Walk(src, func(path string, fi os.FileInfo, werr error) error {
		if werr != nil {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dst, 0755)
		}
		relSlash := filepath.ToSlash(rel)
		if fi.IsDir() {
			if stack.IsJunkPath(relSlash) {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, filepath.FromSlash(relSlash)), 0755)
		}
		base := filepath.Base(relSlash)
		// Same rule as the archive export: only the live .env (and its .bak
		// snapshot, which IsInternalStackFile covers) is dropped. Names like
		// .env.production are real compose inputs referenced by env_file:, so
		// dropping them would break the stack that gets pushed.
		if !includeEnv && base == ".env" {
			return nil
		}
		if stack.IsInternalStackFile(relSlash) || stack.IsJunkPath(relSlash) || fi.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		safe, err := stack.SafeRelativePath(relSlash)
		if err != nil {
			return err
		}
		target, err := stack.ResolveContained(dst, safe)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
}

// writeStackError maps the import/export engine's errors onto HTTP statuses.
// Validation failures are the caller's fault (400), and a refused replacement is
// a conflict (409) so the UI can offer "replace" instead of showing a wall of
// text.
func writeStackError(w http.ResponseWriter, err error) {
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case errors.Is(err, stack.ErrRefNotFound), errors.Is(err, stack.ErrInvalidGitURL):
		http.Error(w, msg, http.StatusBadRequest)
	case errors.Is(err, stack.ErrNonFastForward):
		http.Error(w, msg, http.StatusConflict)
	case strings.Contains(lower, "already exists"):
		http.Error(w, msg, http.StatusConflict)
	case strings.Contains(lower, "not found"), strings.Contains(lower, "no such file"):
		http.Error(w, msg, http.StatusNotFound)
	case strings.Contains(lower, "expired"):
		http.Error(w, msg, http.StatusGone)
	case strings.HasPrefix(lower, "invalid "),
		strings.Contains(lower, "is required"),
		strings.Contains(lower, "not supported"),
		strings.Contains(lower, "not allowed"),
		strings.Contains(lower, "outside the allowed"),
		strings.Contains(lower, "no compose definition"),
		strings.Contains(lower, "exceeds"),
		strings.Contains(lower, "invalid stack name"),
		strings.Contains(lower, "could not derive"):
		http.Error(w, msg, http.StatusBadRequest)
	default:
		http.Error(w, msg, http.StatusInternalServerError)
	}
}

func writeStackJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("Failed to encode response: %v", err)
	}
}
