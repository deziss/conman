package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/api"
	"conman-backend/internal/authz"
	"conman-backend/internal/events"
	"conman-backend/internal/middleware"
	"conman-backend/internal/models"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"

	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var scopesNow = time.Now().UTC().Truncate(time.Second)

func scopesFleet() workloads.Fleet {
	return workloads.Fleet{AsOf: scopesNow, Hosts: []workloads.Host{{
		ID: "h1", Name: "node-a", RuntimeType: "containerd", LastReport: scopesNow,
		HostInfo: &protocol.HostInfo{RuntimeType: "containerd", ClusterName: "prod"},
		Containers: []protocol.Container{{
			ID: "app1", Name: "app", State: "running", Image: "api:1", RestartCount: 2,
			Labels: map[string]string{"io.kubernetes.pod.namespace": "payments", "io.kubernetes.pod.uid": "u1", "io.kubernetes.pod.name": "api-7f9c6d8b5-x2k4q"},
		}},
		Pods: []protocol.Pod{{ID: "sb1", UID: "u1", State: "SANDBOX_READY", Labels: map[string]string{"pod-template-hash": "7f9c6d8b5"}}},
	}}}
}

// scopesRouter mounts the workloads routes on a fresh SQLite database seeded
// with one runtime event. The fleet is a fixture so the tests do not depend on
// agent state.
func scopesRouter(t *testing.T) (http.Handler, *gorm.DB, *events.Stream) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.RuntimeEvent{}, &models.Agent{}, &models.AgentSnapshot{}, &models.LicenseCache{}); err != nil {
		t.Fatal(err)
	}
	authz.InitCasbin(db)
	if err := db.Create(&models.RuntimeEvent{
		AgentID: "h1", HostName: "node-a", ContainerID: "app1", ContainerName: "app", ScopeKey: "k8s/prod/payments",
		Workload: "api", Pod: "api-7f9c6d8b5-x2k4q", Action: "die", Source: "runtime", TS: scopesNow.Add(-time.Minute),
		ExitCode: ptrInt(137), Reason: "oom",
	}).Error; err != nil {
		t.Fatal(err)
	}

	fleet := workloads.FuncFleet(func(context.Context) (workloads.Fleet, error) { return scopesFleet(), nil })
	model := workloads.NewReadModel(fleet, workloads.DBEvents{DB: db}, time.Nanosecond)
	stream := events.NewStream(db, "sqlite", "")
	h := api.NewScopesHandler(db, model, stream)

	mw := middleware.NewMiddleware(db)
	r := chi.NewRouter()
	h.RegisterRoutes(r, mw.RequirePermission, middleware.RequireFeature)
	return r, db, stream
}

func ptrInt(i int) *int { return &i }

func decodeObj(t *testing.T, body string) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("body is not a JSON object: %v: %s", err, body)
	}
	return m
}

func keysOf(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not an object: %s", raw)
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func assertKeys(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	set := map[string]bool{}
	for _, k := range got {
		set[k] = true
	}
	if len(got) != len(want) {
		t.Errorf("%s keys = %v, want exactly %v", what, got, want)
		return
	}
	for _, w := range want {
		if !set[w] {
			t.Errorf("%s missing key %q (have %v)", what, w, got)
		}
	}
}

func TestScopesListShapeMatchesContract(t *testing.T) {
	router, _, _ := scopesRouter(t)
	rec := stackRoutesRequest(router, "admin", models.DefaultFeatures(models.TierCommunity), http.MethodGet, "/scopes")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	top := decodeObj(t, rec.Body.String())
	assertKeys(t, "top level", keysOf(t, marshal(t, top)), "scopes")

	var scopes []map[string]json.RawMessage
	if err := json.Unmarshal(top["scopes"], &scopes); err != nil || len(scopes) != 1 {
		t.Fatalf("scopes = %s (err %v)", top["scopes"], err)
	}
	assertKeys(t, "scope", keysOfMap(scopes[0]),
		"key", "kind", "cluster", "name", "hosts", "containers", "pods", "workloads",
		"restarts_1h", "ooms_1h", "crashloop", "last_event_at", "fresh")
	assertKeys(t, "containers", keysOf(t, scopes[0]["containers"]), "running", "total")

	var s struct {
		Key, Kind, Cluster, Name string
		CrashLoop, Fresh         bool
		LastEventAt              *time.Time `json:"last_event_at"`
	}
	if err := json.Unmarshal(marshal(t, scopes[0]), &s); err != nil {
		t.Fatal(err)
	}
	if s.Key != "k8s/prod/payments" || s.Kind != "k8s" || s.Cluster != "prod" || s.Name != "payments" {
		t.Errorf("scope identity = %+v", s)
	}
	if s.LastEventAt == nil {
		t.Error("last_event_at should be set from the seeded event")
	}
}

func TestScopesFilterByKindAndHost(t *testing.T) {
	router, _, _ := scopesRouter(t)
	features := models.DefaultFeatures(models.TierCommunity)

	rec := stackRoutesRequest(router, "admin", features, http.MethodGet, "/scopes?kind=compose")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "k8s/prod/payments") {
		t.Errorf("kind filter leaked: %s", rec.Body.String())
	}
	rec = stackRoutesRequest(router, "admin", features, http.MethodGet, "/scopes?host=h1")
	if !strings.Contains(rec.Body.String(), "k8s/prod/payments") {
		t.Errorf("host filter dropped the scope: %s", rec.Body.String())
	}
	rec = stackRoutesRequest(router, "admin", features, http.MethodGet, "/scopes?host=nope")
	if !strings.Contains(rec.Body.String(), `"scopes":[]`) {
		t.Errorf("unknown host should give an empty array, got %s", rec.Body.String())
	}
}

