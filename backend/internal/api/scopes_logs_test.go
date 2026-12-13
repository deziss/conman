package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"conman-backend/internal/api"
	"conman-backend/internal/authz"
	"conman-backend/internal/license"
	"conman-backend/internal/logfanout"
	"conman-backend/internal/middleware"
	"conman-backend/internal/models"
	"conman-backend/internal/workloads"

	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// logsFixture mounts the scopes routes with a consolidated-log manager whose
// agent is a fake /api/logs/multi server. The fleet is scopesFleet: one host
// "h1" with container "app1" in scope k8s/prod/payments.
type logsFixture struct {
	router  http.Handler
	server  *httptest.Server
	agent   *httptest.Server
	mu      sync.Mutex
	queries []url.Values
	mgr     *logfanout.Manager
}

func newLogsFixture(t *testing.T, mut func(*logfanout.Config)) *logsFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.RuntimeEvent{}, &models.Agent{}, &models.AgentSnapshot{}, &models.LicenseCache{}); err != nil {
		t.Fatal(err)
	}
	authz.InitCasbin(db)
	fx := &logsFixture{}
	fx.agent = httptest.NewServer(http.HandlerFunc(fx.fakeAgent))
	t.Cleanup(fx.agent.Close)

	fleet := workloads.FuncFleet(func(context.Context) (workloads.Fleet, error) { return scopesFleet(), nil })
	model := workloads.NewReadModel(fleet, workloads.DBEvents{DB: db}, time.Nanosecond)
	lookup := func(id string) (logfanout.AgentInfo, bool) {
		return logfanout.AgentInfo{ID: id, Name: id, ScrapeURL: fx.agent.URL}, true
	}
	cfg := logfanout.Config{
		Resolver:       api.NewLogResolver(model, lookup),
		Dial:           dialPlainWS,
		FlushEvery:     20 * time.Millisecond,
		RefreshEvery:   50 * time.Millisecond,
		IdleTTL:        time.Minute,
		BackfillWindow: time.Nanosecond,
		Logf:           func(string, ...any) {},
	}
	if mut != nil {
		mut(&cfg)
	}
	mgr, err := logfanout.NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Close)
	fx.mgr = mgr

	h := api.NewScopesHandler(db, model, nil)
	h.SetLogFanout(mgr)
	mw := middleware.NewMiddleware(db)
	r := chi.NewRouter()
	h.RegisterRoutes(r, mw.RequirePermission, middleware.RequireFeature)
	fx.router = r
	// The real server authenticates upstream; the test injects the same
	// context values the auth and license middleware would.
	fx.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ctx := context.WithValue(req.Context(), models.RoleContextKey, "admin")
		ctx = context.WithValue(ctx, models.LicenseContextKey, &license.LicenseState{
			Tier:     models.TierPro,
			Features: []string{"workloads", "log_aggregation"},
		})
		r.ServeHTTP(w, req.WithContext(ctx))
	}))
	t.Cleanup(fx.server.Close)
	return fx
}

func dialPlainWS(ctx context.Context, scrapeURL, path string, q url.Values) (*websocket.Conn, error) {
	u := "ws" + strings.TrimPrefix(scrapeURL, "http") + path + "?" + q.Encode()
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, u, nil)
	return conn, err
}

// fakeAgent speaks the agent contract: it records the query and, once the
// hub is connected, sends one line for every target it was asked to follow.
func (fx *logsFixture) fakeAgent(w http.ResponseWriter, r *http.Request) {
	fx.mu.Lock()
	fx.queries = append(fx.queries, r.URL.Query())
	fx.mu.Unlock()
	up := websocket.Upgrader{}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ids := strings.Split(r.URL.Query().Get("targets"), ",")
	for _, id := range ids {
		if id == "" {
			continue
		}
		ts := time.Now().UTC().Format(time.RFC3339Nano)
		frame, _ := json.Marshal(map[string]any{"type": "lines", "lines": []map[string]string{
			{"c": strings.Split(id, "@")[0], "t": ts, "s": "stdout", "m": "hello from " + id},
		}})
		_ = ws.WriteMessage(websocket.TextMessage, frame)
	}
	// Hold the connection until the hub closes it.
	for {
		if _, _, err := ws.ReadMessage(); err != nil {
			return
		}
	}
}

func (fx *logsFixture) wsURL(query string) string {
	return "ws" + strings.TrimPrefix(fx.server.URL, "http") + "/scopes/logs?" + query
}

func readUntil(t *testing.T, c *websocket.Conn, typ string) map[string]any {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		_, msg, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("read while waiting for %q: %v", typ, err)
		}
		var f map[string]any
		if json.Unmarshal(msg, &f) != nil {
			continue
		}
		if f["type"] == typ {
			return f
		}
	}
}

