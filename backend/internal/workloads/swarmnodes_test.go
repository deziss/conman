package workloads

import (
	"testing"
	"time"

	"conman-backend/pkg/protocol"
)

var swarmLabels = map[string]string{
	"com.docker.swarm.service.name": "shop_web",
	"com.docker.stack.namespace":    "shop",
}

func swarmNodes(pairs ...string) []protocol.SwarmNode {
	var out []protocol.SwarmNode
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, protocol.SwarmNode{ID: pairs[i], Hostname: pairs[i+1], Role: "worker", State: "ready"})
	}
	return out
}

// swarmManagerHost is a manager of cluster that lists nodes.
func swarmManagerHost(id, cluster, nodeID string, last time.Time, nodes []protocol.SwarmNode) Host {
	return Host{
		ID: id, Name: id, RuntimeType: "docker", LastReport: last,
		HostInfo: &protocol.HostInfo{RuntimeType: "docker", Swarm: &protocol.SwarmInfo{
			NodeID: nodeID, ClusterID: cluster, Role: "manager", IsManager: true,
		}},
		SwarmNodes: nodes,
	}
}

// swarmWorkerHost is a worker: it knows its node id but never its cluster id.
func swarmWorkerHost(id, nodeID string, last time.Time) Host {
	return Host{
		ID: id, Name: id, RuntimeType: "docker", LastReport: last,
		HostInfo: &protocol.HostInfo{RuntimeType: "docker", Swarm: &protocol.SwarmInfo{NodeID: nodeID, Role: "worker"}},
		Containers: []protocol.Container{{
			ID: "c-" + id, Name: "shop_web.1." + id, State: "running", Labels: swarmLabels,
		}},
	}
}

func scopeByKey(scopes []ScopeDetail, key string) *ScopeDetail {
	for i := range scopes {
		if scopes[i].Scope.Key == key {
			return &scopes[i]
		}
	}
	return nil
}

func scopeKeys(scopes []ScopeDetail) []string {
	keys := make([]string, 0, len(scopes))
	for _, s := range scopes {
		keys = append(keys, s.Scope.Key)
	}
	return keys
}

func TestSwarmNodeClustersWorkerResolvedThroughManagerList(t *testing.T) {
	m := swarmManagerHost("m1", "cl-1", "node-m1", now, swarmNodes("node-m1", "m1", "node-w1", "w1", "node-w2", "w2"))
	got := SwarmNodeClusters([]Host{m, swarmWorkerHost("w1", "node-w1", now)})
	for _, id := range []string{"node-m1", "node-w1", "node-w2"} {
		if got[id] != "cl-1" {
			t.Errorf("node %s -> %q, want cl-1 (index %v)", id, got[id], got)
		}
	}
}

func TestBuildPlacesWorkerInManagersClusterScope(t *testing.T) {
	web := protocol.SwarmService{ID: "s-web", Name: "shop_web", Stack: "shop", Mode: "replicated", Desired: 2, Running: 2}
	m := swarmManagerHost("m1", "cl-1", "node-m1", now, swarmNodes("node-m1", "m1", "node-w1", "w1", "node-w2", "w2"))
	m.Services = []protocol.SwarmService{web}
	m.Containers = []protocol.Container{{ID: "c-m1", Name: "shop_web.1.m1", State: "running", Labels: swarmLabels}}

	fleet := Fleet{Hosts: []Host{m, swarmWorkerHost("w1", "node-w1", now), swarmWorkerHost("w2", "node-w2", now)}}
	scopes := Build(fleet, nil, nil, now)

	// One scope for the whole stack, not one per worker host.
	if len(scopes) != 1 {
		t.Fatalf("scopes = %v, want just swarm/cl-1/shop", scopeKeys(scopes))
	}
	shop := scopeByKey(scopes, "swarm/cl-1/shop")
	if shop == nil {
		t.Fatalf("no swarm/cl-1/shop scope in %v", scopeKeys(scopes))
	}
	if shop.Scope.Cluster != "cl-1" || len(shop.Scope.Hosts) != 3 || shop.Scope.Containers.Total != 3 {
		t.Fatalf("scope = %+v, want cluster cl-1 across 3 hosts and 3 containers", shop.Scope)
	}
	if len(shop.Workloads) != 1 || shop.Workloads[0].Name != "shop_web" || shop.Workloads[0].Running != 3 {
		t.Fatalf("workloads = %+v, want one shop_web service with 3 running", shop.Workloads)
	}
	if d := shop.Workloads[0].Desired; d == nil || *d != 2 {
		t.Fatalf("desired = %v, want the manager's 2", d)
	}
}

