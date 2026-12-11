package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"
)

type lifecycleTestRuntime struct {
	conmanruntime.ContainerRuntime
	inspect       *protocol.Container
	inspectErr    error
	startErr      error
	stopErr       error
	restartErr    error
	removeErr     error
	startCalled   bool
	stopCalled    bool
	restartCalled bool
	removeCalled  bool
}

// Capabilities reports nothing: the 501 path asks the runtime why an operation
// is unsupported, and the embedded interface is nil.
func (r *lifecycleTestRuntime) Capabilities(context.Context) map[string]protocol.Capability {
	return map[string]protocol.Capability{}
}

func (r *lifecycleTestRuntime) InspectContainer(context.Context, string) (*protocol.Container, error) {
	return r.inspect, r.inspectErr
}

func (r *lifecycleTestRuntime) ContainerStart(context.Context, string) error {
	r.startCalled = true
	return r.startErr
}

func (r *lifecycleTestRuntime) ContainerStop(context.Context, string, *int) error {
	r.stopCalled = true
	return r.stopErr
}

func (r *lifecycleTestRuntime) ContainerRestart(context.Context, string, *int) error {
	r.restartCalled = true
	return r.restartErr
}

func (r *lifecycleTestRuntime) RemoveContainer(context.Context, string, bool) error {
	r.removeCalled = true
	return r.removeErr
}

func TestContainerLifecycleSupportedThroughRuntimeInterface(t *testing.T) {
	runtime := &lifecycleTestRuntime{
		inspect: &protocol.Container{Name: "test-container", Image: "alpine"},
	}
	a := &Agent{runtime: runtime}

	tests := []struct {
		name    string
		handler http.HandlerFunc
		called  *bool
	}{
		{name: "start", handler: a.handleStartContainer, called: &runtime.startCalled},
		{name: "stop", handler: a.handleStopContainer, called: &runtime.stopCalled},
		{name: "restart", handler: a.handleRestartContainer, called: &runtime.restartCalled},
		{name: "remove", handler: a.handleRemoveContainer, called: &runtime.removeCalled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/containers?id=test-container", nil)
			rec := httptest.NewRecorder()
			tt.handler(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%q", rec.Code, rec.Body.String())
			}
			if !*tt.called {
				t.Fatalf("%s lifecycle operation was not routed through runtime", tt.name)
			}
		})
	}
}

func TestContainerLifecycleContainerdUnsupportedReturnsSafeError(t *testing.T) {
	runtime := &lifecycleTestRuntime{
		startErr:   conmanruntime.ErrNotSupported,
		stopErr:    conmanruntime.ErrNotSupported,
		restartErr: conmanruntime.ErrNotSupported,
		removeErr:  conmanruntime.ErrNotSupported,
		inspect:    &protocol.Container{Name: "test-container", Image: "alpine"},
	}
	a := &Agent{runtime: runtime}

	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{name: "start", handler: a.handleStartContainer},
		{name: "stop", handler: a.handleStopContainer},
		{name: "restart", handler: a.handleRestartContainer},
		{name: "remove", handler: a.handleRemoveContainer},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/containers?id=test-container", nil)
			rec := httptest.NewRecorder()
			tt.handler(rec, req)
			if rec.Code != http.StatusNotImplemented {
				t.Fatalf("status = %d, want 501; body=%q", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), conmanruntime.ErrNotSupported.Error()) {
				t.Fatalf("unexpected unsupported response: %q", rec.Body.String())
			}
		})
	}
}

func TestContainerLifecycleNilRuntimeDoesNotPanic(t *testing.T) {
	a := &Agent{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/containers?id=test-container", nil)
	rec := httptest.NewRecorder()

	a.handleStartContainer(rec, req)

	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501; body=%q", rec.Code, rec.Body.String())
	}
}
