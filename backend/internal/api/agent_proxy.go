package api

import (
	"conman-backend/internal/config"
	"conman-backend/internal/models"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

func getUserEmail(r *http.Request) string {
	if u, ok := r.Context().Value(models.UserContextKey).(*models.User); ok && u != nil && u.Email != "" {
		return u.Email
	}
	return "admin"
}

// Generic Proxy function
func (h *AgentHandler) proxyRequest(w http.ResponseWriter, r *http.Request, method string, targetPath string) {
	h.proxyRequestWithClient(w, r, method, targetPath, nil)
}

func currentAgentSecurityConfig() (token, allowlist string, allowInsecureHTTP bool) {
	if config.AppConfig == nil {
		return "", "", false
	}
	return config.AppConfig.AgentToken, config.AppConfig.AgentScrapeAllowlist, config.AppConfig.AgentAllowInsecureHTTP
}

func buildAgentTargetURL(scrapeURL, targetPath string, incomingQuery url.Values, allowlist string, allowInsecureHTTP bool) (*url.URL, error) {
	base, err := validateAgentScrapeURL(scrapeURL, allowlist, allowInsecureHTTP)
	if err != nil {
		return nil, err
	}
	target, err := url.Parse(targetPath)
	if err != nil || target.IsAbs() || target.Host != "" || !strings.HasPrefix(target.Path, "/") {
		return nil, fmt.Errorf("invalid agent proxy path")
	}

	base.Path = target.Path
	base.RawPath = ""
	query := target.Query()
	for key, values := range incomingQuery {
		if isSensitiveAgentQueryKey(key) || query.Has(key) {
			continue
		}
		for _, value := range values {
			query.Add(key, value)
		}
	}
	base.RawQuery = query.Encode()
	return base, nil
}

func isSensitiveAgentQueryKey(key string) bool {
	normalized := strings.ToLower(key)
	normalized = strings.NewReplacer("_", "", "-", "", ".", "").Replace(normalized)
	return strings.Contains(normalized, "token") ||
		strings.Contains(normalized, "secret") ||
		strings.Contains(normalized, "password") ||
		strings.Contains(normalized, "credential") ||
		strings.Contains(normalized, "authorization") ||
		normalized == "key" ||
		normalized == "apikey" ||
		normalized == "xmasterkey" ||
		normalized == "xapikey" ||
		normalized == "xagenttoken"
}

func newAgentHTTPClient(target *url.URL, allowlist string, allowInsecureHTTP bool, timeout time.Duration) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           defaultAgentDialContext(allowlist, target.Scheme, allowInsecureHTTP),
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}
	// No TLSClientConfig override: https requests use Go's normal certificate
	// and hostname verification. Redirects are not followed to avoid moving the
	// PSK to another registered destination.
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (h *AgentHandler) dialAgentWebSocket(r *http.Request, scrapeURL, targetPath string, query url.Values) (*websocket.Conn, *http.Response, error) {
	token, allowlist, allowInsecureHTTP := currentAgentSecurityConfig()
	if !config.IsStrongAgentToken(token) {
		return nil, nil, fmt.Errorf("agent authentication is not configured")
	}
	target, err := buildAgentTargetURL(scrapeURL, targetPath, query, allowlist, allowInsecureHTTP)
	if err != nil {
		return nil, nil, err
	}
	scheme := target.Scheme
	if scheme == "https" {
		target.Scheme = "wss"
	} else if scheme == "http" {
		target.Scheme = "ws"
	} else {
		return nil, nil, fmt.Errorf("unsupported agent scheme")
	}

	dialer := *wsDialer
	dialer.Proxy = nil
	dialer.NetDialContext = defaultAgentDialContext(allowlist, scheme, allowInsecureHTTP)
	headers := make(http.Header)
	headers.Set("X-Agent-Token", token)
	return dialer.DialContext(r.Context(), target.String(), headers)
}

