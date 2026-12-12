package api

import (
	"context"
	"encoding/json"
	"sort"
	"testing"
	"time"

	"conman-backend/internal/models"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"
)

var swarmWorkerLabels = map[string]string{
	"com.docker.swarm.service.name": "shop_web",
	"com.docker.stack.namespace":    "shop",
}

// seedSwarmWorkerFleet registers one manager of swarmTestClusterID that lists
// node-w1 but not node-w2, plus two workers. A worker knows its node id and
// never its cluster id.
func seedSwarmWorkerFleet(h *AgentHandler, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := swarmManagerState("m1", "m1.example.test", now, swarmService("s-web", "shop_web", "shop", 2, 2))
	m.SwarmNodes = []protocol.SwarmNode{
		{ID: "node-m1", Hostname: "m1", Role: "manager", State: "ready"},
		{ID: "node-w1", Hostname: "w1", Role: "worker", State: "ready"},
	}
	h.agents["m1"] = m
	for id, node := range map[string]string{"w1": "node-w1", "w2": "node-w2"} {
		h.agents[id] = &AgentState{
			ID: id, Name: id, RuntimeType: "docker", LastReport: now,
			HostInfo: &protocol.HostInfo{RuntimeType: "docker", Swarm: &protocol.SwarmInfo{NodeID: node, Role: "worker"}},
			Containers: []protocol.Container{
				{ID: "c-" + id, Name: "shop_web.1." + id, State: "running", Labels: swarmWorkerLabels},
			},
		}
	}
}

func buildScopeKeys(t *testing.T, fleet workloads.Fleet, now time.Time) []string {
	t.Helper()
	var keys []string
	for _, s := range workloads.Build(fleet, nil, nil, now) {
		keys = append(keys, s.Scope.Key)
	}
	sort.Strings(keys)
	return keys
}

