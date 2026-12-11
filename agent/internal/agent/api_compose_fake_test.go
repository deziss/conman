package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	conmanruntime "conman-agent/internal/runtime"
)

// recordingCompose records the project each call receives and returns canned output.
type recordingCompose struct {
	unsupportedCompose
	upCalls []conmanruntime.ComposeProject
}

func (r *recordingCompose) Up(_ context.Context, p conmanruntime.ComposeProject, _ conmanruntime.ComposeUpOptions) ([]byte, error) {
	r.upCalls = append(r.upCalls, p)
	return []byte("fake up"), nil
}

// TestUpStackUsesComposeRunner checks the up handler hands the stack directory
// and project name to the injected runner instead of shelling out to docker.
func TestUpStackUsesComposeRunner(t *testing.T) {
	a := newRouteTestAgent(t)
	fake := &recordingCompose{}
	a.compose = fake

	rec := httptest.NewRecorder()
	a.handleUpStack(rec, httptest.NewRequest(http.MethodPost, "/api/stacks/up?name=demo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%q", rec.Code, rec.Body.String())
	}
	if len(fake.upCalls) != 1 {
		t.Fatalf("Up calls = %d, want 1", len(fake.upCalls))
	}
	if got := fake.upCalls[0].Dir; got == "" {
		t.Fatal("Up got an empty project dir")
	}
}
