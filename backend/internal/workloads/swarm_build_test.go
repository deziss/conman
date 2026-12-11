package workloads

import (
	"testing"
	"time"

	"conman-backend/pkg/protocol"
)

func TestSwarmServiceWorkloadsCarryDesired(t *testing.T) {
	now := time.Now()
	manager := func(id string, last time.Time, services ...protocol.SwarmService) Host {
		return Host{
			ID: id, Name: id, RuntimeType: "docker", LastReport: last,
			HostInfo: &protocol.HostInfo{RuntimeType: "docker", Swarm: &protocol.SwarmInfo{ClusterID: "cl-1", IsManager: true}},
			Services: services,
		}
	}
	web := protocol.SwarmService{ID: "s-web", Name: "shop_web", Stack: "shop", Mode: "replicated", Desired: 3, Running: 2}
	db := protocol.SwarmService{ID: "s-db", Name: "shop_db", Stack: "shop", Mode: "replicated", Desired: 1, Running: 0}

	// The worker's own containers have no cluster id it can learn (workers
	// cannot read it from Docker), so the service's container is shown on a
	// manager host here. Both managers report the same services; the newer
	// report wins.
	m2 := manager("m2", now, web, db)
	m2.Containers = []protocol.Container{{
		ID: "c1", Name: "shop_web.1.abc", State: "running",
		Labels: map[string]string{"com.docker.swarm.service.name": "shop_web", "com.docker.stack.namespace": "shop"},
	}}
	fleet := Fleet{Hosts: []Host{manager("m1", now.Add(-5*time.Second), web), m2}}
	scopes := Build(fleet, nil, nil, now)

	var shop *ScopeDetail
	for i := range scopes {
		if scopes[i].Scope.Key == "swarm/cl-1/shop" {
			shop = &scopes[i]
		}
	}
	if shop == nil {
		t.Fatalf("no swarm/cl-1/shop scope in %+v", scopes)
	}
	if shop.Scope.Kind != KindSwarm || shop.Scope.Cluster != "cl-1" || shop.Scope.Name != "shop" {
		t.Fatalf("scope summary = %+v", shop.Scope)
	}
	byName := map[string]WorkloadView{}
	for _, w := range shop.Workloads {
		byName[w.Name] = w
	}
	web1, ok := byName["shop_web"]
	if !ok || web1.Kind != "service" || web1.Desired == nil || *web1.Desired != 3 || web1.Running != 1 {
		t.Fatalf("shop_web = %+v", web1)
	}
	// shop_db has no container anywhere, but it still appears with its desired count.
	db1, ok := byName["shop_db"]
	if !ok || db1.Kind != "service" || db1.Desired == nil || *db1.Desired != 1 || db1.Running != 0 {
		t.Fatalf("shop_db = %+v", db1)
	}
}

func TestSwarmWorkloadWithoutServiceReportHasNilDesired(t *testing.T) {
	now := time.Now()
	fleet := Fleet{Hosts: []Host{{
		ID: "w1", Name: "worker-1", RuntimeType: "docker", LastReport: now,
		HostInfo: &protocol.HostInfo{RuntimeType: "docker", Swarm: &protocol.SwarmInfo{ClusterID: "cl-1"}},
		Containers: []protocol.Container{{
			ID: "c1", Name: "orphan.1", State: "running",
			Labels: map[string]string{"com.docker.swarm.service.name": "orphan", "com.docker.stack.namespace": "shop"},
		}},
	}}}
	scopes := Build(fleet, nil, nil, now)
	if len(scopes) != 1 || len(scopes[0].Workloads) != 1 {
		t.Fatalf("scopes = %+v", scopes)
	}
	w := scopes[0].Workloads[0]
	if w.Desired != nil || w.Kind != "service" {
		t.Fatalf("workload = %+v, want kind service and nil desired", w)
	}
}

func TestSwarmScopeKeyForServicesOutsideStack(t *testing.T) {
	if got := SwarmScopeKey("cl-1", ""); got != "swarm/cl-1/_services" {
		t.Fatalf("key = %q", got)
	}
	if got := SwarmScopeKey("cl-1", "shop"); got != "swarm/cl-1/shop" {
		t.Fatalf("key = %q", got)
	}
}

// A swarm container that carries a pod must merge into the same lowercase
// service workload as its siblings, not a second "Service" workload.
func TestSwarmPodContainerMergesIntoServiceWorkload(t *testing.T) {
	now := time.Now()
	labels := map[string]string{"com.docker.swarm.service.name": "shop_web", "com.docker.stack.namespace": "shop"}
	fleet := Fleet{Hosts: []Host{{
		ID: "m1", Name: "m1", RuntimeType: "docker", LastReport: now,
		HostInfo: &protocol.HostInfo{RuntimeType: "docker", Swarm: &protocol.SwarmInfo{ClusterID: "cl-1", IsManager: true}},
		Services: []protocol.SwarmService{{ID: "s-web", Name: "shop_web", Stack: "shop", Mode: "replicated", Desired: 2, Running: 2}},
		Containers: []protocol.Container{
			{ID: "c1", Name: "shop_web.1", State: "running", PodName: "pod-a", Labels: labels},
			{ID: "c2", Name: "shop_web.2", State: "running", Labels: labels},
		},
	}}}
	scopes := Build(fleet, nil, nil, now)
	if len(scopes) != 1 || len(scopes[0].Workloads) != 1 {
		t.Fatalf("want one swarm scope with one workload, got %+v", scopes)
	}
	w := scopes[0].Workloads[0]
	if w.Kind != WorkloadKindService || w.Name != "shop_web" {
		t.Fatalf("workload kind/name = %q/%q, want service/shop_web", w.Kind, w.Name)
	}
	if len(w.Containers) != 1 || len(w.Pods) != 1 || w.Running != 2 {
		t.Fatalf("workload = %+v, want one loose container, one pod, two running", w)
	}
	if w.Desired == nil || *w.Desired != 2 {
		t.Fatalf("desired = %v, want 2 from the service report", w.Desired)
	}
}