func (h *AgentHandler) proxyRequestWithClient(w http.ResponseWriter, r *http.Request, method, targetPath string, client *http.Client) {
	agentID := chi.URLParam(r, "id")

	h.mu.RLock()
	registeredAgent, exists := h.agents[agentID]
	var agent AgentState
	if exists {
		agent = *registeredAgent
	}
	h.mu.RUnlock()

	if !exists {
		http.Error(w, "Agent not found", http.StatusNotFound)
		return
	}

	token, allowlist, allowInsecureHTTP := currentAgentSecurityConfig()
	if !config.IsStrongAgentToken(token) {
		http.Error(w, "Agent authentication is not configured", http.StatusServiceUnavailable)
		return
	}

	targetURL, err := buildAgentTargetURL(agent.ScrapeURL, targetPath, r.URL.Query(), allowlist, allowInsecureHTTP)
	if err != nil {
		http.Error(w, "Agent scrape URL is not allowed", http.StatusBadGateway)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), method, targetURL.String(), r.Body)
	if err != nil {
		http.Error(w, "Invalid agent proxy request", http.StatusInternalServerError)
		return
	}

	for _, header := range []string{"Content-Type", "Accept", "Range"} {
		for _, value := range r.Header.Values(header) {
			req.Header.Add(header, value)
		}
	}
	req.Header.Set("X-Agent-Token", token)

	if client == nil {
		client = h.proxyHTTPClient
	}
	if client == nil {
		client = newAgentHTTPClient(targetURL, allowlist, allowInsecureHTTP, 30*time.Second)
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("Agent proxy request failed for agent %s: %v", agentID, err)
		http.Error(w, "Failed to contact agent", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	// security: copy only an allowlisted subset of the agent's response
	// headers. Forwarding everything would let a rogue/compromised agent
	// inject Set-Cookie, caching, or content-type headers under the
	// dashboard's own origin (stored XSS / cache poisoning vector).
	for _, k := range proxiedResponseHeaders {
		if v := resp.Header.Values(k); len(v) > 0 {
			w.Header()[k] = v
		}
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)

	// Copy response body
	io.Copy(w, resp.Body)
}

// proxiedResponseHeaders lists agent response headers safe to forward to the
// browser. Content-Type is handled separately; everything else from the agent
// (Set-Cookie, Server, etc.) is dropped.
var proxiedResponseHeaders = []string{
	"Content-Length",
	"Content-Disposition",
	"Content-Range",
	"Accept-Ranges",
	"Cache-Control",
	"ETag",
	"Last-Modified",
}

// -- Container Proxies --

func (h *AgentHandler) ProxyStartContainer(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")
	user := getUserEmail(r)
	if h.Activity != nil {
		h.Activity.RecordUserAction(user, agentID, containerID, "", "container.start")
		go h.Activity.RecordActivity(agentID, "", "container", "started", "info", containerID, "", "user:"+user, "user", fmt.Sprintf("User %s started container", user), "", "", nil, time.Now())
	}
	path := fmt.Sprintf("/api/containers/start?id=%s", url.QueryEscape(containerID))
	h.proxyRequest(w, r, "POST", path)
}

func (h *AgentHandler) ProxyStopContainer(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")
	user := getUserEmail(r)
	if h.Activity != nil {
		h.Activity.RecordUserAction(user, agentID, containerID, "", "container.stop")
		go h.Activity.RecordActivity(agentID, "", "container", "stopped", "info", containerID, "", "user:"+user, "user", fmt.Sprintf("User %s stopped container", user), "", "", nil, time.Now())
	}
	path := fmt.Sprintf("/api/containers/stop?id=%s", url.QueryEscape(containerID))
	h.proxyRequest(w, r, "POST", path)
}

func (h *AgentHandler) ProxyRestartContainer(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")
	user := getUserEmail(r)
	if h.Activity != nil {
		h.Activity.RecordUserAction(user, agentID, containerID, "", "container.restart")
		go h.Activity.RecordActivity(agentID, "", "container", "restarted", "info", containerID, "", "user:"+user, "user", fmt.Sprintf("User %s restarted container", user), "", "", nil, time.Now())
	}
	path := fmt.Sprintf("/api/containers/restart?id=%s", url.QueryEscape(containerID))
	h.proxyRequest(w, r, "POST", path)
}

func (h *AgentHandler) ProxyRemoveContainer(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")
	user := getUserEmail(r)
	if h.Activity != nil {
		h.Activity.RecordUserAction(user, agentID, containerID, "", "container.remove")
		go h.Activity.RecordActivity(agentID, "", "container", "deleted", "warning", containerID, "", "user:"+user, "user", fmt.Sprintf("User %s removed container", user), "", "", nil, time.Now())
	}
	path := fmt.Sprintf("/api/containers/remove?id=%s", url.QueryEscape(containerID))
	h.proxyRequest(w, r, "DELETE", path)
}

// -- Image Proxies --

func (h *AgentHandler) ProxyPullImage(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "image", "pulled", "info", "", "", "user:"+user, "user", fmt.Sprintf("User %s requested image pull", user), "", "", nil, time.Now())
	}
	// Body contains { image: "name" }
	h.proxyRequest(w, r, "POST", "/api/images/pull")
}