func TestScopeLogsGatedByLogAggregationFeature(t *testing.T) {
	fx := newLogsFixture(t, nil)
	perm := []string{"log_aggregation"}
	// Community (no log_aggregation) is refused with the feature named.
	rec := stackRoutesRequest(fx.router, "admin", []string{"workloads"}, http.MethodGet, "/scopes/logs?key=k8s/prod/payments")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"license_required":true`) || !strings.Contains(rec.Body.String(), `"feature":"log_aggregation"`) {
		t.Fatalf("community: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Pro-like entitlement passes the gate; the bare request then fails validation.
	if rec := stackRoutesRequest(fx.router, "admin", perm, http.MethodGet, "/scopes/logs"); rec.Code != http.StatusBadRequest {
		t.Errorf("entitled without key: status=%d, want 400", rec.Code)
	}
	// Gate in place, RBAC decides: an unknown role is refused by containers:read.
	if rec := stackRoutesRequest(fx.router, "anonymous", perm, http.MethodGet, "/scopes/logs?key=k8s/prod/payments"); rec.Code != http.StatusForbidden {
		t.Errorf("anonymous: status=%d, want 403", rec.Code)
	}
	// With rbac entitled, Casbin decides: the viewer role can read containers.
	rbac := []string{"log_aggregation", "rbac"}
	if rec := stackRoutesRequest(fx.router, "viewer", rbac, http.MethodGet, "/scopes/logs?key=k8s/prod/payments&grep=%5B"); rec.Code != http.StatusBadRequest {
		t.Errorf("viewer with bad grep: status=%d, want 400", rec.Code)
	}
}

func TestScopeLogsValidatesParametersBeforeUpgrade(t *testing.T) {
	fx := newLogsFixture(t, nil)
	cases := map[string]int{
		"":                                 http.StatusBadRequest,
		"key=k8s/prod/payments&grep=(":     http.StatusBadRequest,
		"key=k8s/prod/payments&tail=0":     http.StatusBadRequest,
		"key=k8s/prod/payments&tail=5001":  http.StatusBadRequest,
		"key=k8s/prod/payments&since=yest": http.StatusBadRequest,
		"key=k8s/prod/payments&streams=x":  http.StatusBadRequest,
		"key=nope":                         http.StatusNotFound,
	}
	for q, want := range cases {
		rec := stackRoutesRequest(fx.router, "admin", []string{"log_aggregation"}, http.MethodGet, "/scopes/logs?"+q)
		if rec.Code != want {
			t.Errorf("query %q: status=%d, want %d (%s)", q, rec.Code, want, rec.Body.String())
		}
	}
}

func TestScopeLogsEndToEndThroughFakeAgent(t *testing.T) {
	fx := newLogsFixture(t, nil)
	c, _, err := websocket.DefaultDialer.Dial(fx.wsURL("key=k8s/prod/payments&tail=20&streams=stdout&token="), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// The first sources frame can precede the first membership refresh, so
	// wait for the one that names the container.
	var raw []byte
	for {
		sources := readUntil(t, c, "sources")
		raw, _ = json.Marshal(sources)
		if strings.Contains(string(raw), `"id":"app1"`) {
			break
		}
	}
	if !strings.Contains(string(raw), `"color":0`) {
		t.Fatalf("sources = %s", raw)
	}
	lines := readUntil(t, c, "lines")
	raw, _ = json.Marshal(lines)
	if !strings.Contains(string(raw), "hello from app1") {
		t.Fatalf("lines = %s", raw)
	}

	// The agent was asked for the member with the requested stream filter.
	fx.mu.Lock()
	defer fx.mu.Unlock()
	if len(fx.queries) == 0 {
		t.Fatal("agent was never dialed")
	}
	q := fx.queries[0]
	// The fixture's container has no runtime namespace (Docker-style), so the
	// target is the bare id.
	if q.Get("targets") != "app1" || q.Get("streams") != "stdout" || q.Get("tail") != "20" || q.Get("follow") != "1" {
		t.Errorf("agent query = %v", q)
	}
}

func TestScopeLogsHubLimitSendsErrorFrame(t *testing.T) {
	fx := newLogsFixture(t, func(c *logfanout.Config) { c.MaxHubs = 1 })
	// Occupy the only hub with a different filter.
	first, _, err := websocket.DefaultDialer.Dial(fx.wsURL("key=k8s/prod/payments"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	readUntil(t, first, "sources")

	second, _, err := websocket.DefaultDialer.Dial(fx.wsURL("key=k8s/prod/payments&grep=app"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	f := readUntil(t, second, "error")
	if !strings.Contains(f["message"].(string), "too many") {
		t.Errorf("error frame = %v", f)
	}
}

func TestScopeLogsRoutePreservesExistingScopeRoutes(t *testing.T) {
	fx := newLogsFixture(t, nil)
	// The workloads list is still behind workloads:read and the workloads gate.
	rec := stackRoutesRequest(fx.router, "admin", []string{"workloads"}, http.MethodGet, "/scopes")
	if rec.Code != http.StatusOK {
		t.Fatalf("/scopes status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "log_aggregation") {
		t.Error("scope list leaked the log route feature")
	}
}
