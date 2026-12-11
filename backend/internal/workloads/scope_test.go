package workloads

import (
	"strings"
	"testing"

	"conman-backend/pkg/protocol"
)

func hostInfo(runtime, cluster string, swarm *protocol.SwarmInfo) *protocol.HostInfo {
	return &protocol.HostInfo{RuntimeType: runtime, ClusterName: cluster, Swarm: swarm}
}

func TestClassifyScopeKeys(t *testing.T) {
	tests := []struct {
		name     string
		in       Input
		wantKey  string
		wantKind string
		wantName string
		wantHide bool
	}{
		{
			name: "kubelet pod uses cluster name and namespace",
			in: Input{HostID: "h1", HostInfo: hostInfo("containerd", "prod", nil), Container: protocol.Container{
				ID: "c1", Labels: map[string]string{"io.kubernetes.pod.namespace": "payments", "io.kubernetes.pod.uid": "u1", "io.kubernetes.pod.name": "api-7f9c6d8b5-x2k4q"},
			}},
			wantKey: "k8s/prod/payments", wantKind: KindK8s, wantName: "payments",
		},
		{
			name: "kubelet pod without cluster name falls back to default",
			in: Input{HostID: "h1", HostInfo: hostInfo("containerd", "", nil), Container: protocol.Container{
				ID: "c1", Labels: map[string]string{"io.kubernetes.pod.namespace": "payments", "io.kubernetes.pod.uid": "u1"},
			}},
			wantKey: "k8s/default/payments", wantKind: KindK8s, wantName: "payments",
		},
		{
			name: "two k3s clusters both in namespace default stay apart",
			in: Input{HostID: "h2", HostInfo: hostInfo("containerd", "edge-b", nil), Container: protocol.Container{
				ID: "c1", Labels: map[string]string{"io.kubernetes.pod.namespace": "default", "io.kubernetes.pod.uid": "u1"},
			}},
			wantKey: "k8s/edge-b/default", wantKind: KindK8s, wantName: "default",
		},
		{
			name: "compose project inside a swarm node is compose, not swarm",
			in: Input{HostID: "h1", HostInfo: hostInfo("docker", "", &protocol.SwarmInfo{ClusterID: "swarm-1", IsManager: true}), Container: protocol.Container{
				ID: "c1", Labels: map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.service": "web"},
			}},
			wantKey: "compose/h1/shop", wantKind: KindCompose, wantName: "shop",
		},
		{
			name: "swarm service in a stack",
			in: Input{HostID: "h1", HostInfo: hostInfo("docker", "", &protocol.SwarmInfo{ClusterID: "swarm-1"}), Container: protocol.Container{
				ID: "c1", Labels: map[string]string{"com.docker.swarm.service.name": "web_app", "com.docker.stack.namespace": "shop"},
			}},
			wantKey: "swarm/swarm-1/shop", wantKind: KindSwarm, wantName: "shop",
		},
		{
			name: "swarm service outside any stack",
			in: Input{HostID: "h1", HostInfo: hostInfo("docker", "", &protocol.SwarmInfo{ClusterID: "swarm-1"}), Container: protocol.Container{
				ID: "c1", Labels: map[string]string{"com.docker.swarm.service.name": "redis"},
			}},
			wantKey: "swarm/swarm-1/_services", wantKind: KindSwarm, wantName: "_services",
		},
		{
			name: "conman replica group is global per namespace",
			in: Input{HostID: "h9", HostInfo: hostInfo("docker", "", nil), Container: protocol.Container{
				ID: "c1", Labels: map[string]string{"io.conman.replicagroup": "worker", "io.conman.namespace": "batch"},
			}},
			wantKey: "conman/batch", wantKind: KindConman, wantName: "batch",
		},
		{
			name: "podman pod",
			in: Input{HostID: "h3", RuntimeType: "podman", HostInfo: hostInfo("podman", "", nil), Container: protocol.Container{
				ID: "c1", Name: "web", PodName: "frontpod",
			}},
			wantKey: "podman/h3/frontpod", wantKind: KindPodman, wantName: "frontpod",
		},
		{
			name: "podman infra container is hidden",
			in: Input{HostID: "h3", HostInfo: hostInfo("podman", "", nil), Container: protocol.Container{
				ID: "c0", Name: "frontpod-infra", PodName: "frontpod",
			}},
			wantHide: true,
		},
		{
			name: "cri-dockerd sandbox is hidden",
			in: Input{HostID: "h4", HostInfo: hostInfo("docker", "", nil), Container: protocol.Container{
				ID: "s1", Labels: map[string]string{"io.kubernetes.docker.type": "podsandbox", "io.kubernetes.pod.namespace": "default"},
			}},
			wantHide: true,
		},
		{
			name: "containerd CRI sandbox is hidden",
			in: Input{HostID: "h4", HostInfo: hostInfo("containerd", "", nil), Container: protocol.Container{
				ID: "s1", Labels: map[string]string{"io.cri-containerd.kind": "sandbox"},
			}},
			wantHide: true,
		},
		{
			name: "kubelet pause container is hidden",
			in: Input{HostID: "h4", HostInfo: hostInfo("containerd", "", nil), Container: protocol.Container{
				ID: "p1", Labels: map[string]string{"io.kubernetes.container.name": "POD", "io.kubernetes.pod.namespace": "default", "io.kubernetes.pod.uid": "u"},
			}},
			wantHide: true,
		},
		{
			name: "docker container on a host that also runs k3s is standalone",
			in: Input{HostID: "h5", HostName: "box", HostInfo: hostInfo("docker", "", nil), Container: protocol.Container{
				ID: "c1", Name: "nginx", Namespace: "",
			}},
			wantKey: "standalone/h5", wantKind: KindStandalone, wantName: "box",
		},
		{
			name: "containerd non-default namespace",
			in: Input{HostID: "h6", HostInfo: hostInfo("containerd", "", nil), Container: protocol.Container{
				ID: "c1", Namespace: "moby",
			}},
			wantKey: "containerd/h6/moby", wantKind: KindContainerd, wantName: "moby",
		},
		{
			name: "containerd default namespace is standalone",
			in: Input{HostID: "h6", HostName: "node6", HostInfo: hostInfo("containerd", "", nil), Container: protocol.Container{
				ID: "c1", Namespace: "default",
			}},
			wantKey: "standalone/h6", wantKind: KindStandalone, wantName: "node6",
		},
		{
			name: "podman container with a libpod namespace field stays out of containerd scope",
			in: Input{HostID: "h7", HostName: "pm", HostInfo: hostInfo("podman", "", nil), Container: protocol.Container{
				ID: "c1", Namespace: "libpod",
			}},
			wantKey: "standalone/h7", wantKind: KindStandalone, wantName: "pm",
		},
		{
			name: "event attributes name a container that is already gone",
			in: Input{HostID: "h1", HostInfo: hostInfo("docker", "", nil), Container: protocol.Container{ID: "gone"},
				Attrs: map[string]string{"com.docker.compose.project": "shop"}},
			wantKey: "compose/h1/shop", wantKind: KindCompose, wantName: "shop",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.in)
			if got.Hidden != tt.wantHide {
				t.Fatalf("Hidden = %v, want %v (placement %+v)", got.Hidden, tt.wantHide, got)
			}
			if tt.wantHide {
				return
			}
			if got.Key != tt.wantKey {
				t.Errorf("Key = %q, want %q", got.Key, tt.wantKey)
			}
			if got.Kind != tt.wantKind {
				t.Errorf("Kind = %q, want %q", got.Kind, tt.wantKind)
			}
			if got.Name != tt.wantName {
				t.Errorf("Name = %q, want %q", got.Name, tt.wantName)
			}
		})
	}
}