func cleanImageIDParam(r *http.Request) string {
	imageID := chi.URLParam(r, "imageId")
	if imageID == "" {
		imageID = r.URL.Query().Get("id")
	}
	for i := 0; i < 3; i++ {
		if strings.Contains(imageID, "%") {
			if unescaped, err := url.QueryUnescape(imageID); err == nil && unescaped != "" {
				imageID = unescaped
			} else {
				break
			}
		} else {
			break
		}
	}
	return strings.TrimSpace(imageID)
}

func (h *AgentHandler) ProxyRemoveImage(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	imageID := cleanImageIDParam(r)
	user := getUserEmail(r)
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "image", "deleted", "warning", imageID, "", "user:"+user, "user", fmt.Sprintf("User %s removed image", user), "", "", nil, time.Now())
	}
	path := fmt.Sprintf("/api/images/remove?id=%s", url.QueryEscape(imageID))
	h.proxyRequest(w, r, "DELETE", path)
}

func (h *AgentHandler) ProxyCheckImageUpdate(w http.ResponseWriter, r *http.Request) {
	imageID := cleanImageIDParam(r)
	path := fmt.Sprintf("/api/images/check-update?id=%s", url.QueryEscape(imageID))
	h.proxyRequest(w, r, "GET", path)
}

// -- Volume Proxies --

func (h *AgentHandler) ProxyListStacks(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "GET", "/api/stacks")
}

func (h *AgentHandler) ProxyCreateStack(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "POST", "/api/stacks")
}

func (h *AgentHandler) ProxyUpStack(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/up?name=%s", url.QueryEscape(stackName))
	h.proxyRequest(w, r, "POST", path)
}

func (h *AgentHandler) ProxyRestartStack(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/restart?name=%s", url.QueryEscape(stackName))
	h.proxyRequest(w, r, "POST", path)
}

func (h *AgentHandler) ProxyRemoveStack(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/remove?name=%s", url.QueryEscape(stackName))
	h.proxyRequest(w, r, "DELETE", path)
}

func (h *AgentHandler) ProxyGetStackConfig(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/config?name=%s", url.QueryEscape(stackName))
	h.proxyRequest(w, r, "GET", path)
}

func (h *AgentHandler) ProxyUpdateStackConfig(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)

	h.proxyRequest(w, r, "POST", "/api/stacks/config")

	if h.Activity != nil {
		h.Activity.RecordUserAction(user, agentID, "", stackName, "stack.reconfigure")
		go h.Activity.RecordActivity(agentID, "", "stack", "reconfigured", "info", "", stackName, "user:"+user, "user", fmt.Sprintf("User %s reconfigured live stack %s", user, stackName), "", "", nil, time.Now())
	}
}

// -- Stack import / export proxies --
//
// Bodies and query strings pass straight through: an archive upload is a
// multipart stream and an archive download is a zip, neither of which the
// dashboard needs to inspect. git credentials are forwarded verbatim and are not
// stored by the server, so nothing on this side can leak them.

// ProxyImportStackArchive forwards a zip upload for preview.
func (h *AgentHandler) ProxyImportStackArchive(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "POST", "/api/stacks/import/archive")
}

