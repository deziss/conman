package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"conman-backend/internal/api"
	"conman-backend/internal/authz"
	"conman-backend/internal/config"
	"conman-backend/internal/license"
	"conman-backend/internal/middleware"
	"conman-backend/internal/models"
	"conman-backend/internal/replicas"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"

	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// replicaEnv is a router over a fresh database with an empty fleet, plus a
// fake agent client that records removals.
type replicaEnv struct {
	router  http.Handler
	db      *gorm.DB
	removed []string
	mu      sync.Mutex
}

func (e *replicaEnv) RemoveContainer(_ context.Context, agentID, containerID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.removed = append(e.removed, agentID+"/"+containerID)
	return nil
}

func (e *replicaEnv) CreateContainer(context.Context, string, replicas.ContainerSpec) (string, error) {
	return "", nil
}
func (e *replicaEnv) StartContainer(context.Context, string, string) error { return nil }
func (e *replicaEnv) HasImage(context.Context, string, string) (bool, error) {
	return true, nil
}
func (e *replicaEnv) Pull(context.Context, string, string) error { return nil }
func (e *replicaEnv) Refresh(context.Context, string) error      { return nil }

func newReplicaEnv(t *testing.T, fleet workloads.FleetSource) *replicaEnv {
	t.Helper()
	old := config.AppConfig
	config.AppConfig = &config.Config{AgentToken: "strong-agent-psk-0123456789abcdef"}
	t.Cleanup(func() { config.AppConfig = old })

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.Agent{}, &models.AgentSnapshot{}, &models.LicenseCache{}, &models.ReplicaGroup{}, &models.ControllerLease{}); err != nil {
		t.Fatal(err)
	}
	authz.InitCasbin(db)
	mw := middleware.NewMiddleware(db)
	agents := api.NewAgentHandler(db, nil, nil, nil)
	t.Cleanup(func() { _ = agents.Close(context.Background()) })
	if fleet == nil {
		fleet = workloads.FuncFleet(func(context.Context) (workloads.Fleet, error) { return workloads.Fleet{}, nil })
	}
	env := &replicaEnv{db: db}
	h := api.NewReplicaGroupHandler(db, agents, fleet, nil)
	h.Client = env
	router := chi.NewRouter()
	h.RegisterRoutes(router, mw.RequirePermission, middleware.RequireFeature)
	env.router = router
	return env
}

func (e *replicaEnv) do(role string, features []string, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	ctx := context.WithValue(req.Context(), models.RoleContextKey, role)
	ctx = context.WithValue(ctx, models.LicenseContextKey, &license.LicenseState{Tier: models.TierEnterprise, Features: features})
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req.WithContext(ctx))
	return rec
}

const goodGroup = `{"name":"web","namespace":"shop","template":{"image":"nginx:1.27","ports":[{"container_port":80}]},` +
	`"placement":{"host_ids":["h1","h2"],"strategy":"spread"},"desired":2,"update":{"max_unavailable":1}}`

// The fleet used by the handler tests: two reachable hosts, all capable.
func testFleet(containers ...protocol.Container) workloads.FleetSource {
	return workloads.FuncFleet(func(context.Context) (workloads.Fleet, error) {
		f := workloads.Fleet{}
		for _, id := range []string{"h1", "h2"} {
			h := workloads.Host{ID: id, Name: id, RuntimeType: "docker", LastReport: replicaNow(),
				HostInfo: &protocol.HostInfo{Capabilities: map[string]protocol.Capability{protocol.CapContainerCreate: {Supported: true, Via: "native"}}}}
			f.Hosts = append(f.Hosts, h)
		}
		if len(containers) > 0 {
			f.Hosts[0].Containers = containers
		}
		return f, nil
	})
}