// The Namespaces view must place a worker's containers in the cluster scope on
// both read paths: the in-memory registry (SQLite, one instance) and the
// persisted snapshots (PostgreSQL, shared by every instance). The snapshot path
// decodes AgentState JSON through a mirrored struct, so this also guards the
// swarm_nodes tag staying in step between the two.
func TestSwarmWorkerResolvedToClusterOnBothReadPaths(t *testing.T) {
	h, db := runtimeEventsHandler(t)
	now := time.Now()
	seedSwarmWorkerFleet(h, now)

	want := []string{"swarm/cl-1/shop", "swarm/w2/shop"}

	inMemory, err := h.Fleet(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := buildScopeKeys(t, inMemory, now); !equalStrings(got, want) {
		t.Fatalf("in-memory scopes = %v, want %v", got, want)
	}

	h.mu.RLock()
	for id, a := range h.agents {
		raw, err := json.Marshal(cloneForSnapshotLocked(a))
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&models.AgentSnapshot{AgentID: id, ReportJSON: raw, Timestamp: now}).Error; err != nil {
			t.Fatal(err)
		}
	}
	h.mu.RUnlock()
	fromSnapshots, err := workloads.DBFleet{DB: db}.Fleet(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := buildScopeKeys(t, fromSnapshots, now); !equalStrings(got, want) {
		t.Fatalf("snapshot scopes = %v, want %v", got, want)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func swarmWorkerEvent(agentID, containerID string) protocol.ContainerEvent {
	return protocol.ContainerEvent{
		AgentID: agentID, ContainerID: containerID, ContainerName: "shop_web.1", Action: "die",
		Timestamp: time.Now().UTC(), Attributes: map[string]string{"exitCode": "1"},
	}
}

func ingestWorkerEvent(t *testing.T, h *AgentHandler, agentID, containerID string) {
	t.Helper()
	if !h.ingestEvent(agentID, swarmWorkerEvent(agentID, containerID)) {
		t.Fatalf("ingest rejected the event for %s", agentID)
	}
}

// Event tagging must agree with the read model, otherwise a worker's events
// would sit in a scope its containers are no longer in.
func TestIngestEventForSwarmWorkerUsesClusterScope(t *testing.T) {
	h, db := runtimeEventsHandler(t)
	seedSwarmWorkerFleet(h, time.Now())

	ingestWorkerEvent(t, h, "w1", "c-w1") // listed by the manager
	ingestWorkerEvent(t, h, "w2", "c-w2") // not listed: stays under its host
	waitRows(t, db, 2)

	scopes := map[string]string{}
	var rows []models.RuntimeEvent
	db.Find(&rows)
	for _, r := range rows {
		scopes[r.AgentID] = r.ScopeKey
	}
	if scopes["w1"] != "swarm/cl-1/shop" || scopes["w2"] != "swarm/w2/shop" {
		t.Fatalf("event scopes = %v, want w1 in swarm/cl-1/shop and w2 in swarm/w2/shop", scopes)
	}
}

// taggedScope is the scope ingest would store for an event of a worker's
// container, computed the way ingestEvent does but without the events store, so
// the test does not depend on the store's flush timing.
func taggedScope(t *testing.T, h *AgentHandler, agentID, containerID string) string {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	row, ok := buildRuntimeEvent(h.agents[agentID], agentID, swarmWorkerEvent(agentID, containerID), now, h.swarmNodeClustersLocked(now))
	if !ok {
		t.Fatalf("event for %s/%s was not stored", agentID, containerID)
	}
	return row.ScopeKey
}

// A report that brings the manager's node list must re-tag the next worker event
// at once; the cached index may not hold the pre-report membership.
func TestApplyReportWithNodeListRetagsWorkerEvents(t *testing.T) {
	h, _ := runtimeEventsHandler(t)
	now := time.Now()
	h.mu.Lock()
	h.agents["m1"] = swarmManagerState("m1", "m1.example.test", now)
	h.agents["w1"] = &AgentState{
		ID: "w1", Name: "w1", RuntimeType: "docker", LastReport: now,
		HostInfo: &protocol.HostInfo{RuntimeType: "docker", Swarm: &protocol.SwarmInfo{NodeID: "node-w1", Role: "worker"}},
		Containers: []protocol.Container{
			{ID: "c-w1", Name: "shop_web.1.w1", State: "running", Labels: swarmWorkerLabels},
		},
	}
	h.mu.Unlock()

	// Before any node list: the worker stays under its host. This also fills the cache.
	if got := taggedScope(t, h, "w1", "c-w1"); got != "swarm/w1/shop" {
		t.Fatalf("scope before the node list = %q, want swarm/w1/shop", got)
	}

	ok := h.applyReport("m1", &protocol.AgentReport{
		AgentID: "m1",
		SwarmNodes: []protocol.SwarmNode{
			{ID: "node-m1", Hostname: "m1", Role: "manager", State: "ready"},
			{ID: "node-w1", Hostname: "w1", Role: "worker", State: "ready"},
		},
	}, time.Now())
	if !ok {
		t.Fatal("manager report rejected")
	}
	h.mu.RLock()
	stored := len(h.agents["m1"].SwarmNodes)
	h.mu.RUnlock()
	if stored != 2 {
		t.Fatalf("manager state holds %d swarm nodes, want 2", stored)
	}

	if got := taggedScope(t, h, "w1", "c-w1"); got != "swarm/"+swarmTestClusterID+"/shop" {
		t.Fatalf("scope after the node list = %q, want swarm/%s/shop", got, swarmTestClusterID)
	}
}

func TestSwarmMembershipChanged(t *testing.T) {
	info := func(node, cluster string) *protocol.HostInfo {
		return &protocol.HostInfo{Swarm: &protocol.SwarmInfo{NodeID: node, ClusterID: cluster}}
	}
	nodes := func(ids ...string) []protocol.SwarmNode {
		var out []protocol.SwarmNode
		for _, id := range ids {
			out = append(out, protocol.SwarmNode{ID: id, State: "ready"})
		}
		return out
	}
	tests := []struct {
		name       string
		prev, next *protocol.HostInfo
		pn, nn     []protocol.SwarmNode
		want       bool
	}{
		{"nothing changed", info("n1", "c1"), info("n1", "c1"), nodes("a", "b"), nodes("a", "b"), false},
		{"no swarm either side", &protocol.HostInfo{}, nil, nil, nil, false},
		{"node joined", info("n1", "c1"), info("n1", "c1"), nodes("a"), nodes("a", "b"), true},
		{"node state changed", info("n1", "c1"), info("n1", "c1"), nodes("a"), []protocol.SwarmNode{{ID: "a", State: "down"}}, true},
		{"host joined a swarm", &protocol.HostInfo{}, info("n1", ""), nil, nil, true},
		{"host promoted", info("n1", ""), info("n1", "c1"), nil, nodes("a"), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := swarmMembershipChanged(tc.prev, tc.next, tc.pn, tc.nn); got != tc.want {
				t.Fatalf("changed = %v, want %v", got, tc.want)
			}
		})
	}
}
