package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"conman-backend/internal/config"
	"conman-backend/internal/replicas"
)

// Agent calls made on behalf of the replica controller and the group delete
// path. They go through the same SSRF-checked URL builder and client as the
// browser proxy (buildAgentTargetURL, newAgentProxyClient), so the controller
// cannot reach anything the proxy could not.

var (
	errReplicaAgentUnknown = errors.New("agent is not registered")
	errReplicaNoScrapeURL  = errors.New("agent has no scrape URL")
	errReplicaNoToken      = errors.New("agent authentication is not configured")
)

// replicaAgentClient implements replicas.AgentClient over the agent registry.
type replicaAgentClient struct {
	h *AgentHandler
}

// NewReplicaAgentClient returns the AgentClient the replica controller uses.
func NewReplicaAgentClient(h *AgentHandler) replicas.AgentClient {
	return replicaAgentClient{h: h}
}

// CreateContainer posts a Docker-shaped spec and returns the new container id.
// The agent answers 201 with {"Id": ...}.
func (c replicaAgentClient) CreateContainer(ctx context.Context, agentID string, spec replicas.ContainerSpec) (string, error) {
	body, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	status, data, err := c.h.agentCall(ctx, agentID, http.MethodPost, "/api/containers/create", body)
	if err != nil {
		return "", err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return "", agentStatusError(status, data)
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.ID == "" {
		return "", fmt.Errorf("agent create reply had no container id")
	}
	return out.ID, nil
}

// StartContainer starts an existing container.
func (c replicaAgentClient) StartContainer(ctx context.Context, agentID, containerID string) error {
	status, data, err := c.h.agentCall(ctx, agentID, http.MethodPost, "/api/containers/start?id="+url.QueryEscape(containerID), nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return agentStatusError(status, data)
	}
	return nil
}

// RemoveContainer force-removes a container. The agent always forces.
func (c replicaAgentClient) RemoveContainer(ctx context.Context, agentID, containerID string) error {
	status, data, err := c.h.agentCall(ctx, agentID, http.MethodDelete, "/api/containers/remove?id="+url.QueryEscape(containerID), nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return agentStatusError(status, data)
	}
	return nil
}

// HasImage reports whether the host has the image, by asking the agent to
// inspect it. That is a local lookup: no registry is contacted. A 404 is a
// definite "no"; anything else is an error, and the controller then pulls.
func (c replicaAgentClient) HasImage(ctx context.Context, agentID, image string) (bool, error) {
	status, data, err := c.h.agentCall(ctx, agentID, http.MethodGet, "/api/images/inspect?id="+url.QueryEscape(image), nil)
	if err != nil {
		return false, err
	}
	switch status {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	}
	return false, agentStatusError(status, data)
}

// pullStreamLimit bounds the progress stream read from a pull. Progress is a
// line of JSON per layer update, so this is generous; it only stops a runaway.
const pullStreamLimit = 64 << 20

// Pull pulls exactly image on the host and returns when the pull has finished.
// The agent streams the runtime's progress as JSON objects, and a pull that
// fails after it started is reported inside that stream with a 200 status, so
// the stream is read to its end and an error object in it is the failure.
// Containerd answers once, when the pull is done.
//
// It goes through the same SSRF-checked URL builder as every other agent call,
// with a client whose budget is replicas.PullTimeout rather than the 30s every
// other call gets.
func (c replicaAgentClient) Pull(ctx context.Context, agentID, image string) error {
	body, err := json.Marshal(map[string]string{"image": image})
	if err != nil {
		return err
	}
	req, client, err := c.h.agentRequest(ctx, agentID, http.MethodPost, "/api/images/pull", body, replicas.PullTimeout)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, agentReplyLimit))
		return agentStatusError(resp.StatusCode, data)
	}
	return readPullStream(io.LimitReader(resp.Body, pullStreamLimit))
}

// readPullStream consumes a pull progress stream and returns the first error
// message the runtime reported in it, or an error if the stream ended badly.
func readPullStream(r io.Reader) error {
	dec := json.NewDecoder(r)
	for {
		var msg struct {
			Error       string `json:"error"`
			ErrorDetail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&msg); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("pull stream ended early: %w", err)
		}
		if m := firstNonEmpty(msg.ErrorDetail.Message, msg.Error); m != "" {
			if len(m) > 300 {
				m = m[:300]
			}
			return errors.New(m)
		}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Refresh asks the agent for a fresh report and applies it to the backend's
// state, exactly as the proxied mutations do. It runs under RefreshTimeout.
func (c replicaAgentClient) Refresh(ctx context.Context, agentID string) error {
	return c.h.refreshAgent(ctx, agentID)
}

func agentStatusError(status int, data []byte) error {
	msg := strings.TrimSpace(string(data))
	if len(msg) > 300 {
		msg = msg[:300]
	}
	if msg == "" {
		return fmt.Errorf("agent returned %d", status)
	}
	return fmt.Errorf("agent returned %d: %s", status, msg)
}

// agentReplyLimit bounds a buffered agent reply on this path. Create and start
// replies are tiny; anything larger is a fault.
const agentReplyLimit = 64 << 10

// agentCall sends one request to a registered agent with the agent token and
// returns its status and (bounded) body. A transport failure is an error; an
// agent's own non-2xx reply is returned to the caller as a status.
func (h *AgentHandler) agentCall(ctx context.Context, agentID, method, targetPath string, body []byte) (int, []byte, error) {
	req, client, err := h.agentRequest(ctx, agentID, method, targetPath, body, 0)
	if err != nil {
		return 0, nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, agentReplyLimit))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, data, nil
}

// agentRequest builds an authenticated request to a registered agent and the
// client to send it with. timeout 0 is the short budget every ordinary call
// gets; a positive value is a long-running call's whole budget, response
// headers included, because a containerd pull sends none until it is done.
func (h *AgentHandler) agentRequest(ctx context.Context, agentID, method, targetPath string, body []byte, timeout time.Duration) (*http.Request, *http.Client, error) {
	h.mu.RLock()
	a, ok := h.agents[agentID]
	scrape := ""
	if ok {
		scrape = a.ScrapeURL
	}
	h.mu.RUnlock()
	if !ok {
		return nil, nil, errReplicaAgentUnknown
	}
	if scrape == "" {
		return nil, nil, errReplicaNoScrapeURL
	}
	token, allowlist, allowInsecureHTTP := currentAgentSecurityConfig()
	if !config.IsStrongAgentToken(token) {
		return nil, nil, errReplicaNoToken
	}
	target, err := buildAgentTargetURL(scrape, targetPath, nil, allowlist, allowInsecureHTTP)
	if err != nil {
		return nil, nil, err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), reader)
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Agent-Token", token)
	client := h.proxyHTTPClient
	if client == nil {
		if timeout > 0 {
			client = newAgentHTTPClient(target, allowlist, allowInsecureHTTP, timeout, timeout)
		} else {
			client = newAgentProxyClient(target, allowlist, allowInsecureHTTP, false)
		}
	}
	return req, client, nil
}
