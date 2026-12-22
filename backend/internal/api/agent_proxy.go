package api

import (
	"bytes"
	"conman-backend/internal/config"
	"conman-backend/internal/models"
	"conman-backend/pkg/protocol"
	"context"
	"encoding/json"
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

// Timeout budget for proxied agent calls. The chain has to be strictly
// decreasing from the browser inwards to the agent, otherwise the *middle*
// hop cancels a healthy operation and nobody can tell why:
//
//	frontend 180s  >  server write 165s  >  proxy long 150s  >  agent git 120s
//
// The agent owns the real work (agent/internal/stack/gitrepo.go
// DefaultGitTimeout), so it must be the shortest budget and the one that
// produces the error the operator actually sees. Everything on the control
// plane side exists only to stop a dead agent from pinning a connection
// forever. The numbers live here rather than in the agent module because
// backend/ and agent/ are separate Go modules and cannot share a constant;
// if DefaultGitTimeout ever changes, these go up with it.
//
// The server's own write deadline (cmd/server/main.go) is derived from
// AgentProxyLongTimeout so the two can never drift apart.
const (
	// AgentProxyLongTimeout bounds stack import / export / git-push calls, the
	// ones that clone, build or push. It must exceed the agent's own budget so
	// the agent, not the control plane, decides that a clone failed. Exported
	// because cmd/server derives the HTTP server's write deadline from it.
	AgentProxyLongTimeout = 150 * time.Second

	// agentProxyLongHeaderTimeout is how long the proxy waits for the agent to
	// start answering a long-running call. It tracks AgentProxyLongTimeout:
	// an agent that is cloning has not produced response headers yet, so a
	// shorter value here would silently cancel exactly what the long client
	// exists to allow.
	agentProxyLongHeaderTimeout = 150 * time.Second

	// agentProxyShortTimeout bounds every other proxied call (status, lists,
	// container ops). Those answer in milliseconds; keeping them at 30s means
	// a wedged agent still fails fast on the dashboard instead of hanging a
	// request slot for two and a half minutes.
	agentProxyShortTimeout = 30 * time.Second

	// agentProxyShortHeaderTimeout is the response-header budget for the
	// short path. Deliberately half of the total so a connection that connects
	// but never answers is identified as such.
	agentProxyShortHeaderTimeout = 15 * time.Second
)

// Generic Proxy function
func (h *AgentHandler) proxyRequest(w http.ResponseWriter, r *http.Request, method string, targetPath string) {
	h.proxyRequestWithClient(w, r, method, targetPath, nil, false)
}

// proxyLongRequest is proxyRequest for the handlers that are allowed to run for
// minutes: stack import / export / git-push, and the disk-usage scan. Using
// proxyRequest for one of these reintroduces the original bug: the 30s client
// aborts while the agent is still cloning.
func (h *AgentHandler) proxyLongRequest(w http.ResponseWriter, r *http.Request, method string, targetPath string) {
	h.proxyRequestWithClient(w, r, method, targetPath, nil, true)
}

// agentRefreshTimeout bounds the POST /api/refresh call made after a successful
// mutation. The agent runs a full collection synchronously, so it is given
// more room than a list read but still far less than the mutation budgets.
const agentRefreshTimeout = 10 * time.Second

// agentRefreshMaxBytes caps the refresh response. It matches the push path
// (ReceiveReport) because the body is the same full AgentReport inventory.
const agentRefreshMaxBytes = 25 << 20

// refreshAgent asks the agent for a fresh full report and applies it to the
// live state, so the dashboard stops showing the pre-mutation inventory. It
// reaches the agent exactly like proxyRequestWithClient does: same scrape URL
// validation and allowlist, same X-Agent-Token, same transport construction.
// Any failure (agent without /api/refresh, transport error, bad body) is
// returned to the caller, which only logs it.
func (h *AgentHandler) refreshAgent(ctx context.Context, agentID string) error {
	h.mu.RLock()
	agent, exists := h.agents[agentID]
	var scrapeURL string
	if exists {
		scrapeURL = agent.ScrapeURL
	}
	h.mu.RUnlock()
	if !exists {
		return fmt.Errorf("agent %s not registered", agentID)
	}

	token, allowlist, allowInsecureHTTP := currentAgentSecurityConfig()
	if !config.IsStrongAgentToken(token) {
		return fmt.Errorf("agent authentication is not configured")
	}
	targetURL, err := buildAgentTargetURL(scrapeURL, "/api/refresh", nil, allowlist, allowInsecureHTTP)
	if err != nil {
		return fmt.Errorf("agent scrape URL is not allowed")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL.String(), http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Agent-Token", token)

	client := h.proxyHTTPClient
	if client == nil {
		client = newAgentHTTPClient(targetURL, allowlist, allowInsecureHTTP, agentRefreshTimeout, agentRefreshTimeout)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("agent refresh returned HTTP %d", resp.StatusCode)
	}

	var rep protocol.AgentReport
	if err := json.NewDecoder(io.LimitReader(resp.Body, agentRefreshMaxBytes)).Decode(&rep); err != nil {
		return fmt.Errorf("decode agent refresh: %w", err)
	}
	if !h.applyReport(agentID, &rep, time.Now()) {
		return fmt.Errorf("agent %s not registered", agentID)
	}
	return nil
}

// bufferedResponse is an in-memory http.ResponseWriter. proxyMutation proxies
// into it so the agent's answer can be inspected (2xx?) and the state refreshed
// before anything reaches the browser. It is not an httptest recorder: it lives
// in production code and has no test-only behaviour.
type bufferedResponse struct {
	header      http.Header
	status      int
	wroteHeader bool
	body        bytes.Buffer
}

func newBufferedResponse() *bufferedResponse {
	return &bufferedResponse{header: make(http.Header), status: http.StatusOK}
}

func (b *bufferedResponse) Header() http.Header { return b.header }

func (b *bufferedResponse) WriteHeader(code int) {
	if b.wroteHeader {
		return
	}
	b.wroteHeader = true
	b.status = code
}

func (b *bufferedResponse) Write(p []byte) (int, error) {
	b.wroteHeader = true
	return b.body.Write(p)
}

func (b *bufferedResponse) writeTo(w http.ResponseWriter) {
	for k, v := range b.header {
		w.Header()[k] = v
	}
	w.WriteHeader(b.status)
	_, _ = w.Write(b.body.Bytes())
}

// statusRecorder passes writes straight through to the client while remembering
// the status, for the long path where buffering the whole response is wrong.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(p []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(p)
}

func isSuccessStatus(code int) bool {
	return code >= 200 && code <= 299
}

// proxyMutation proxies a state-changing agent call and makes the dashboard see
// its effect. On a 2xx answer the agent is refreshed synchronously, before the
// response is written, so a client that receives the response reads fresh
// state. Refresh failures are logged and never change the response.
func (h *AgentHandler) proxyMutation(w http.ResponseWriter, r *http.Request, method, targetPath string) {
	agentID := chi.URLParam(r, "id")
	rec := newBufferedResponse()
	h.proxyRequestWithClient(rec, r, method, targetPath, nil, false)

	if isSuccessStatus(rec.status) {
		// Background-derived: a client that hung up must not cut the refresh short.
		ctx, cancel := context.WithTimeout(context.Background(), agentRefreshTimeout)
		if err := h.refreshAgent(ctx, agentID); err != nil {
			log.Printf("Agent refresh after mutation failed for agent %s: %v", agentID, err)
		}
		cancel()
	}
	rec.writeTo(w)
}

// proxyLongMutation is proxyMutation for long-running stack operations. The
// response streams straight to the client without waiting, and the refresh runs
// in the background once the operation has completed.
func (h *AgentHandler) proxyLongMutation(w http.ResponseWriter, r *http.Request, method, targetPath string) {
	agentID := chi.URLParam(r, "id")
	sr := &statusRecorder{ResponseWriter: w}
	h.proxyRequestWithClient(sr, r, method, targetPath, nil, true)

	if isSuccessStatus(sr.status) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), agentRefreshTimeout)
			defer cancel()
			if err := h.refreshAgent(ctx, agentID); err != nil {
				log.Printf("Agent refresh after long mutation failed for agent %s: %v", agentID, err)
			}
		}()
	}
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