func TestReplicaGroupRoutesGatedByFeatureAndRBAC(t *testing.T) {
	env := newReplicaEnv(t, testFleet())
	pro := models.DefaultFeatures(models.TierEnterprise)
	community := models.DefaultFeatures(models.TierCommunity)

	rec := env.do("admin", community, http.MethodGet, "/replica-groups", "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "replica_groups") {
		t.Fatalf("community: status = %d body = %s, want 403 naming replica_groups", rec.Code, rec.Body.String())
	}
	if rec := env.do("viewer", pro, http.MethodGet, "/replica-groups", ""); rec.Code != http.StatusOK {
		t.Fatalf("viewer read: status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := env.do("viewer", pro, http.MethodPost, "/replica-groups", goodGroup); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer write: status = %d, want 403", rec.Code)
	}
	if rec := env.do("operator", pro, http.MethodPost, "/replica-groups", goodGroup); rec.Code != http.StatusCreated {
		t.Fatalf("operator create: status = %d body = %s, want 201", rec.Code, rec.Body.String())
	}
}

func TestReplicaGroupFeatureCodes(t *testing.T) {
	has := func(list []string) bool {
		for _, c := range list {
			if c == "replica_groups" {
				return true
			}
		}
		return false
	}
	if !has(models.AllFeatureCodes) {
		t.Fatal("replica_groups missing from AllFeatureCodes")
	}
	if has(models.DefaultFeatures(models.TierCommunity)) {
		t.Fatal("replica_groups must not be in the community defaults")
	}
	for _, tier := range []models.LicenseTier{models.TierPro, models.TierEnterprise} {
		if !has(models.DefaultFeatures(tier)) {
			t.Fatalf("replica_groups missing from %s defaults", tier)
		}
	}
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, rec.Body.String())
	}
	return m
}

