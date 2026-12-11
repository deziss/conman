package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"conman-backend/internal/lease"
	"conman-backend/internal/models"
	"conman-backend/internal/replicas"
	"conman-backend/internal/workloads"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

// Replica groups (feature replica_groups, Pro and Enterprise). Reads need
// replicagroups:read, writes need replicagroups:write. The controller does the
// work asynchronously; these handlers store the desired state, validate it, and
// audit the change.

const replicaGroupBodyLimit = 64 << 10

// ReplicaGroupHandler serves /api/v1/replica-groups.
type ReplicaGroupHandler struct {
	DB         *gorm.DB
	Agents     *AgentHandler
	Fleet      workloads.FleetSource
	Controller *replicas.Controller
	Client     replicas.AgentClient
}

// NewReplicaGroupHandler wires the routes to the database, the agent registry
// (for audit and for deletes), the fleet, and the controller (for status).
func NewReplicaGroupHandler(db *gorm.DB, agents *AgentHandler, fleet workloads.FleetSource, ctrl *replicas.Controller) *ReplicaGroupHandler {
	return &ReplicaGroupHandler{
		DB:         db,
		Agents:     agents,
		Fleet:      fleet,
		Controller: ctrl,
		Client:     NewReplicaAgentClient(agents),
	}
}

// RegisterRoutes mounts the replica group routes behind the feature gate and
// the Casbin object replicagroups.
func (h *ReplicaGroupHandler) RegisterRoutes(r chi.Router, requirePermission func(obj, act string) func(http.Handler) http.Handler, requireFeature func(string) func(http.Handler) http.Handler) {
	r.Route("/replica-groups", func(r chi.Router) {
		r.Use(requireFeature("replica_groups"))
		r.Group(func(r chi.Router) {
			r.Use(requirePermission("replicagroups", "read"))
			r.Get("/", h.List)
			r.Get("/{id}", h.Get)
		})
		r.Group(func(r chi.Router) {
			r.Use(requirePermission("replicagroups", "write"))
			r.Post("/", h.Create)
			r.Post("/validate", h.Validate)
			r.Put("/{id}", h.Update)
			r.Post("/{id}/scale", h.Scale)
			r.Post("/{id}/restart", h.Restart)
			r.Post("/{id}/pause", h.Pause)
			r.Post("/{id}/resume", h.Resume)
			r.Delete("/{id}", h.Delete)
		})
	})
}

// groupInput is the body of create, update and validate. Name and namespace
// are fixed at create; update ignores them, and paused is changed only through
// pause and resume.
type groupInput struct {
	// ID is read only by validate: the group being edited, so its own name is
	// not reported as a duplicate. Create and update ignore it.
	ID        uint                    `json:"id,omitempty"`
	Name      string                  `json:"name"`
	Namespace string                  `json:"namespace"`
	Template  models.ReplicaTemplate  `json:"template"`
	Placement models.ReplicaPlacement `json:"placement"`
	Desired   int                     `json:"desired"`
	Update    models.ReplicaUpdate    `json:"update"`
	Paused    bool                    `json:"paused"`
}

// groupView is the wire shape of one group: the stored fields plus status.
type groupView struct {
	models.ReplicaGroup
	Status groupStatus `json:"status"`
}

type groupStatus struct {
	Running    int            `json:"running"`
	Ready      int            `json:"ready"`
	Updated    int            `json:"updated"`
	Replicas   []replicaView  `json:"replicas"`
	ScopeKey   string         `json:"scope_key"`
	Controller controllerView `json:"controller"`
}

type replicaView struct {
	Index        int    `json:"index"`
	AgentID      string `json:"agent_id"`
	HostName     string `json:"host_name"`
	ContainerID  string `json:"container_id"`
	State        string `json:"state"`
	Generation   int64  `json:"generation"`
	RestartCount int    `json:"restart_count"`
}

// controllerView says who holds the replica-controller lease. LastReconcileAt
// is known only on the instance that holds it; elsewhere it is null.
type controllerView struct {
	Holder          string     `json:"holder"`
	Live            bool       `json:"live"`
	LastReconcileAt *time.Time `json:"last_reconcile_at"`
}