func newAgentHTTPClient(target *url.URL, allowlist string, allowInsecureHTTP bool, timeout, responseHeaderTimeout time.Duration) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           defaultAgentDialContext(allowlist, target.Scheme, allowInsecureHTTP),
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: responseHeaderTimeout,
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

// newAgentProxyClient builds the per-request HTTP client used to reach an
// agent. It is constructed per request on purpose: the dial context embeds the
// destination allowlist and the insecure-HTTP switch, both of which are read
// live from the security config and must not be frozen into a long-lived
// client.
//
// longRunning selects the import/export/git budget; everything else gets the
// short one. See the timeout constants above for why the two differ.
func newAgentProxyClient(target *url.URL, allowlist string, allowInsecureHTTP, longRunning bool) *http.Client {
	if longRunning {
		return newAgentHTTPClient(target, allowlist, allowInsecureHTTP,
			AgentProxyLongTimeout, agentProxyLongHeaderTimeout)
	}
	return newAgentHTTPClient(target, allowlist, allowInsecureHTTP,
		agentProxyShortTimeout, agentProxyShortHeaderTimeout)
}

// agentProxyResponseHeaderTimeout exposes the transport-level header budget of
// a proxy client, which is where the long/short distinction actually bites.
func agentProxyResponseHeaderTimeout(client *http.Client) time.Duration {
	t, ok := client.Transport.(*http.Transport)
	if !ok || t == nil {
		return 0
	}
	return t.ResponseHeaderTimeout
}