func TestReplicaGroupCRUDAndErrors(t *testing.T) {
	env := newReplicaEnv(t, testFleet())
	pro := models.DefaultFeatures(models.TierEnterprise)

	// Create: 201 and the GroupView shape.
	rec := env.do("operator", pro, http.MethodPost, "/replica-groups", goodGroup)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	g := decode(t, rec)
	for _, k := range []string{"id", "name", "namespace", "template", "placement", "desired", "update", "paused", "generation", "created_by", "created_at", "updated_at", "status"} {
		if _, ok := g[k]; !ok {
			t.Fatalf("GroupView missing %q: %s", k, rec.Body.String())
		}
	}
	if g["generation"].(float64) != 1 {
		t.Fatalf("generation = %v, want 1", g["generation"])
	}
	st := g["status"].(map[string]any)
	for _, k := range []string{"running", "ready", "updated", "replicas", "scope_key", "controller"} {
		if _, ok := st[k]; !ok {
			t.Fatalf("status missing %q", k)
		}
	}
	if st["scope_key"] != "conman/shop" {
		t.Fatalf("scope_key = %v", st["scope_key"])
	}
	id := g["id"].(float64)
	path := "/replica-groups/" + itoaID(id)

	// Duplicate name: 409 with the error and the field.
	rec = env.do("operator", pro, http.MethodPost, "/replica-groups", goodGroup)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"field":"name"`) {
		t.Fatalf("duplicate: %d %s, want 409 with field name", rec.Code, rec.Body.String())
	}

	// Validation failure: 400 with error and errors list.
	bad := `{"name":"web2","template":{"image":""},"placement":{"host_ids":["ghost"],"strategy":"spread"},"desired":2,"update":{"max_unavailable":1}}`
	rec = env.do("operator", pro, http.MethodPost, "/replica-groups", bad)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid: %d %s, want 400", rec.Code, rec.Body.String())
	}
	body := decode(t, rec)
	if body["error"] == nil || body["errors"] == nil {
		t.Fatalf("invalid body = %s, want error and errors", rec.Body.String())
	}

	// Validate: a clean body is ok; editing the existing group does not clash with itself.
	fresh := strings.Replace(goodGroup, `"name":"web"`, `"name":"fresh"`, 1)
	rec = env.do("operator", pro, http.MethodPost, "/replica-groups/validate", fresh)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("validate clean: %d %s", rec.Code, rec.Body.String())
	}
	withID := strings.Replace(goodGroup, `{"name"`, `{"id":`+itoaID(id)+`,"name"`, 1)
	rec = env.do("operator", pro, http.MethodPost, "/replica-groups/validate", withID)
	if !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("validate with own id reported a clash: %s", rec.Body.String())
	}
	rec = env.do("operator", pro, http.MethodPost, "/replica-groups/validate", goodGroup)
	if !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("validate without id should report the duplicate: %s", rec.Body.String())
	}

	// Update: a template change bumps the generation; a desired change does not.
	upd := `{"template":{"image":"nginx:1.28","ports":[{"container_port":80}]},"placement":{"host_ids":["h1","h2"],"strategy":"spread"},"desired":2,"update":{"max_unavailable":1}}`
	rec = env.do("operator", pro, http.MethodPut, path, upd)
	if rec.Code != http.StatusOK || decode(t, rec)["generation"].(float64) != 2 {
		t.Fatalf("update template: %d %s, want generation 2", rec.Code, rec.Body.String())
	}
	rec = env.do("operator", pro, http.MethodPut, path, strings.Replace(upd, `"desired":2`, `"desired":3`, 1))
	if decode(t, rec)["generation"].(float64) != 2 {
		t.Fatalf("scale via update bumped generation: %s", rec.Body.String())
	}

	// Scale: range check, then a valid count.
	if rec := env.do("operator", pro, http.MethodPost, path+"/scale", `{"replicas":101}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("scale 101: %d, want 400", rec.Code)
	}
	rec = env.do("operator", pro, http.MethodPost, path+"/scale", `{"replicas":1}`)
	if rec.Code != http.StatusOK || decode(t, rec)["desired"].(float64) != 1 {
		t.Fatalf("scale 1: %d %s", rec.Code, rec.Body.String())
	}

	// Restart bumps the generation; pause and resume flip the flag.
	rec = env.do("operator", pro, http.MethodPost, path+"/restart", "")
	if decode(t, rec)["generation"].(float64) != 3 {
		t.Fatalf("restart: %s, want generation 3", rec.Body.String())
	}
	if rec := env.do("operator", pro, http.MethodPost, path+"/pause", ""); decode(t, rec)["paused"] != true {
		t.Fatal("pause did not pause")
	}
	if rec := env.do("operator", pro, http.MethodPost, path+"/resume", ""); decode(t, rec)["paused"] != false {
		t.Fatal("resume did not resume")
	}

	// Bad id and unknown id.
	if rec := env.do("viewer", pro, http.MethodGet, "/replica-groups/abc", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id: %d, want 400", rec.Code)
	}
	if rec := env.do("viewer", pro, http.MethodGet, "/replica-groups/999", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("missing id: %d, want 404", rec.Code)
	}

	// Delete with keep: the row goes, and no container is touched.
	rec = env.do("operator", pro, http.MethodDelete, path+"?containers=keep", "")
	if rec.Code != http.StatusOK || len(env.removed) != 0 {
		t.Fatalf("delete keep: %d removed=%v", rec.Code, env.removed)
	}
	if rec := env.do("viewer", pro, http.MethodGet, path, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("after delete: %d, want 404", rec.Code)
	}
	if rec := env.do("operator", pro, http.MethodDelete, path+"?containers=sometimes", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad containers value: %d, want 400", rec.Code)
	}
}

func TestReplicaGroupDeleteRemoveCallsAgents(t *testing.T) {
	running := protocol.Container{ID: "c-0", Name: "shop-web-0", State: "running",
		Labels: map[string]string{replicas.LabelGroup: "web", replicas.LabelNamespace: "shop", replicas.LabelReplica: "0", replicas.LabelGeneration: "1"}}
	env := newReplicaEnv(t, testFleet(running))
	pro := models.DefaultFeatures(models.TierEnterprise)
	rec := env.do("operator", pro, http.MethodPost, "/replica-groups", goodGroup)
	id := decode(t, rec)["id"].(float64)
	rec = env.do("operator", pro, http.MethodDelete, "/replica-groups/"+itoaID(id), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete remove: %d %s", rec.Code, rec.Body.String())
	}
	if len(env.removed) != 1 || env.removed[0] != "h1/c-0" {
		t.Fatalf("removed = %v, want h1/c-0", env.removed)
	}
}

func itoaID(f float64) string {
	return strconv.FormatInt(int64(f), 10)
}

func replicaNow() time.Time { return time.Now() }