// normalizeGroup fills defaults and makes every list non-nil, so responses carry
// [] rather than null.
func normalizeGroup(g *models.ReplicaGroup) {
	if g.Namespace == "" {
		g.Namespace = "default"
	}
	t := &g.Template
	if t.Cmd == nil {
		t.Cmd = []string{}
	}
	if t.Env == nil {
		t.Env = []string{}
	}
	if t.Ports == nil {
		t.Ports = []models.ReplicaPort{}
	}
	if t.Volumes == nil {
		t.Volumes = []string{}
	}
	if t.Labels == nil {
		t.Labels = map[string]string{}
	}
	for i := range t.Ports {
		if t.Ports[i].Protocol == "" {
			t.Ports[i].Protocol = "tcp"
		}
	}
	if t.RestartPolicy == "" {
		t.RestartPolicy = "unless-stopped"
	}
	if g.Placement.HostIDs == nil {
		g.Placement.HostIDs = []string{}
	}
	if g.Placement.Strategy == "" {
		g.Placement.Strategy = "spread"
	}
	if g.Update.MaxUnavailable == 0 {
		g.Update.MaxUnavailable = 1
	}
}

// toGroup builds the stored shape from a body, with the given name and
// namespace.
func (in groupInput) toGroup(name, namespace string) models.ReplicaGroup {
	g := models.ReplicaGroup{
		Name:      name,
		Namespace: namespace,
		Template:  in.Template,
		Placement: in.Placement,
		Desired:   in.Desired,
		Update:    in.Update,
		Paused:    in.Paused,
	}
	normalizeGroup(&g)
	return g
}

// writeGroupErrors sends a validation failure: a summary and the field list.
func writeGroupErrors(w http.ResponseWriter, status int, msg string, errs []replicas.FieldError) {
	if errs == nil {
		errs = []replicas.FieldError{}
	}
	WriteJSON(w, status, map[string]any{"error": msg, "errors": errs})
}

// controllerStatus reads the lease holder and what this process knows.
func (h *ReplicaGroupHandler) controllerStatus() controllerView {
	var cv controllerView
	holder, _, live, err := lease.New(h.DB).Holder(replicas.LeaseName)
	if err == nil {
		cv.Holder = holder
		cv.Live = live
	}
	if h.Controller != nil && cv.Holder != "" && cv.Holder == h.Controller.Holder {
		cv.LastReconcileAt = h.Controller.Status().LastReconcileAt
	}
	return cv
}

// fleetView reads the fleet, failing soft: an unreadable fleet shows groups
// with no replicas rather than failing the request.
func (h *ReplicaGroupHandler) fleetView(r *http.Request) workloads.Fleet {
	if h.Fleet == nil {
		return workloads.Fleet{}
	}
	f, err := h.Fleet.Fleet(r.Context())
	if err != nil {
		return workloads.Fleet{}
	}
	return f
}

// view builds the wire shape of one group from the fleet.
func view(fleet workloads.Fleet, cv controllerView, g models.ReplicaGroup) groupView {
	obs := replicas.Observe(fleet, g.Namespace, g.Name)
	sort.Slice(obs, func(i, j int) bool {
		if obs[i].Index != obs[j].Index {
			return obs[i].Index < obs[j].Index
		}
		return obs[i].ContainerID < obs[j].ContainerID
	})
	st := groupStatus{ScopeKey: replicas.ScopeKey(g.Namespace), Controller: cv, Replicas: make([]replicaView, 0, len(obs))}
	for _, r := range obs {
		current := r.Generation == g.Generation
		if r.State == replicas.StateRunning {
			st.Running++
			if current {
				st.Ready++
			}
		}
		if current {
			st.Updated++
		}
		st.Replicas = append(st.Replicas, replicaView{
			Index: r.Index, AgentID: r.AgentID, HostName: r.HostName, ContainerID: r.ContainerID,
			State: r.State, Generation: r.Generation, RestartCount: r.RestartCount,
		})
	}
	return groupView{ReplicaGroup: g, Status: st}
}

func (h *ReplicaGroupHandler) loadAll(r *http.Request) ([]models.ReplicaGroup, error) {
	var rows []models.ReplicaGroup
	err := h.DB.WithContext(r.Context()).Order("namespace ASC, name ASC").Find(&rows).Error
	return rows, err
}