func (h *AgentHandler) dialAgentWebSocket(r *http.Request, scrapeURL, targetPath string, query url.Values) (*websocket.Conn, *http.Response, error) {
	return h.dialAgentWebSocketCtx(r.Context(), scrapeURL, targetPath, query)
}

// dialAgentWebSocketCtx is dialAgentWebSocket for callers that outlive a
// request, such as the consolidated-log hubs. ctx bounds the dial only; the
// returned connection is closed by its owner.
func (h *AgentHandler) dialAgentWebSocketCtx(ctx context.Context, scrapeURL, targetPath string, query url.Values) (*websocket.Conn, *http.Response, error) {
	if h.wsDialOverride != nil {
		return h.wsDialOverride(ctx, scrapeURL, targetPath, query)
	}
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
	return dialer.DialContext(ctx, target.String(), headers)
}

func (h *AgentHandler) proxyRequestWithClient(w http.ResponseWriter, r *http.Request, method, targetPath string, client *http.Client, longRunning bool) {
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
		client = newAgentProxyClient(targetURL, allowlist, allowInsecureHTTP, longRunning)
	}
	if h.proxyClientProbe != nil {
		h.proxyClientProbe(client)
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
	h.proxyMutation(w, r, "POST", path)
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
	h.proxyMutation(w, r, "POST", path)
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
	h.proxyMutation(w, r, "POST", path)
}

// recordContainerAction writes the user-action audit row and the activity
// entry for a lifecycle action, the same pair the start/stop/restart handlers
// record.
func (h *AgentHandler) recordContainerAction(r *http.Request, agentID, containerID, verb, past, action string) {
	if h.Activity == nil {
		return
	}
	user := getUserEmail(r)
	h.Activity.RecordUserAction(user, agentID, containerID, "", action)
	go h.Activity.RecordActivity(agentID, "", "container", past, "info", containerID, "", "user:"+user, "user", fmt.Sprintf("User %s %s container", user, verb), "", "", nil, time.Now())
}

// ProxyKillContainer forwards a kill to the agent. The optional JSON body
// ({"signal": "..."}) is passed through unchanged; the agent validates it.
func (h *AgentHandler) ProxyKillContainer(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")
	h.recordContainerAction(r, agentID, containerID, "killed", "killed", "container.kill")
	path := fmt.Sprintf("/api/containers/kill?id=%s", url.QueryEscape(containerID))
	h.proxyMutation(w, r, "POST", path)
}

func (h *AgentHandler) ProxyPauseContainer(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")
	h.recordContainerAction(r, agentID, containerID, "paused", "paused", "container.pause")
	path := fmt.Sprintf("/api/containers/pause?id=%s", url.QueryEscape(containerID))
	h.proxyMutation(w, r, "POST", path)
}

func (h *AgentHandler) ProxyUnpauseContainer(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")
	h.recordContainerAction(r, agentID, containerID, "unpaused", "unpaused", "container.unpause")
	path := fmt.Sprintf("/api/containers/unpause?id=%s", url.QueryEscape(containerID))
	h.proxyMutation(w, r, "POST", path)
}

