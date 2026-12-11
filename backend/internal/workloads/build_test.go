package workloads

import (
	"testing"
	"time"

	"conman-backend/pkg/protocol"
)

var now = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

func fixtureFleet() Fleet {
	k8sLabels := func(pod, uid string) map[string]string {
		return map[string]string{
			"io.kubernetes.pod.namespace": "payments",
			"io.kubernetes.pod.uid":       uid,
			"io.kubernetes.pod.name":      pod,
		}
	}
	return Fleet{AsOf: now, Hosts: []Host{
		{
			ID: "h1", Name: "node-a", RuntimeType: "containerd", LastReport: now.Add(-30 * time.Second),
			HostInfo: &protocol.HostInfo{RuntimeType: "containerd", ClusterName: "prod"},
			Containers: []protocol.Container{
				// Deployment pod: sandbox carries pod-template-hash.
				{ID: "app1", Name: "app", State: "running", Image: "api:1", RestartCount: 4, Labels: k8sLabels("api-7f9c6d8b5-x2k4q", "u1")},
				// pause container is hidden.
				{ID: "pause1", Name: "POD", State: "running", Labels: map[string]string{"io.kubernetes.container.name": "POD", "io.kubernetes.pod.namespace": "payments", "io.kubernetes.pod.uid": "u1"}},
				// Second pod of the same deployment on the same host.
				{ID: "app2", Name: "app", State: "exited", Image: "api:1", RestartCount: 0, Labels: k8sLabels("api-7f9c6d8b5-zz9lm", "u2")},
			},
			Pods: []protocol.Pod{
				{ID: "sb1", UID: "u1", Namespace: "payments", State: "SANDBOX_READY", Kind: "cri", Labels: map[string]string{"pod-template-hash": "7f9c6d8b5"}},
				{ID: "sb2", UID: "u2", Namespace: "payments", State: "SANDBOX_NOTREADY", Kind: "cri", Labels: map[string]string{"pod-template-hash": "7f9c6d8b5"}},
			},
		},
		{
			ID: "h2", Name: "box", RuntimeType: "docker", LastReport: now.Add(-10 * time.Minute),
			HostInfo: &protocol.HostInfo{RuntimeType: "docker"},
			Containers: []protocol.Container{
				{ID: "web1", Name: "web_1", State: "running", Labels: map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.service": "web"}},
				{ID: "web2", Name: "web_2", State: "running", Labels: map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.service": "web"}},
				{ID: "solo", Name: "solo", State: "running"},
			},
		},
	}}
}

func findScope(t *testing.T, scopes []ScopeDetail, key string) ScopeDetail {
	t.Helper()
	for _, s := range scopes {
		if s.Scope.Key == key {
			return s
		}
	}
	t.Fatalf("scope %q not found in %+v", key, scopes)
	return ScopeDetail{}
}

func TestBuildGroupsPodsAndWorkloads(t *testing.T) {
	scopes := Build(fixtureFleet(), nil, nil, now)
	k8s := findScope(t, scopes, "k8s/prod/payments")

	if k8s.Scope.Kind != KindK8s || k8s.Scope.Cluster != "prod" || k8s.Scope.Name != "payments" {
		t.Errorf("summary = %+v", k8s.Scope)
	}
	if k8s.Scope.Containers.Total != 2 || k8s.Scope.Containers.Running != 1 {
		t.Errorf("containers = %+v, want total 2 running 1 (pause hidden)", k8s.Scope.Containers)
	}
	if k8s.Scope.Pods != 2 || k8s.Scope.Workloads != 1 {
		t.Errorf("pods=%d workloads=%d, want 2 and 1", k8s.Scope.Pods, k8s.Scope.Workloads)
	}
	if len(k8s.Workloads) != 1 {
		t.Fatalf("workloads = %+v", k8s.Workloads)
	}
	wl := k8s.Workloads[0]
	if wl.Name != "api" || wl.Kind != WorkloadDeployment || !wl.Inferred || wl.OwnerKind != KindKubelet {
		t.Errorf("workload = %+v", wl)
	}
	if wl.Running != 1 || len(wl.Containers) != 0 || len(wl.Pods) != 2 {
		t.Errorf("pod-based workload should list pods, not containers: %+v", wl)
	}
	if wl.Desired != nil {
		t.Errorf("desired should be null in P3a, got %v", *wl.Desired)
	}
	for _, p := range wl.Pods {
		if p.Labels["pod-template-hash"] != "7f9c6d8b5" {
			t.Errorf("pod %s labels = %v, want sandbox labels", p.Name, p.Labels)
		}
		if len(p.Containers) != 1 {
			t.Errorf("pod %s has %d containers, want 1 (pause hidden)", p.Name, len(p.Containers))
		}
		if p.Containers[0].Ownership.Workload != "api" || p.Containers[0].Ownership.Kind != KindKubelet {
			t.Errorf("container ownership = %+v", p.Containers[0].Ownership)
		}
	}
	// Pod state comes from the sandbox the agent reported.
	states := map[string]string{}
	for _, p := range wl.Pods {
		states[p.Name] = p.State
	}
	if states["api-7f9c6d8b5-x2k4q"] != "SANDBOX_READY" || states["api-7f9c6d8b5-zz9lm"] != "SANDBOX_NOTREADY" {
		t.Errorf("pod states = %v", states)
	}

	compose := findScope(t, scopes, "compose/h2/shop")
	if compose.Scope.Containers.Total != 2 || compose.Scope.Workloads != 1 {
		t.Errorf("compose scope = %+v", compose.Scope)
	}
	if compose.Workloads[0].Name != "web" || compose.Workloads[0].Kind != WorkloadService || len(compose.Workloads[0].Containers) != 2 {
		t.Errorf("compose workload = %+v", compose.Workloads[0])
	}

	standalone := findScope(t, scopes, "standalone/h2")
	if standalone.Scope.Name != "box" || standalone.Workloads[0].Kind != "Container" || standalone.Workloads[0].Name != "solo" {
		t.Errorf("standalone = %+v", standalone)
	}
}

func TestBuildFreshnessFollowsReportAge(t *testing.T) {
	scopes := Build(fixtureFleet(), nil, nil, now)
	if !findScope(t, scopes, "k8s/prod/payments").Scope.Fresh {
		t.Error("k8s scope reported 30s ago should be fresh")
	}
	if findScope(t, scopes, "compose/h2/shop").Scope.Fresh {
		t.Error("scope on a host silent for 10 minutes should not be fresh")
	}
}

func TestBuildHealthRollupFromEventsAndRestartCounts(t *testing.T) {
	facts := []Fact{
		// Runtime restarts and an OOM for the web containers in the compose scope.
		{AgentID: "h2", ContainerID: "web1", ScopeKey: "compose/h2/shop", Action: "restart", Source: "runtime", TS: now.Add(-20 * time.Minute)},
		{AgentID: "h2", ContainerID: "web1", ScopeKey: "compose/h2/shop", Action: "oom", Source: "runtime", TS: now.Add(-5 * time.Minute)},
		// Old event outside the hour must not count.
		{AgentID: "h2", ContainerID: "web2", ScopeKey: "compose/h2/shop", Action: "restart", Source: "runtime", TS: now.Add(-3 * time.Hour)},
		// Three dies within 10 minutes make a CrashLoop for app1.
		{AgentID: "h1", ContainerID: "app1", ScopeKey: "k8s/prod/payments", Action: "die", Source: "runtime", TS: now.Add(-1 * time.Minute)},
		{AgentID: "h1", ContainerID: "app1", ScopeKey: "k8s/prod/payments", Action: "die", Source: "runtime", TS: now.Add(-4 * time.Minute)},
		{AgentID: "h1", ContainerID: "app1", ScopeKey: "k8s/prod/payments", Action: "die", Source: "runtime", TS: now.Add(-9 * time.Minute)},
		// Report-derived restarts for app1: 2 runtime restarts recorded, but the
		// report saw 3 increases. The larger count wins, not the sum.
		{AgentID: "h1", ContainerID: "app1", ScopeKey: "k8s/prod/payments", Action: "restart", Source: "runtime", TS: now.Add(-50 * time.Minute)},
		{AgentID: "h1", ContainerID: "app1", ScopeKey: "k8s/prod/payments", Action: "restart", Source: "runtime", TS: now.Add(-40 * time.Minute)},
		{AgentID: "h1", ContainerID: "app1", ScopeKey: "k8s/prod/payments", Action: "restart", Source: "report", TS: now.Add(-50 * time.Minute)},
		{AgentID: "h1", ContainerID: "app1", ScopeKey: "k8s/prod/payments", Action: "restart", Source: "report", TS: now.Add(-40 * time.Minute)},
		{AgentID: "h1", ContainerID: "app1", ScopeKey: "k8s/prod/payments", Action: "restart", Source: "report", TS: now.Add(-30 * time.Minute)},
	}
	last := map[string]time.Time{"compose/h2/shop": now.Add(-5 * time.Minute)}
	scopes := Build(fixtureFleet(), facts, last, now)

	k8s := findScope(t, scopes, "k8s/prod/payments")
	if !k8s.Scope.CrashLoop {
		t.Error("three dies in 10 minutes should be a CrashLoop")
	}
	if k8s.Scope.RestartsLastHour != 3 {
		t.Errorf("restarts_1h = %d, want 3 (max of runtime 2 and report 3)", k8s.Scope.RestartsLastHour)
	}
	var app1 *ContainerView
	for _, p := range k8s.Workloads[0].Pods {
		for i := range p.Containers {
			if p.Containers[i].ID == "app1" {
				app1 = &p.Containers[i]
			}
		}
	}
	if app1 == nil || !app1.CrashLoop {
		t.Errorf("app1 container should be marked crashloop: %+v", app1)
	}

	compose := findScope(t, scopes, "compose/h2/shop")
	if compose.Scope.RestartsLastHour != 1 || compose.Scope.OOMsLastHour != 1 {
		t.Errorf("compose restarts=%d ooms=%d, want 1 and 1", compose.Scope.RestartsLastHour, compose.Scope.OOMsLastHour)
	}
	if compose.Scope.CrashLoop {
		t.Error("compose scope should not be a crashloop")
	}
	if compose.Scope.LastEventAt == nil || !compose.Scope.LastEventAt.Equal(now.Add(-5*time.Minute)) {
		t.Errorf("last_event_at = %v", compose.Scope.LastEventAt)
	}
	if k8s.Scope.LastEventAt != nil {
		t.Error("scope with no lastEvent entry should have null last_event_at")
	}
}

func TestBuildDoesNotCountPlumbingAsWorkload(t *testing.T) {
	fleet := Fleet{Hosts: []Host{{ID: "h", LastReport: now, Containers: []protocol.Container{
		{ID: "s", Labels: map[string]string{"io.kubernetes.docker.type": "podsandbox"}},
	}}}}
	if scopes := Build(fleet, nil, nil, now); len(scopes) != 0 {
		t.Errorf("sandbox-only host should produce no scopes, got %+v", scopes)
	}
}

func TestBuildIsSortedByKey(t *testing.T) {
	scopes := Build(fixtureFleet(), nil, nil, now)
	for i := 1; i < len(scopes); i++ {
		if scopes[i-1].Scope.Key > scopes[i].Scope.Key {
			t.Fatalf("scopes not sorted: %q before %q", scopes[i-1].Scope.Key, scopes[i].Scope.Key)
		}
	}
}
