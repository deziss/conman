package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"

	"conman-agent/internal/stack"
	"conman-agent/pkg/protocol"

	conmanruntime "conman-agent/internal/runtime"
)

// cacheRuntime reports a chosen build cache prune outcome. Embedding the
// unsupported double keeps the rest of the interface satisfied without
// restating dozens of stubs.
type cacheRuntime struct {
	unsupportedRuntime
	report types.BuildCachePruneReport
}

func (c cacheRuntime) PruneBuildCache(context.Context) (types.BuildCachePruneReport, error) {
	return c.report, nil
}

func newCachePruneAgent(t *testing.T, rt conmanruntime.ContainerRuntime) *Agent {
	t.Helper()
	return &Agent{
		cfg:        &Config{ServerToken: testServerToken, TrustedOrigins: nil},
		runtime:    rt,
		compose:    unsupportedCompose{},
		stackStore: stack.NewStorage(t.TempDir()),
		events:     newEventRing(eventRingCapacity),
		pushQueue:  make(chan protocol.ContainerEvent, eventQueueCapacity),
		stopCh:     make(chan struct{}),
		buffer:     NewReportBuffer(),
	}
}

func postBuildCache(t *testing.T, a *Agent) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/system/build-cache/prune", nil)
	req.Header.Set("X-Agent-Token", testServerToken)
	rec := httptest.NewRecorder()
	a.scrapeHandler().ServeHTTP(rec, req)
	return rec
}

func TestBuildCachePruneReportsReclaimedBytes(t *testing.T) {
	a := newCachePruneAgent(t, cacheRuntime{report: types.BuildCachePruneReport{
		CachesDeleted:  []string{"aaa", "bbb"},
		SpaceReclaimed: 4096,
	}})

	rec := postBuildCache(t, a)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var body struct {
		CachesDeleted  []string `json:"caches_deleted"`
		SpaceReclaimed uint64   `json:"space_reclaimed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v (%s)", err, rec.Body.String())
	}
	if len(body.CachesDeleted) != 2 {
		t.Errorf("caches_deleted = %v, want two entries", body.CachesDeleted)
	}
	if body.SpaceReclaimed != 4096 {
		t.Errorf("space_reclaimed = %d, want 4096", body.SpaceReclaimed)
	}
}

// A runtime without a cache store (plain containerd) must answer the uniform
// 501-with-capability body rather than a bare 500, so the UI can hide the
// action instead of showing a failure.
func TestBuildCachePruneUnsupportedIs501WithCapability(t *testing.T) {
	a := newCachePruneAgent(t, unsupportedRuntime{})

	rec := postBuildCache(t, a)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501 (body %s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"capability":"`+protocol.CapBuildCachePrune+`"`) {
		t.Fatalf("501 body lacks the buildcache capability: %s", rec.Body.String())
	}
}