// ProxyCreateContainer forwards a container create. The request body (the
// create spec) is passed through unchanged.
func (h *AgentHandler) ProxyCreateContainer(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	h.recordContainerAction(r, agentID, "", "created", "created", "container.create")
	h.proxyMutation(w, r, "POST", "/api/containers/create")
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
	h.proxyMutation(w, r, "DELETE", path)
}

// -- Image Proxies --

func (h *AgentHandler) ProxyPullImage(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "image", "pulled", "info", "", "", "user:"+user, "user", fmt.Sprintf("User %s requested image pull", user), "", "", nil, time.Now())
	}
	// Body contains { image: "name" }
	h.proxyMutation(w, r, "POST", "/api/images/pull")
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

// imageInventoryRef translates an image reference that the Images list
// publishes but the agent cannot look up itself - the digest - back into a
// reference the agent can resolve, using the inventory the agent last pushed.
//
// containerd resolves images by name only (agent's findImage calls
// client.GetImage), yet the list publishes img.Target().Digest as the image id
// and the UI links detail pages with it, so a digest-keyed detail request can
// never be served as-is. ok is false when the reference is not a digest the
// inventory knows about, and the caller must then pass it through untouched so
// a genuinely absent image still reports as absent.
func (h *AgentHandler) imageInventoryRef(agentID, requested string) (string, bool) {
	if requested == "" {
		return "", false
	}
	// ReceiveReport replaces these slices wholesale under the write lock, so
	// the references read here stay immutable once the lock is released.
	h.mu.RLock()
	defer h.mu.RUnlock()
	agent, exists := h.agents[agentID]
	if !exists {
		return "", false
	}
	for _, img := range agent.Images {
		if img.ID != requested {
			continue
		}
		if len(img.RepoTags) > 0 && img.RepoTags[0] != "" {
			return img.RepoTags[0], true
		}
		if len(img.RepoDigests) > 0 && img.RepoDigests[0] != "" {
			return img.RepoDigests[0], true
		}
		return "", false
	}
	return "", false
}

func (h *AgentHandler) ProxyRemoveImage(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	imageID := cleanImageIDParam(r)
	user := getUserEmail(r)
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "image", "deleted", "warning", imageID, "", "user:"+user, "user", fmt.Sprintf("User %s removed image", user), "", "", nil, time.Now())
	}
	path := fmt.Sprintf("/api/images/remove?id=%s", url.QueryEscape(imageID))
	h.proxyMutation(w, r, "DELETE", path)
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
	h.proxyMutation(w, r, "POST", "/api/stacks")
}

func (h *AgentHandler) ProxyUpStack(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/up?name=%s", url.QueryEscape(stackName))
	h.proxyMutation(w, r, "POST", path)
}

func (h *AgentHandler) ProxyRestartStack(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/restart?name=%s", url.QueryEscape(stackName))
	h.proxyMutation(w, r, "POST", path)
}

func (h *AgentHandler) ProxyRemoveStack(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/remove?name=%s", url.QueryEscape(stackName))
	h.proxyMutation(w, r, "DELETE", path)
}

// ProxyScaleStack forwards a per-service replica change for a compose stack.
// The body ({"service": "...", "replicas": N}) is passed through unchanged and
// the agent's status and body are returned as-is: 400 for services the agent
// cannot scale (container_name or fixed host ports), 501 with a capability
// reason when the runtime lacks compose.scale.
func (h *AgentHandler) ProxyScaleStack(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	stackName := chi.URLParam(r, "stackName")
	user := getUserEmail(r)
	path := fmt.Sprintf("/api/stacks/scale?name=%s", url.QueryEscape(stackName))
	h.proxyMutation(w, r, "POST", path)

	if h.Activity != nil {
		h.Activity.RecordUserAction(user, agentID, "", stackName, "stack.scale")
		go h.Activity.RecordActivity(agentID, "", "stack", "scaled", "info", "", stackName, "user:"+user, "user", fmt.Sprintf("User %s scaled a service in stack %s", user, stackName), "", "", nil, time.Now())
	}
}

func (h *AgentHandler) ProxyGetStackConfig(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/config?name=%s", url.QueryEscape(stackName))
	h.proxyRequest(w, r, "GET", path)
}