func TestScopeDetailShapeAndNotFound(t *testing.T) {
	router, _, _ := scopesRouter(t)
	features := models.DefaultFeatures(models.TierCommunity)

	rec := stackRoutesRequest(router, "admin", features, http.MethodGet, "/scopes/detail?key=k8s%2Fprod%2Fpayments")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	top := decodeObj(t, rec.Body.String())
	assertKeys(t, "detail top", keysOfMap(top), "scope", "workloads")

	var wls []map[string]json.RawMessage
	if err := json.Unmarshal(top["workloads"], &wls); err != nil || len(wls) != 1 {
		t.Fatalf("workloads = %s", top["workloads"])
	}
	assertKeys(t, "workload", keysOfMap(wls[0]), "name", "kind", "inferred", "owner_kind", "desired", "running", "pods", "containers")
	var pods []map[string]json.RawMessage
	json.Unmarshal(wls[0]["pods"], &pods)
	if len(pods) != 1 {
		t.Fatalf("pods = %s", wls[0]["pods"])
	}
	assertKeys(t, "pod", keysOfMap(pods[0]), "name", "uid", "namespace", "host_id", "host_name", "state", "restarts", "labels", "containers")
	var cs []map[string]json.RawMessage
	json.Unmarshal(pods[0]["containers"], &cs)
	assertKeys(t, "container", keysOfMap(cs[0]), "id", "name", "host_id", "host_name", "state", "status", "image",
		"restart_count", "namespace", "ownership", "crashloop")
	assertKeys(t, "ownership", keysOf(t, cs[0]["ownership"]), "kind", "scope", "workload", "workload_kind", "inferred", "pod")

	rec = stackRoutesRequest(router, "admin", features, http.MethodGet, "/scopes/detail?key=k8s%2Fprod%2Fmissing")
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown key status = %d, want 404", rec.Code)
	}
	rec = stackRoutesRequest(router, "admin", features, http.MethodGet, "/scopes/detail")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("missing key status = %d, want 400", rec.Code)
	}
}

func TestScopeEventsShapeAndValidation(t *testing.T) {
	router, _, _ := scopesRouter(t)
	features := models.DefaultFeatures(models.TierCommunity)

	rec := stackRoutesRequest(router, "admin", features, http.MethodGet, "/scopes/events?key=k8s%2Fprod%2Fpayments&action=die&limit=10")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Events []map[string]json.RawMessage `json:"events"`
	}
	json.Unmarshal(rec.Body.Bytes(), &body)
	if len(body.Events) != 1 {
		t.Fatalf("events = %s", rec.Body.String())
	}
	assertKeys(t, "event", keysOfMap(body.Events[0]), "id", "ts", "host_id", "host_name", "scope_key", "workload", "pod",
		"container_id", "container_name", "runtime_ns", "action", "exit_code", "reason", "source")
	if string(body.Events[0]["exit_code"]) != "137" {
		t.Errorf("exit_code = %s, want 137", body.Events[0]["exit_code"])
	}

	bad := []string{
		"/scopes/events",
		"/scopes/events?key=k8s%2Fprod%2Fpayments&since=yesterday",
		"/scopes/events?key=k8s%2Fprod%2Fpayments&limit=0",
		"/scopes/events?key=k8s%2Fprod%2Fpayments&limit=1001",
		"/scopes/events?key=k8s%2Fprod%2Fpayments&limit=abc",
	}
	for _, p := range bad {
		if rec := stackRoutesRequest(router, "admin", features, http.MethodGet, p); rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", p, rec.Code)
		}
	}

	rec = stackRoutesRequest(router, "admin", features, http.MethodGet, "/agents/h1/containers/app1/runtime-events?limit=5")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"container_id":"app1"`) {
		t.Errorf("per-container history: %d %s", rec.Code, rec.Body.String())
	}
}

func TestKubectlHintsEndpoint(t *testing.T) {
	router, _, _ := scopesRouter(t)
	features := models.DefaultFeatures(models.TierCommunity)

	rec := stackRoutesRequest(router, "admin", features, http.MethodGet, "/scopes/kubectl-hints?key=k8s%2Fprod%2Fpayments&pod=api-7f9c6d8b5-x2k4q&workload=api")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "kubectl rollout restart deployment/api -n payments") {
		t.Errorf("workload kind should come from the view: %s", rec.Body.String())
	}

	rec = stackRoutesRequest(router, "admin", features, http.MethodGet, "/scopes/kubectl-hints?key=compose%2Fh1%2Fshop")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"hints":[]`) {
		t.Errorf("non-k8s scope should return an empty hints array: %s", rec.Body.String())
	}
}