func TestBuildWorkerNoManagerReportsFallsBackToHostScope(t *testing.T) {
	// No manager is known, so nothing can place the worker. Its containers stay
	// together under the host, as before.
	scopes := Build(Fleet{Hosts: []Host{swarmWorkerHost("w1", "node-w1", now)}}, nil, nil, now)
	if len(scopes) != 1 || scopes[0].Scope.Key != "swarm/w1/shop" {
		t.Fatalf("scopes = %v, want swarm/w1/shop", scopeKeys(scopes))
	}
	if scopes[0].Scope.Cluster != "w1" {
		t.Fatalf("cluster = %q, want the host id", scopes[0].Scope.Cluster)
	}
}

func TestBuildWorkerNotListedByItsManagerFallsBackToHostScope(t *testing.T) {
	// The manager exists but its list does not include node-w9 (for example the
	// worker just joined, or re-joined under a new node id).
	m := swarmManagerHost("m1", "cl-1", "node-m1", now, swarmNodes("node-m1", "m1", "node-w1", "w1"))
	scopes := Build(Fleet{Hosts: []Host{m, swarmWorkerHost("w9", "node-w9", now)}}, nil, nil, now)
	if scopeByKey(scopes, "swarm/w9/shop") == nil {
		t.Fatalf("scopes = %v, want swarm/w9/shop for the unlisted node", scopeKeys(scopes))
	}
}

func TestBuildTwoClustersStayApart(t *testing.T) {
	m1 := swarmManagerHost("m1", "cl-1", "node-m1", now, swarmNodes("node-m1", "m1", "node-a", "wa"))
	m2 := swarmManagerHost("m2", "cl-2", "node-m2", now, swarmNodes("node-m2", "m2", "node-b", "wb"))
	fleet := Fleet{Hosts: []Host{m1, m2, swarmWorkerHost("wa", "node-a", now), swarmWorkerHost("wb", "node-b", now)}}
	scopes := Build(fleet, nil, nil, now)

	// The same stack name in two clusters is two scopes, each with its own worker.
	a, b := scopeByKey(scopes, "swarm/cl-1/shop"), scopeByKey(scopes, "swarm/cl-2/shop")
	if a == nil || b == nil || len(scopes) != 2 {
		t.Fatalf("scopes = %v, want swarm/cl-1/shop and swarm/cl-2/shop", scopeKeys(scopes))
	}
	if len(a.Scope.Hosts) != 1 || a.Scope.Hosts[0].ID != "wa" || len(b.Scope.Hosts) != 1 || b.Scope.Hosts[0].ID != "wb" {
		t.Fatalf("hosts: cl-1=%+v cl-2=%+v", a.Scope.Hosts, b.Scope.Hosts)
	}
}

func TestSwarmNodeClustersStaleNodeIsDroppedByTheFresherManager(t *testing.T) {
	// m-old (older report) still lists node-w2; m-new (fresher) no longer does,
	// because the node was removed from the cluster. The fresher list wins, so
	// the stale entry must not keep placing node-w2 in the cluster.
	old := swarmManagerHost("m-old", "cl-1", "node-m1", now.Add(-time.Hour), swarmNodes("node-m1", "m1", "node-w1", "w1", "node-w2", "w2"))
	fresh := swarmManagerHost("m-new", "cl-1", "node-m2", now, swarmNodes("node-m1", "m1", "node-m2", "m2", "node-w1", "w1"))
	got := SwarmNodeClusters([]Host{old, fresh})
	if _, ok := got["node-w2"]; ok {
		t.Fatalf("removed node node-w2 still resolves to %q", got["node-w2"])
	}
	if got["node-w1"] != "cl-1" {
		t.Fatalf("node-w1 -> %q, want cl-1", got["node-w1"])
	}

	scopes := Build(Fleet{Hosts: []Host{old, fresh, swarmWorkerHost("w2", "node-w2", now)}}, nil, nil, now)
	if scopeByKey(scopes, "swarm/w2/shop") == nil {
		t.Fatalf("scopes = %v, want the removed node's containers under its host", scopeKeys(scopes))
	}
}

func TestSwarmNodeClustersKeepsLastListWhenManagerStopsReporting(t *testing.T) {
	// The only manager went quiet an hour ago. Its last list is still the best
	// knowledge of membership, and dropping it would move every worker's
	// containers to a host scope until the manager returns.
	m := swarmManagerHost("m1", "cl-1", "node-m1", now.Add(-time.Hour), swarmNodes("node-m1", "m1", "node-w1", "w1"))
	scopes := Build(Fleet{Hosts: []Host{m, swarmWorkerHost("w1", "node-w1", now)}}, nil, nil, now)
	if scopeByKey(scopes, "swarm/cl-1/shop") == nil {
		t.Fatalf("scopes = %v, want swarm/cl-1/shop from the last known list", scopeKeys(scopes))
	}
}