// ProxyGetStackConfigFile reads one support file (nginx.conf, a cert, a SQL
// seed) out of a stack directory. The incoming ?path= is forwarded by
// proxyRequest's query pass-through; the agent re-validates that it stays inside
// the stack directory.
func (h *AgentHandler) ProxyGetStackConfigFile(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/config/file?name=%s", url.QueryEscape(stackName))
	h.proxyRequest(w, r, "GET", path)
}

func (h *AgentHandler) ProxyUpdateStackConfig(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)

	h.proxyMutation(w, r, "POST", "/api/stacks/config")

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
//
// Every handler here goes through proxyLongRequest, not proxyRequest: the agent
// clones, zips and pushes on the other end and budgets 120s for it, so these
// are the calls the 30s client used to kill mid-flight. The one exception is
// ProxyExportStackSummary, which is a plain read and keeps the short budget.
//
// Frontend note: only the git import/push calls raise the axios timeout to 180s
// (ImportStackModal.tsx / ExportStackModal.tsx). The archive upload, directory
// preview, commit and archive download still inherit the 30s axios default, so
// the browser aborts those first even though the control plane now allows more.

// ProxyImportStackArchive forwards a zip upload for preview.
func (h *AgentHandler) ProxyImportStackArchive(w http.ResponseWriter, r *http.Request) {
	h.proxyLongRequest(w, r, "POST", "/api/stacks/import/archive")
}

// ProxyImportStackDirectory forwards a local-directory preview request.
func (h *AgentHandler) ProxyImportStackDirectory(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "stack", "import-previewed", "info", "", "", "user:"+user, "user", fmt.Sprintf("User %s previewed a directory import", user), "", "", nil, time.Now())
	}
	h.proxyLongRequest(w, r, "POST", "/api/stacks/import/directory")
}

// ProxyImportStackGit forwards a git-clone preview request.
func (h *AgentHandler) ProxyImportStackGit(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "stack", "import-previewed", "info", "", "", "user:"+user, "user", fmt.Sprintf("User %s previewed a git import", user), "", "", nil, time.Now())
	}
	h.proxyLongRequest(w, r, "POST", "/api/stacks/import/git")
}

// ProxyCommitStackImport installs a previously previewed import.
func (h *AgentHandler) ProxyCommitStackImport(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)
	h.proxyLongMutation(w, r, "POST", "/api/stacks/import/commit")
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "stack", "imported", "info", "", "", "user:"+user, "user", fmt.Sprintf("User %s imported a stack", user), "", "", nil, time.Now())
	}
}

// ProxyExportStackArchive streams a stack back as a zip download.
func (h *AgentHandler) ProxyExportStackArchive(w http.ResponseWriter, r *http.Request) {
	stackName := chi.URLParam(r, "stackName")
	path := fmt.Sprintf("/api/stacks/export/archive?name=%s", url.QueryEscape(stackName))
	h.proxyLongRequest(w, r, "GET", path)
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
	h.proxyLongRequest(w, r, "POST", "/api/stacks/export/git")
	if h.Activity != nil {
		go h.Activity.RecordActivity(agentID, "", "stack", "exported", "info", "", "", "user:"+user, "user", fmt.Sprintf("User %s pushed a stack to a git remote", user), "", "", nil, time.Now())
	}
}

func (h *AgentHandler) ProxyAdoptContainerToStack(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")
	agentID := chi.URLParam(r, "id")
	user := getUserEmail(r)

	h.proxyMutation(w, r, "POST", "/api/containers/adopt-stack")

	if h.Activity != nil {
		h.Activity.RecordUserAction(user, agentID, containerID, "", "container.adopt_stack")
		go h.Activity.RecordActivity(agentID, "", "container", "adopted", "info", containerID, "", "user:"+user, "user", fmt.Sprintf("User %s adopted container %s into a declarative stack", user, containerID), "", "", nil, time.Now())
	}
}

func (h *AgentHandler) ProxyCreateVolume(w http.ResponseWriter, r *http.Request) {
	h.proxyMutation(w, r, "POST", "/api/volumes/create")
}

func (h *AgentHandler) ProxyRemoveVolume(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	path := fmt.Sprintf("/api/volumes/remove?name=%s", url.QueryEscape(name))
	h.proxyMutation(w, r, "DELETE", path)
}