// ProxyImportStackDirectory forwards a local-directory preview request.
func (h *AgentHandler) ProxyImportStackDirectory(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "stack", "import-previewed", "info", "", "", "user:"+user, "user", fmt.Sprintf("User %s previewed a directory import", user), "", "", nil, time.Now())
	}
	h.proxyRequest(w, r, "POST", "/api/stacks/import/directory")
}

// ProxyImportStackGit forwards a git-clone preview request.
func (h *AgentHandler) ProxyImportStackGit(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "stack", "import-previewed", "info", "", "", "user:"+user, "user", fmt.Sprintf("User %s previewed a git import", user), "", "", nil, time.Now())
	}
	h.proxyRequest(w, r, "POST", "/api/stacks/import/git")
}

// ProxyCommitStackImport installs a previously previewed import.
func (h *AgentHandler) ProxyCommitStackImport(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)
	h.proxyRequest(w, r, "POST", "/api/stacks/import/commit")
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "stack", "imported", "info", "", "", "user:"+user, "user", fmt.Sprintf("User %s imported a stack", user), "", "", nil, time.Now())
	}
}

// ProxyExportStackArchive streams a stack back as a zip download.
func (h *AgentHandler) ProxyExportStackArchive(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/export/archive?name=%s", url.QueryEscape(stackName))
	h.proxyRequest(w, r, "GET", path)
}

// ProxyExportStackSummary describes a prospective export.
func (h *AgentHandler) ProxyExportStackSummary(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/export/summary?name=%s", url.QueryEscape(stackName))
	h.proxyRequest(w, r, "GET", path)
}

// ProxyExportStackGit pushes a stack directory to a git remote.
func (h *AgentHandler) ProxyExportStackGit(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)
	h.proxyRequest(w, r, "POST", "/api/stacks/export/git")
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "stack", "exported", "info", "", "", "user:"+user, "user", fmt.Sprintf("User %s pushed a stack to a git remote", user), "", "", nil, time.Now())
	}
}

func (h *AgentHandler) ProxyAdoptContainerToStack(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)

	h.proxyRequest(w, r, "POST", "/api/containers/adopt-stack")

	if h.Activity != nil {
		h.Activity.RecordUserAction(user, agentID, containerID, "", "container.adopt_stack")
		go h.Activity.RecordActivity(agentID, "", "container", "adopted", "info", containerID, "", "user:"+user, "user", fmt.Sprintf("User %s adopted container %s into a declarative stack", user, containerID), "", "", nil, time.Now())
	}
}

func (h *AgentHandler) ProxyCreateVolume(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "POST", "/api/volumes/create")
}

func (h *AgentHandler) ProxyRemoveVolume(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	path := fmt.Sprintf("/api/volumes/remove?name=%s", url.QueryEscape(name))
	h.proxyRequest(w, r, "DELETE", path)
}

func (h *AgentHandler) ProxyBrowseVolume(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	path := fmt.Sprintf("/api/volumes/browse?name=%s", url.QueryEscape(name))
	h.proxyRequest(w, r, "POST", path)
}

// -- Network Proxies --

func (h *AgentHandler) ProxyCreateNetwork(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "POST", "/api/networks/create")
}

func (h *AgentHandler) ProxyRemoveNetwork(w http.ResponseWriter, r *http.Request) {
	networkID := chi.URLParam(r, "networkId")
	path := fmt.Sprintf("/api/networks/remove?id=%s", url.QueryEscape(networkID))
	h.proxyRequest(w, r, "DELETE", path)
}

func (h *AgentHandler) ProxyConnectNetwork(w http.ResponseWriter, r *http.Request) {
	networkID := chi.URLParam(r, "networkId")
	path := fmt.Sprintf("/api/networks/connect?id=%s", url.QueryEscape(networkID))
	h.proxyRequest(w, r, "POST", path)
}

func (h *AgentHandler) ProxyDuplicateNetwork(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "networkId")
	path := fmt.Sprintf("/api/networks/duplicate?id=%s", url.QueryEscape(id))
	h.proxyRequest(w, r, "POST", path)
}

// -- File Download Proxy --
func (h *AgentHandler) ProxyDownloadFile(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")
	path := fmt.Sprintf("/api/files/download?id=%s", url.QueryEscape(containerID))
	h.proxyRequest(w, r, "GET", path)
}