func TestSwarmNodeClustersManagerWithoutListDoesNotMaskOneWithAList(t *testing.T) {
	// A newer manager running an older agent reports no node list. The older
	// manager's list must still be used rather than treated as "no members".
	withList := swarmManagerHost("m1", "cl-1", "node-m1", now.Add(-time.Minute), swarmNodes("node-m1", "m1", "node-w1", "w1"))
	noList := swarmManagerHost("m2", "cl-1", "node-m2", now, nil)
	got := SwarmNodeClusters([]Host{withList, noList})
	if got["node-w1"] != "cl-1" {
		t.Fatalf("node-w1 -> %q, want cl-1 (index %v)", got["node-w1"], got)
	}
	// The listless manager is still authoritative about its own node.
	if got["node-m2"] != "cl-1" {
		t.Fatalf("node-m2 -> %q, want cl-1", got["node-m2"])
	}
}

func TestSwarmNodeClustersConflictingClaimsPreferTheNewerManager(t *testing.T) {
	a := swarmManagerHost("ma", "cl-a", "node-ma", now.Add(-time.Hour), swarmNodes("node-ma", "ma", "node-x", "x"))
	b := swarmManagerHost("mb", "cl-b", "node-mb", now, swarmNodes("node-mb", "mb", "node-x", "x"))
	for _, hosts := range [][]Host{{a, b}, {b, a}} {
		if got := SwarmNodeClusters(hosts)["node-x"]; got != "cl-b" {
			t.Fatalf("node-x -> %q, want cl-b regardless of host order", got)
		}
	}
}

func TestSwarmNodeClustersIgnoresDemotedAndNonSwarmHosts(t *testing.T) {
	// A host that used to be a manager but now reports no cluster id (demoted to
	// worker) must not contribute its old list, and a host outside any swarm has
	// nothing to say.
	demoted := swarmManagerHost("m1", "", "node-m1", now, swarmNodes("node-w1", "w1"))
	demoted.HostInfo.Swarm.IsManager = false
	plain := Host{ID: "h2", LastReport: now, HostInfo: &protocol.HostInfo{RuntimeType: "docker"}}
	noInfo := Host{ID: "h3", LastReport: now}
	if got := SwarmNodeClusters([]Host{demoted, plain, noInfo}); len(got) != 0 {
		t.Fatalf("index = %v, want empty", got)
	}
}

func TestClassifySwarmClusterSources(t *testing.T) {
	clusters := map[string]string{"node-w1": "cl-1"}
	container := protocol.Container{ID: "c1", Labels: swarmLabels}
	tests := []struct {
		name string
		in   Input
		want string
	}{
		{
			name: "manager keeps the cluster id it reports",
			in:   Input{HostID: "h1", HostInfo: hostInfo("docker", "", &protocol.SwarmInfo{NodeID: "node-w1", ClusterID: "own"}), Container: container, SwarmClusters: clusters},
			want: "swarm/own/shop",
		},
		{
			name: "worker resolves through its node id",
			in:   Input{HostID: "h1", HostInfo: hostInfo("docker", "", &protocol.SwarmInfo{NodeID: "node-w1"}), Container: container, SwarmClusters: clusters},
			want: "swarm/cl-1/shop",
		},
		{
			name: "unknown node falls back to the host",
			in:   Input{HostID: "h1", HostInfo: hostInfo("docker", "", &protocol.SwarmInfo{NodeID: "node-zz"}), Container: container, SwarmClusters: clusters},
			want: "swarm/h1/shop",
		},
		{
			name: "no index falls back to the host",
			in:   Input{HostID: "h1", HostInfo: hostInfo("docker", "", &protocol.SwarmInfo{NodeID: "node-w1"}), Container: container},
			want: "swarm/h1/shop",
		},
		{
			name: "host reports no node id: the task's node label is used",
			in: Input{HostID: "h1", HostInfo: hostInfo("docker", "", &protocol.SwarmInfo{}), SwarmClusters: clusters, Container: protocol.Container{
				ID: "c1", Labels: map[string]string{"com.docker.swarm.service.name": "shop_web", "com.docker.stack.namespace": "shop", "com.docker.swarm.node.id": "node-w1"},
			}},
			want: "swarm/cl-1/shop",
		},
		{
			name: "event attributes carry the node label when the container is gone",
			in: Input{HostID: "h1", HostInfo: nil, SwarmClusters: clusters, Container: protocol.Container{ID: "c1"},
				Attrs: map[string]string{"com.docker.swarm.service.name": "shop_web", "com.docker.stack.namespace": "shop", "com.docker.swarm.node.id": "node-w1"}},
			want: "swarm/cl-1/shop",
		},
		{
			name: "the host's own node id wins over a label",
			in: Input{HostID: "h1", HostInfo: hostInfo("docker", "", &protocol.SwarmInfo{NodeID: "node-zz"}), SwarmClusters: clusters, Container: protocol.Container{
				ID: "c1", Labels: map[string]string{"com.docker.swarm.service.name": "shop_web", "com.docker.stack.namespace": "shop", "com.docker.swarm.node.id": "node-w1"},
			}},
			want: "swarm/h1/shop",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.in).Key; got != tc.want {
				t.Fatalf("key = %q, want %q", got, tc.want)
			}
		})
	}
}