// loadGroup reads the group named by {id}, writing the error response itself.
func (h *ReplicaGroupHandler) loadGroup(w http.ResponseWriter, r *http.Request) (models.ReplicaGroup, bool) {
	var g models.ReplicaGroup
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		ErrorJSON(w, http.StatusBadRequest, "invalid replica group id")
		return g, false
	}
	err = h.DB.WithContext(r.Context()).First(&g, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		ErrorJSON(w, http.StatusNotFound, "replica group not found")
		return g, false
	}
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to load replica group")
		return g, false
	}
	return g, true
}

func (h *ReplicaGroupHandler) decodeInput(w http.ResponseWriter, r *http.Request) (groupInput, bool) {
	var in groupInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, replicaGroupBodyLimit)).Decode(&in); err != nil {
		ErrorJSON(w, http.StatusBadRequest, "invalid JSON body")
		return in, false
	}
	return in, true
}

// List handles GET /api/v1/replica-groups.
func (h *ReplicaGroupHandler) List(w http.ResponseWriter, r *http.Request) {
	rows, err := h.loadAll(r)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to list replica groups")
		return
	}
	fleet := h.fleetView(r)
	cv := h.controllerStatus()
	out := make([]groupView, 0, len(rows))
	for _, g := range rows {
		out = append(out, view(fleet, cv, g))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"groups": out})
}

// Get handles GET /api/v1/replica-groups/{id}.
func (h *ReplicaGroupHandler) Get(w http.ResponseWriter, r *http.Request) {
	g, ok := h.loadGroup(w, r)
	if !ok {
		return
	}
	WriteJSON(w, http.StatusOK, view(h.fleetView(r), h.controllerStatus(), g))
}

// validateFor runs the create rules against a candidate group. others are the
// stored groups it is checked against; self excludes the group being updated.
func (h *ReplicaGroupHandler) validateFor(r *http.Request, g models.ReplicaGroup, self uint) ([]replicas.FieldError, error) {
	rows, err := h.loadAll(r)
	if err != nil {
		return nil, err
	}
	others := make([]models.ReplicaGroup, 0, len(rows))
	for _, o := range rows {
		if o.ID != self {
			others = append(others, o)
		}
	}
	hosts := replicas.HostsFromFleet(h.fleetView(r), time.Now())
	g.ID = self
	return replicas.Validate(g, replicas.ValidateInput{Hosts: hosts, Others: others}), nil
}

// Create handles POST /api/v1/replica-groups.
func (h *ReplicaGroupHandler) Create(w http.ResponseWriter, r *http.Request) {
	in, ok := h.decodeInput(w, r)
	if !ok {
		return
	}
	g := in.toGroup(in.Name, in.Namespace)
	normalizeGroup(&g)
	// A name that is already taken is a conflict, not a validation failure. An
	// invalid name skips this lookup and is reported by validation below.
	if replicas.NameRE.MatchString(g.Name) && replicas.NameRE.MatchString(g.Namespace) {
		dup, err := h.exists(r, g.Namespace, g.Name)
		if err != nil {
			ErrorJSON(w, http.StatusInternalServerError, "failed to check replica group name")
			return
		}
		if dup {
			writeGroupErrors(w, http.StatusConflict, "replica group name already in use", []replicas.FieldError{{
				Field: "name", Message: fmt.Sprintf("a replica group named %q already exists in namespace %q", g.Name, g.Namespace),
			}})
			return
		}
	}
	errs, err := h.validateFor(r, g, 0)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to validate replica group")
		return
	}
	if len(errs) > 0 {
		writeGroupErrors(w, http.StatusBadRequest, "invalid replica group", errs)
		return
	}
	g.Generation = 1
	g.CreatedBy = getUserEmail(r)
	if err := h.DB.WithContext(r.Context()).Create(&g).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to save replica group")
		return
	}
	h.audit(r, g, "create", "created")
	WriteJSON(w, http.StatusCreated, view(h.fleetView(r), h.controllerStatus(), g))
}

func (h *ReplicaGroupHandler) exists(r *http.Request, namespace, name string) (bool, error) {
	var n int64
	err := h.DB.WithContext(r.Context()).Model(&models.ReplicaGroup{}).
		Where("namespace = ? AND name = ?", namespace, name).Count(&n).Error
	return n > 0, err
}

