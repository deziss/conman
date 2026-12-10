package runtime

import (
	"strings"
	"time"

	"github.com/docker/docker/api/types"
)

// ContainerFacts are the runtime facts that a list call does not carry and an
// inspect call does. Zero values mean "unknown or not applicable".
type ContainerFacts struct {
	RestartCount int
	StartedAt    int64 // unix seconds; 0 when never started
	FinishedAt   int64 // unix seconds; 0 when never finished
	ExitCode     int
	OOMKilled    bool
	Health       string // healthy, unhealthy, starting, or "" without a healthcheck
	// GPURequested is true when the container asks for NVIDIA devices, either
	// through device requests (--gpus, compose deploy devices) or the nvidia runtime.
	GPURequested bool
}

// FactsFromInspect maps a Docker inspect document onto ContainerFacts.
func FactsFromInspect(c types.ContainerJSON) ContainerFacts {
	f := ContainerFacts{RestartCount: c.RestartCount}
	if c.State != nil {
		f.StartedAt = parseInspectTime(c.State.StartedAt)
		f.FinishedAt = parseInspectTime(c.State.FinishedAt)
		f.ExitCode = c.State.ExitCode
		f.OOMKilled = c.State.OOMKilled
		if c.State.Health != nil {
			f.Health = c.State.Health.Status
		}
	}
	f.GPURequested = requestsNVIDIA(c)
	return f
}

// parseInspectTime reads Docker's RFC3339 timestamps. Docker uses the zero time
// for "never happened", which maps to 0.
func parseInspectTime(s string) int64 {
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.Unix() <= 0 {
		return 0
	}
	return t.Unix()
}

// requestsNVIDIA reports whether the container was created with NVIDIA GPU access.
func requestsNVIDIA(c types.ContainerJSON) bool {
	if c.HostConfig == nil {
		return false
	}
	if c.HostConfig.Runtime == "nvidia" {
		return true
	}
	for _, req := range c.HostConfig.DeviceRequests {
		if strings.EqualFold(req.Driver, "nvidia") {
			return true
		}
		for _, set := range req.Capabilities {
			for _, capability := range set {
				if strings.EqualFold(capability, "gpu") {
					return true
				}
			}
		}
	}
	if c.Config != nil {
		for _, kv := range c.Config.Env {
			if v, ok := strings.CutPrefix(kv, "NVIDIA_VISIBLE_DEVICES="); ok {
				switch strings.ToLower(strings.TrimSpace(v)) {
				case "", "void", "none":
				default:
					return true
				}
			}
		}
	}
	return false
}
