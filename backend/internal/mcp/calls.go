package mcp

import (
	"context"
	"fmt"
	"net/http"
)

// Each method below calls one REST route through the router. The route's own
// middleware decides whether the key may read or change anything.

func (c *caller) listHosts(ctx context.Context, limit int) (map[string]any, error) {
	n, err := checkLimit(limit, defaultLimit, maxLimit)
	if err != nil {
		return nil, err
	}
	var items []any
	if err := c.h.calls.do(ctx, http.MethodGet, "/api/v1/hosts", c.key, &items); err != nil {
		return nil, err
	}
	return maskSecrets(listOut(items, n)).(map[string]any), nil
}

func (c *caller) getHost(ctx context.Context, hostID string) (map[string]any, error) {
	if err := checkID("host_id", hostID); err != nil {
		return nil, err
	}
	var v any
	if err := c.h.calls.do(ctx, http.MethodGet, "/api/v1/agents/"+escape(hostID), c.key, &v); err != nil {
		return nil, err
	}
	return map[string]any{"host": maskSecrets(v)}, nil
}

func (c *caller) listContainers(ctx context.Context, in limitIn) (map[string]any, error) {
	if err := checkID("host_id", in.HostID); err != nil {
		return nil, err
	}
	n, err := checkLimit(in.Limit, defaultLimit, maxLimit)
	if err != nil {
		return nil, err
	}
	var items []any
	if err := c.h.calls.do(ctx, http.MethodGet, "/api/v1/agents/"+escape(in.HostID)+"/containers", c.key, &items); err != nil {
		return nil, err
	}
	return maskSecrets(listOut(items, n)).(map[string]any), nil
}

func (c *caller) inspectContainer(ctx context.Context, in containerIn) (map[string]any, error) {
	if err := checkIDs(in.HostID, in.ContainerID); err != nil {
		return nil, err
	}
	var v any
	path := "/api/v1/agents/" + escape(in.HostID) + "/containers/" + escape(in.ContainerID)
	if err := c.h.calls.do(ctx, http.MethodGet, path, c.key, &v); err != nil {
		return nil, err
	}
	return map[string]any{"container": maskSecrets(v)}, nil
}

func (c *caller) listImages(ctx context.Context, in limitIn) (map[string]any, error) {
	if err := checkID("host_id", in.HostID); err != nil {
		return nil, err
	}
	n, err := checkLimit(in.Limit, defaultLimit, maxLimit)
	if err != nil {
		return nil, err
	}
	var items []any
	if err := c.h.calls.do(ctx, http.MethodGet, "/api/v1/agents/"+escape(in.HostID)+"/images", c.key, &items); err != nil {
		return nil, err
	}
	return maskSecrets(listOut(items, n)).(map[string]any), nil
}

func (c *caller) listStacks(ctx context.Context, hostID string) (map[string]any, error) {
	if err := checkID("host_id", hostID); err != nil {
		return nil, err
	}
	var items []any
	if err := c.h.calls.do(ctx, http.MethodGet, "/api/v1/agents/"+escape(hostID)+"/stacks", c.key, &items); err != nil {
		return nil, err
	}
	return maskSecrets(listOut(items, maxLimit)).(map[string]any), nil
}

func (c *caller) listAlerts(ctx context.Context, in alertsIn) (map[string]any, error) {
	n, err := checkLimit(in.Limit, defaultLimit, maxLimit)
	if err != nil {
		return nil, err
	}
	path := "/api/v1/alerts/events"
	sep := "?"
	if in.HostID != "" {
		if err := checkID("host_id", in.HostID); err != nil {
			return nil, err
		}
		path += sep + "agent_id=" + escape(in.HostID)
		sep = "&"
	}
	if in.OpenOnly {
		path += sep + "resolved=false"
	}
	var items []any
	if err := c.h.calls.do(ctx, http.MethodGet, path, c.key, &items); err != nil {
		return nil, err
	}
	return maskSecrets(listOut(items, n)).(map[string]any), nil
}

// action runs start, stop or restart on a container. It is only registered when writes are on.
func (c *caller) action(ctx context.Context, in containerIn, verb string) (map[string]any, error) {
	if err := checkIDs(in.HostID, in.ContainerID); err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/v1/agents/%s/containers/%s/%s", escape(in.HostID), escape(in.ContainerID), verb)
	if err := c.h.calls.do(ctx, http.MethodPost, path, c.key, nil); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "action": verb, "container_id": in.ContainerID, "host_id": in.HostID}, nil
}

func checkIDs(hostID, containerID string) error {
	if err := checkID("host_id", hostID); err != nil {
		return err
	}
	return checkID("container_id", containerID)
}
