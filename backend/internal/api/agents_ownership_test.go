package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"conman-backend/pkg/protocol"

	"github.com/go-chi/chi/v5"
)

func TestGetAgentContainersReturnsOwnershipAndSandboxFacts(t *testing.T) {
	h := &AgentHandler{agents: map[string]*AgentState{
		"agent-1": {
			ID:   "agent-1",
			Name: "node",
			Containers: []protocol.Container{
				{
					ID: "c-app", Name: "api", Namespace: "k8s.io", RestartCount: 3,
					PodID: "sb-1", PodName: "api-7f9c6d8b5-x2k4q",
					Labels: map[string]string{
						"io.kubernetes.pod.uid":       "uid-1",
						"io.kubernetes.pod.namespace": "payments",
						"io.kubernetes.pod.name":      "api-7f9c6d8b5-x2k4q",
					},
				},
				{ID: "c-plain", Name: "plain", Labels: map[string]string{"owner": "me"}},
			},
			Pods: []protocol.Pod{{
				ID: "sb-1", UID: "uid-1", Name: "api-7f9c6d8b5-x2k4q", Namespace: "payments", Kind: "cri",
				Labels: map[string]string{"pod-template-hash": "7f9c6d8b5", "app": "api"},
			}},
		},
	}}

	r := chi.NewRouter()
	r.Get("/agents/{id}/containers", h.GetAgentContainers)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agents/agent-1/containers", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}

	var out []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 {
		t.Fatalf("containers = %d, want 2", len(out))
	}

	app := out[0]
	if app["namespace"] != "k8s.io" || app["pod_id"] != "sb-1" || app["pod_name"] != "api-7f9c6d8b5-x2k4q" {
		t.Errorf("namespace/pod fields missing: %v", app)
	}
	if app["restart_count"] != float64(3) {
		t.Errorf("restart_count = %v, want 3", app["restart_count"])
	}
	want := map[string]any{
		"kind": "kubelet", "scope": "payments", "workload": "api",
		"workload_kind": "Deployment", "inferred": true, "pod": "api-7f9c6d8b5-x2k4q",
	}
	got, _ := app["ownership"].(map[string]any)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("ownership.%s = %v, want %v (full: %v)", k, got[k], v, got)
		}
	}

	plain, _ := out[1]["ownership"].(map[string]any)
	if plain == nil || plain["kind"] != "none" {
		t.Errorf("standalone container ownership = %v, want kind none", out[1]["ownership"])
	}
}
