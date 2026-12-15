package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
)

type stubDockerClient struct {
	calls int
	err   error
}

func (s *stubDockerClient) ContainerList(context.Context, container.ListOptions) ([]types.Container, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return []types.Container{}, nil
}

func (s *stubDockerClient) ContainerStats(context.Context, string, bool) (types.ContainerStats, error) {
	return types.ContainerStats{}, nil
}

// A host with no local Docker daemon is a supported install, so a failing
// ContainerList must not be retried at full tick rate. Each attempt is a dial
// with a 5 s timeout, and the tick is 3 s.
func TestCollectBacksOffAfterDockerFailure(t *testing.T) {
	client := &stubDockerClient{err: errors.New("Cannot connect to the Docker daemon")}
	sc := &StatsCollector{
		stats:        map[string]*ContainerStats{},
		prevRawStats: map[string]*types.StatsJSON{},
		client:       client,
	}

	sc.collect()
	if client.calls != 1 {
		t.Fatalf("calls after first failure = %d, want 1", client.calls)
	}

	// Still inside dockerRetryAfter: nothing new is attempted.
	sc.collect()
	sc.collect()
	if client.calls != 1 {
		t.Fatalf("calls while backing off = %d, want 1", client.calls)
	}

	// Once the backoff has aged out, the daemon is probed again so a Docker
	// install that appears later is picked up without restarting conman.
	sc.lastProbe = time.Now().Add(-dockerRetryAfter - time.Second)
	sc.collect()
	if client.calls != 2 {
		t.Fatalf("calls after backoff expiry = %d, want 2", client.calls)
	}
}

// The state machine has to recover: a daemon that answers again flips the state
// and resumes normal collection instead of staying latched "down".
func TestCollectResumesWhenDockerReturns(t *testing.T) {
	client := &stubDockerClient{err: errors.New("connection refused")}
	sc := &StatsCollector{
		stats:        map[string]*ContainerStats{},
		prevRawStats: map[string]*types.StatsJSON{},
		client:       client,
	}

	sc.collect()
	if sc.dockerState != "down" {
		t.Fatalf("dockerState = %q, want down", sc.dockerState)
	}

	client.err = nil
	sc.lastProbe = time.Now().Add(-dockerRetryAfter - time.Second)
	sc.collect()
	if sc.dockerState != "up" {
		t.Fatalf("dockerState = %q after daemon returned, want up", sc.dockerState)
	}

	// Up state must poll every tick, not keep backing off.
	sc.collect()
	if client.calls != 3 {
		t.Fatalf("calls while up = %d, want 3", client.calls)
	}
}