func TestClassifyClusterFieldOnlyForK8sAndSwarm(t *testing.T) {
	k8s := Classify(Input{HostInfo: hostInfo("containerd", "prod", nil), Container: protocol.Container{
		Labels: map[string]string{"io.kubernetes.pod.namespace": "ns"}}})
	if k8s.Cluster != "prod" {
		t.Errorf("k8s cluster = %q, want prod", k8s.Cluster)
	}
	compose := Classify(Input{HostID: "h", Container: protocol.Container{
		Labels: map[string]string{"com.docker.compose.project": "p"}}})
	if compose.Cluster != "" {
		t.Errorf("compose cluster = %q, want empty", compose.Cluster)
	}
}

func TestSandboxLabelsJoinOnPodIDOrUID(t *testing.T) {
	pods := []protocol.Pod{{ID: "sb1", UID: "u1", Labels: map[string]string{"pod-template-hash": "x"}}}
	if SandboxLabels(pods, protocol.Container{PodID: "sb1"}) == nil {
		t.Error("expected join on pod id")
	}
	if SandboxLabels(pods, protocol.Container{Labels: map[string]string{"io.kubernetes.pod.uid": "u1"}}) == nil {
		t.Error("expected join on pod uid")
	}
	if SandboxLabels(pods, protocol.Container{PodID: "other"}) != nil {
		t.Error("unrelated container must not join a sandbox")
	}
}

func TestKubectlHints(t *testing.T) {
	hasCommand := func(hints []Hint, want string) bool {
		for _, h := range hints {
			if h.Command == want {
				return true
			}
		}
		return false
	}

	t.Run("deployment workload gets rollout and scale", func(t *testing.T) {
		hints := KubectlHints("k8s/prod/payments", "api-7f9c6d8b5-x2k4q", "api", WorkloadDeployment)
		for _, want := range []string{
			"kubectl rollout restart deployment/api -n payments",
			"kubectl delete pod api-7f9c6d8b5-x2k4q -n payments",
			"kubectl get events -n payments --sort-by=.lastTimestamp",
		} {
			if !hasCommand(hints, want) {
				t.Errorf("missing hint %q in %+v", want, hints)
			}
		}
	})
	t.Run("daemonset has no scale hint", func(t *testing.T) {
		hints := KubectlHints("k8s/prod/ops", "", "agent", WorkloadDaemonSet)
		for _, h := range hints {
			if h.Label == "Scale replicas" {
				t.Errorf("daemonset should not offer scale: %+v", h)
			}
		}
	})
	t.Run("non kubernetes scope gets no hints", func(t *testing.T) {
		if hints := KubectlHints("compose/h1/shop", "p", "web", ""); len(hints) != 0 {
			t.Errorf("expected none, got %+v", hints)
		}
	})
	t.Run("hostile names are dropped, not quoted", func(t *testing.T) {
		hints := KubectlHints("k8s/prod/payments", "x; rm -rf /", "a b", WorkloadDeployment)
		for _, h := range hints {
			if strings.ContainsAny(h.Command, ";") || strings.Contains(h.Command, "rm -rf") {
				t.Errorf("unsafe command leaked: %+v", h)
			}
		}
	})
}