func TestWorkloadsFeatureGate(t *testing.T) {
	router, _, _ := scopesRouter(t)
	rec := stackRoutesRequest(router, "admin", []string{"stacks"}, http.MethodGet, "/scopes")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"feature":"workloads"`) {
		t.Fatalf("status = %d, want 403 naming workloads: %s", rec.Code, rec.Body.String())
	}
	// Every tier, Community included, carries the feature.
	for _, tier := range []models.LicenseTier{models.TierCommunity, models.TierPro, models.TierEnterprise} {
		found := false
		for _, f := range models.DefaultFeatures(tier) {
			if f == "workloads" {
				found = true
			}
		}
		if !found {
			t.Errorf("DefaultFeatures(%s) lacks workloads", tier)
		}
	}
}

func TestWorkloadsRBACRolesAndDenial(t *testing.T) {
	router, _, _ := scopesRouter(t)
	// rbac is on, so Casbin decides: viewer and operator read, an unknown role does not.
	features := models.DefaultFeatures(models.TierEnterprise)
	for _, role := range []string{"viewer", "operator", "admin"} {
		if rec := stackRoutesRequest(router, role, features, http.MethodGet, "/scopes"); rec.Code != http.StatusOK {
			t.Errorf("role %s: status = %d, want 200", role, rec.Code)
		}
	}
	if rec := stackRoutesRequest(router, "anonymous", features, http.MethodGet, "/scopes"); rec.Code != http.StatusForbidden {
		t.Errorf("anonymous: status = %d, want 403", rec.Code)
	}
}

func TestWorkloadsStreamRequiresKeyAndDeliversMatchingEvents(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.RuntimeEvent{}); err != nil {
		t.Fatal(err)
	}
	stream := events.NewStream(db, "sqlite", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go stream.Run(ctx)
	store := events.NewStore(db, "sqlite", events.Options{FlushInterval: time.Hour, BatchSize: 1})
	store.SetNotifier(stream.Wake)
	go store.Run(ctx)

	h := api.NewScopesHandler(db, nil, stream)
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req)
		})
	})
	r.Get("/scopes/events/stream", h.StreamScopeEvents)
	srv := httptest.NewServer(r)
	defer srv.Close()
	base := "ws" + strings.TrimPrefix(srv.URL, "http")

	// Missing key: an error frame, then close.
	c, _, err := websocket.DefaultDialer.Dial(base+"/scopes/events/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	var frame map[string]string
	_, msg, _ := c.ReadMessage()
	json.Unmarshal(msg, &frame)
	if frame["type"] != "error" || !strings.Contains(frame["message"], "key") {
		t.Errorf("missing-key frame = %v", frame)
	}
	c.Close()

	// Valid key: only events for that scope arrive.
	c, _, err = websocket.DefaultDialer.Dial(base+"/scopes/events/stream?key=compose%2Fh1%2Fshop", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	time.Sleep(50 * time.Millisecond)

	store.Enqueue(models.RuntimeEvent{AgentID: "h1", ContainerID: "other", ScopeKey: "k8s/prod/x", Action: "die", Source: "runtime", TS: time.Now().UTC()})
	store.Enqueue(models.RuntimeEvent{AgentID: "h1", ContainerID: "web", ScopeKey: "compose/h1/shop", Action: "start", Source: "runtime", TS: time.Now().UTC()})

	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var got map[string]json.RawMessage
	_, msg, err = c.ReadMessage()
	if err != nil {
		t.Fatalf("no frame: %v", err)
	}
	json.Unmarshal(msg, &got)
	if string(got["type"]) != `"event"` {
		t.Fatalf("frame = %s", msg)
	}
	var ev struct {
		ContainerID string `json:"container_id"`
	}
	json.Unmarshal(got["event"], &ev)
	if ev.ContainerID != "web" {
		t.Errorf("first frame for scope = %s, want the compose/h1/shop event", msg)
	}
}

func keysOfMap(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func marshal(t *testing.T, v interface{}) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