func (h *AgentHandler) ProxyBrowseVolume(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	path := fmt.Sprintf("/api/volumes/browse?name=%s", url.QueryEscape(name))
	h.proxyRequest(w, r, "POST", path)
}

// -- Network Proxies --

func (h *AgentHandler) ProxyCreateNetwork(w http.ResponseWriter, r *http.Request) {
	h.proxyMutation(w, r, "POST", "/api/networks/create")
}

func (h *AgentHandler) ProxyRemoveNetwork(w http.ResponseWriter, r *http.Request) {
	networkID := chi.URLParam(r, "networkId")
	path := fmt.Sprintf("/api/networks/remove?id=%s", url.QueryEscape(networkID))
	h.proxyMutation(w, r, "DELETE", path)
}

func (h *AgentHandler) ProxyConnectNetwork(w http.ResponseWriter, r *http.Request) {
	networkID := chi.URLParam(r, "networkId")
	path := fmt.Sprintf("/api/networks/connect?id=%s", url.QueryEscape(networkID))
	h.proxyMutation(w, r, "POST", path)
}

func (h *AgentHandler) ProxyDuplicateNetwork(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "networkId")
	path := fmt.Sprintf("/api/networks/duplicate?id=%s", url.QueryEscape(id))
	h.proxyMutation(w, r, "POST", path)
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
	h.proxyMutation(w, r, "POST", path)
}

// -- Inspect Proxies (Moved from agents.go) --

func (h *AgentHandler) ProxyInspectContainer(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")
	path := fmt.Sprintf("/api/containers/inspect?id=%s", url.QueryEscape(containerID))
	h.proxyRequest(w, r, "GET", path)
}

// ProxyInspectImage proxies image detail to the agent.
//
// The Images list publishes each image's digest as its id and the UI links the
// detail page with it, but containerd resolves images by name only, so a
// digest-keyed lookup always misses. Translate the digest back to a name from
// the agent's own inventory first; anything the inventory does not know about
// is passed through untouched so a genuinely absent image still reports missing.
func (h *AgentHandler) ProxyInspectImage(w http.ResponseWriter, r *http.Request) {
	imageID := cleanImageIDParam(r)
	if ref, ok := h.imageInventoryRef(chi.URLParam(r, "id"), imageID); ok {
		imageID = ref
	}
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

// ProxySystemDF fans out to a full daemon disk-usage scan, which walks every
// volume's on-disk content (`du`) plus image/container metadata. On a host with
// many or large volumes that is minutes of work, not a fast read: on the short
// client the control plane killed healthy scans at 15s with a 502 and the UI
// could only show "N/A" for sizes. It is a paid, explicitly-requested page
// rather than a background poll, so a wedged agent is no more of a concern here
// than it is for a stack import.
func (h *AgentHandler) ProxySystemDF(w http.ResponseWriter, r *http.Request) {
	h.proxyLongRequest(w, r, "GET", "/api/system/df")
}

// Prune Proxies
func (h *AgentHandler) ProxyPruneContainers(w http.ResponseWriter, r *http.Request) {
	h.proxyMutation(w, r, "POST", "/api/containers/prune")
}

func (h *AgentHandler) ProxyPruneImages(w http.ResponseWriter, r *http.Request) {
	h.proxyMutation(w, r, "POST", "/api/images/prune")
}

func (h *AgentHandler) ProxyPruneVolumes(w http.ResponseWriter, r *http.Request) {
	h.proxyMutation(w, r, "POST", "/api/volumes/prune")
}

func (h *AgentHandler) ProxyPruneNetworks(w http.ResponseWriter, r *http.Request) {
	h.proxyMutation(w, r, "POST", "/api/networks/prune")
}

func (h *AgentHandler) ProxySystemPrune(w http.ResponseWriter, r *http.Request) {
	h.proxyMutation(w, r, "POST", "/api/system/prune")
}

// ProxyPruneBuildCache clears unused build cache on the agent. It refreshes the
// host afterwards because system df is what the dashboard shows the cache size
// from, so a stale snapshot would still report the reclaimed bytes as used.
func (h *AgentHandler) ProxyPruneBuildCache(w http.ResponseWriter, r *http.Request) {
	h.proxyMutation(w, r, "POST", "/api/system/build-cache/prune")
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
