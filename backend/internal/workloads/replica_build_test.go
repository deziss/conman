package workloads

import (
	"testing"
	"time"

	"conman-backend/pkg/protocol"
)

// A replica group appears in its conman/<ns> scope with its desired count even
// when no container of it is running, and running replicas merge into it.
func TestReplicaGroupWorkloadsCarryDesired(t *testing.T) {
	now := time.Now()
	replica := protocol.Container{ID: "c1", Name: "shop-web-0", State: "running", Labels: map[string]string{
		"io.conman.replicagroup": "web", "io.conman.namespace": "shop", "io.conman.replica": "0", "io.conman.generation": "1",
	}}
	fleet := Fleet{
		Hosts:         []Host{{ID: "h1", Name: "h1", RuntimeType: "docker", LastReport: now, Containers: []protocol.Container{replica}}},
		ReplicaGroups: []ReplicaGroupRef{{Namespace: "shop", Name: "web", Desired: 2}, {Namespace: "shop", Name: "cache", Desired: 0}},
	}
	scopes := Build(fleet, nil, nil, now)
	var shop *ScopeDetail
	for i := range scopes {
		if scopes[i].Scope.Key == "conman/shop" {
			shop = &scopes[i]
		}
	}
	if shop == nil {
		t.Fatalf("no conman/shop scope in %+v", scopes)
	}
	byName := map[string]WorkloadView{}
	for _, w := range shop.Workloads {
		byName[w.Name] = w
	}
	web, ok := byName["web"]
	if !ok || web.Kind != "replica_group" || web.Desired == nil || *web.Desired != 2 || web.Running != 1 || len(web.Containers) != 1 {
		t.Fatalf("web = %+v, want kind replica_group, desired 2, one running replica", web)
	}
	cache, ok := byName["cache"]
	if !ok || cache.Kind != "replica_group" || cache.Desired == nil || *cache.Desired != 0 || len(cache.Containers) != 0 {
		t.Fatalf("cache = %+v, want a zero-container group listed with desired 0", cache)
	}
}

// A group with no containers anywhere still creates its scope.
func TestReplicaGroupWithoutContainersCreatesScope(t *testing.T) {
	scopes := Build(Fleet{ReplicaGroups: []ReplicaGroupRef{{Namespace: "empty", Name: "web", Desired: 1}}}, nil, nil, time.Now())
	if len(scopes) != 1 || scopes[0].Scope.Key != "conman/empty" || len(scopes[0].Workloads) != 1 {
		t.Fatalf("scopes = %+v", scopes)
	}
}