// Validate handles POST /api/v1/replica-groups/validate. It runs the create
// rules and reports the result; nothing is written. Problems come back as 200
// with ok false, so a form can show them without treating them as failures.
func (h *ReplicaGroupHandler) Validate(w http.ResponseWriter, r *http.Request) {
	in, ok := h.decodeInput(w, r)
	if !ok {
		return
	}
	g := in.toGroup(in.Name, in.Namespace)
	self := in.ID
	if q := r.URL.Query().Get("id"); q != "" {
		if v, err := strconv.ParseUint(q, 10, 64); err == nil {
			self = uint(v)
		}
	}
	errs, err := h.validateFor(r, g, self)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to validate replica group")
		return
	}
	if errs == nil {
		errs = []replicas.FieldError{}
	}
	WriteJSON(w, http.StatusOK, map[string]any{"ok": len(errs) == 0, "errors": errs})
}

// Update handles PUT /api/v1/replica-groups/{id}. A change to the template or
// the placement bumps the generation, which the controller rolls out. A change
// to desired or update settings does not.
func (h *ReplicaGroupHandler) Update(w http.ResponseWriter, r *http.Request) {
	cur, ok := h.loadGroup(w, r)
	if !ok {
		return
	}
	in, ok := h.decodeInput(w, r)
	if !ok {
		return
	}
	next := in.toGroup(cur.Name, cur.Namespace)
	next.Paused = cur.Paused
	next.Generation = cur.Generation
	normalizeGroup(&cur)
	if !sameJSON(cur.Template, next.Template) || !sameJSON(cur.Placement, next.Placement) {
		next.Generation = cur.Generation + 1
	}
	errs, err := h.validateFor(r, next, cur.ID)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to validate replica group")
		return
	}
	if len(errs) > 0 {
		writeGroupErrors(w, http.StatusBadRequest, "invalid replica group", errs)
		return
	}
	cur.Template = next.Template
	cur.Placement = next.Placement
	cur.Desired = next.Desired
	cur.Update = next.Update
	cur.Generation = next.Generation
	if err := h.DB.WithContext(r.Context()).Save(&cur).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to save replica group")
		return
	}
	h.audit(r, cur, "update", "updated")
	WriteJSON(w, http.StatusOK, view(h.fleetView(r), h.controllerStatus(), cur))
}

// sameJSON compares two values by their JSON form, so a nil list and an empty
// list count as the same template.
func sameJSON(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(x) == string(y)
}

