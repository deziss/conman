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
	h.mu.RLock()
	a, ok := h.agents[agentID]
	scrape := ""
	if ok {
		scrape = a.ScrapeURL
	}
	h.mu.RUnlock()
	if !ok {
		return 0, nil, errReplicaAgentUnknown
	}
	if scrape == "" {
		return 0, nil, errReplicaNoScrapeURL
	}
	token, allowlist, allowInsecureHTTP := currentAgentSecurityConfig()
	if !config.IsStrongAgentToken(token) {
		return 0, nil, errReplicaNoToken
	}
	target, err := buildAgentTargetURL(scrape, targetPath, nil, allowlist, allowInsecureHTTP)
	if err != nil {
		return 0, nil, err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), reader)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Agent-Token", token)
	client := h.proxyHTTPClient
	if client == nil {
		client = newAgentProxyClient(target, allowlist, allowInsecureHTTP, false)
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