// ProxyUploadFile proxies multipart or raw file upload to agent
func (h *AgentHandler) ProxyUploadFile(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")
	user := getUserEmail(r)
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "container", "file_upload", "info", containerID, "", "user:"+user, "user", fmt.Sprintf("User %s uploaded file to container %s", user, containerID), "", "", nil, time.Now())
	}
	path := fmt.Sprintf("/api/files/upload?id=%s", url.QueryEscape(containerID))
	h.proxyRequest(w, r, "POST", path)
}

// ProxyUpdateContainer proxies live resource tuning (docker update) to agent
func (h *AgentHandler) ProxyUpdateContainer(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")
	user := getUserEmail(r)
	if h.Activity != nil {
		h.Activity.RecordUserAction(user, agentID, containerID, "", "container.update")
		go h.Activity.RecordActivity(agentID, "", "container", "updated", "info", containerID, "", "user:"+user, "user", fmt.Sprintf("User %s updated container %s resources", user, containerID), "", "", nil, time.Now())
	}
	path := fmt.Sprintf("/api/containers/update?id=%s", url.QueryEscape(containerID))
	h.proxyRequest(w, r, "POST", path)
}

// -- Inspect Proxies (Moved from agents.go) --

func (h *AgentHandler) ProxyInspectContainer(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")
	path := fmt.Sprintf("/api/containers/inspect?id=%s", url.QueryEscape(containerID))
	h.proxyRequest(w, r, "GET", path)
}

func (h *AgentHandler) ProxyInspectImage(w http.ResponseWriter, r *http.Request) {
	imageID := cleanImageIDParam(r)
	path := fmt.Sprintf("/api/images/inspect?id=%s", url.QueryEscape(imageID))
	h.proxyRequest(w, r, "GET", path)
}

func (h *AgentHandler) ProxyInspectNetwork(w http.ResponseWriter, r *http.Request) {
	networkID := chi.URLParam(r, "networkId")
	path := fmt.Sprintf("/api/networks/inspect?id=%s", url.QueryEscape(networkID))
	h.proxyRequest(w, r, "GET", path)
}

func (h *AgentHandler) ProxyInspectVolume(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	path := fmt.Sprintf("/api/volumes/inspect?name=%s", url.QueryEscape(name))
	h.proxyRequest(w, r, "GET", path)
}

func (h *AgentHandler) ProxySystemDF(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "GET", "/api/system/df")
}

// Prune Proxies
func (h *AgentHandler) ProxyPruneContainers(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "POST", "/api/containers/prune")
}

func (h *AgentHandler) ProxyPruneImages(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "POST", "/api/images/prune")
}

func (h *AgentHandler) ProxyPruneVolumes(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "POST", "/api/volumes/prune")
}

func (h *AgentHandler) ProxyPruneNetworks(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "POST", "/api/networks/prune")
}

func (h *AgentHandler) ProxySystemPrune(w http.ResponseWriter, r *http.Request) {
	h.proxyRequest(w, r, "POST", "/api/system/prune")
}

func (h *AgentHandler) ProxyContainerTop(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")
	path := fmt.Sprintf("/api/containers/top?id=%s", url.QueryEscape(containerID))
	h.proxyRequest(w, r, "GET", path)
}

func (h *AgentHandler) ProxyScanImage(w http.ResponseWriter, r *http.Request) {
	imageID := cleanImageIDParam(r)
	imageRef := r.URL.Query().Get("image")
	force := r.URL.Query().Get("force")
	path := fmt.Sprintf("/api/images/scan?id=%s&image=%s&force=%s", url.QueryEscape(imageID), url.QueryEscape(imageRef), url.QueryEscape(force))
	h.proxyRequest(w, r, "POST", path)
}

func (h *AgentHandler) ProxyGetImageVulnerabilities(w http.ResponseWriter, r *http.Request) {
	imageID := cleanImageIDParam(r)
	imageRef := r.URL.Query().Get("image")
	path := fmt.Sprintf("/api/images/vulnerabilities?id=%s&image=%s", url.QueryEscape(imageID), url.QueryEscape(imageRef))
	h.proxyRequest(w, r, "GET", path)
}