// Scale handles POST /api/v1/replica-groups/{id}/scale with {"replicas": N}.
// Only the count and the fixed-port rule are checked here, so a scale-down is
// not blocked by an unrelated problem elsewhere in the group.
func (h *ReplicaGroupHandler) Scale(w http.ResponseWriter, r *http.Request) {
	g, ok := h.loadGroup(w, r)
	if !ok {
		return
	}
	var req struct {
		Replicas *int `json:"replicas"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		ErrorJSON(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Replicas == nil || *req.Replicas < 0 || *req.Replicas > replicas.MaxDesired {
		writeGroupErrors(w, http.StatusBadRequest, "invalid replica count", []replicas.FieldError{{
			Field: "replicas", Message: fmt.Sprintf("replicas must be between 0 and %d", replicas.MaxDesired),
		}})
		return
	}
	n := *req.Replicas
	for i, p := range g.Template.Ports {
		if p.HostPort != 0 && n > len(g.Placement.HostIDs) {
			writeGroupErrors(w, http.StatusBadRequest, "invalid replica count", []replicas.FieldError{{
				Field:   "replicas",
				Message: fmt.Sprintf("fixed host port %d (template.ports[%d]) needs one host per replica: %d replicas exceed the %d hosts in placement", p.HostPort, i, n, len(g.Placement.HostIDs)),
			}})
			return
		}
	}
	g.Desired = n
	if err := h.DB.WithContext(r.Context()).Model(&g).Update("desired", n).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to save replica group")
		return
	}
	h.audit(r, g, "scale", fmt.Sprintf("scaled to %d replicas", n))
	WriteJSON(w, http.StatusOK, view(h.fleetView(r), h.controllerStatus(), g))
}

// Restart handles POST /api/v1/replica-groups/{id}/restart. It bumps the
// generation, so every replica is replaced in turn within max_unavailable.
func (h *ReplicaGroupHandler) Restart(w http.ResponseWriter, r *http.Request) {
	g, ok := h.loadGroup(w, r)
	if !ok {
		return
	}
	g.Generation++
	if err := h.DB.WithContext(r.Context()).Model(&g).Update("generation", g.Generation).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to save replica group")
		return
	}
	h.audit(r, g, "restart", "started a rolling restart of")
	WriteJSON(w, http.StatusOK, view(h.fleetView(r), h.controllerStatus(), g))
}

// Pause handles POST /api/v1/replica-groups/{id}/pause.
func (h *ReplicaGroupHandler) Pause(w http.ResponseWriter, r *http.Request) {
	h.setPaused(w, r, true)
}

// Resume handles POST /api/v1/replica-groups/{id}/resume.
func (h *ReplicaGroupHandler) Resume(w http.ResponseWriter, r *http.Request) {
	h.setPaused(w, r, false)
}

func (h *ReplicaGroupHandler) setPaused(w http.ResponseWriter, r *http.Request, paused bool) {
	g, ok := h.loadGroup(w, r)
	if !ok {
		return
	}
	action, past := "resume", "resumed"
	if paused {
		action, past = "pause", "paused"
	}
	if err := h.DB.WithContext(r.Context()).Model(&g).Update("paused", paused).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to save replica group")
		return
	}
	g.Paused = paused
	h.audit(r, g, action, past)
	WriteJSON(w, http.StatusOK, view(h.fleetView(r), h.controllerStatus(), g))
}

// Delete handles DELETE /api/v1/replica-groups/{id}?containers=keep|remove.
// The group is paused first so the controller cannot recreate anything while
// the containers are removed. With remove (the default), replicas on reachable
// hosts are removed; if any removal fails the group stays paused and the request
// fails, so it can be retried. Replicas on unreachable hosts are left and listed
// in "left". With keep, the containers stay and every one is listed.
func (h *ReplicaGroupHandler) Delete(w http.ResponseWriter, r *http.Request) {
	mode := r.URL.Query().Get("containers")
	if mode == "" {
		mode = "remove"
	}
	if mode != "keep" && mode != "remove" {
		ErrorJSON(w, http.StatusBadRequest, "containers must be keep or remove")
		return
	}
	g, ok := h.loadGroup(w, r)
	if !ok {
		return
	}
	if err := h.DB.WithContext(r.Context()).Model(&g).Update("paused", true).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to pause replica group")
		return
	}

	fleet := h.fleetView(r)
	obs := replicas.Observe(fleet, g.Namespace, g.Name)
	hosts := replicas.HostsFromFleet(fleet, time.Now())
	left := []string{}
	if mode == "keep" {
		for _, rep := range obs {
			left = append(left, rep.ContainerID)
		}
	} else {
		var failed []string
		for _, rep := range obs {
			if !hosts[rep.AgentID].Reachable {
				left = append(left, rep.ContainerID)
				continue
			}
			if err := h.Client.RemoveContainer(r.Context(), rep.AgentID, rep.ContainerID); err != nil {
				failed = append(failed, rep.ContainerName+": "+err.Error())
			}
		}
		if len(failed) > 0 {
			ErrorJSON(w, http.StatusBadGateway, "could not remove some replicas; the group stays paused, fix the hosts and delete it again: "+strings.Join(failed, "; "))
			return
		}
	}

	if err := h.DB.WithContext(r.Context()).Delete(&models.ReplicaGroup{}, g.ID).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "failed to delete replica group")
		return
	}
	h.audit(r, g, "delete", "deleted")
	WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "containers": mode, "left": left})
}

// audit records a successful change, in the same form the swarm routes use.
func (h *ReplicaGroupHandler) audit(r *http.Request, g models.ReplicaGroup, action, detail string) {
	if h.Agents == nil || h.Agents.Activity == nil {
		return
	}
	user := getUserEmail(r)
	key := g.Namespace + "/" + g.Name
	h.Agents.Activity.RecordUserAction(user, "", key, "", "replica_group."+action)
	go h.Agents.Activity.RecordActivity("", "", "replica_group", action, "info", key, g.Namespace,
		"user:"+user, "user", fmt.Sprintf("User %s %s replica group %s", user, detail, key), "", "", nil, time.Now())
}
