package workloads

import "testing"

func TestDeriveOwnership(t *testing.T) {
	deploySandbox := map[string]string{"pod-template-hash": "7f9c6d8b5", "app": "api"}
	statefulSandbox := map[string]string{
		"controller-revision-hash":           "web-6d4f8",
		"statefulset.kubernetes.io/pod-name": "web-0",
	}
	daemonSandbox := map[string]string{"controller-revision-hash": "agent-5b7c", "pod-template-generation": "3"}
	jobSandbox := map[string]string{"batch.kubernetes.io/job-name": "backup-29000000"}

	kube := map[string]string{
		"io.kubernetes.pod.uid":       "uid-1",
		"io.kubernetes.pod.namespace": "payments",
		"io.kubernetes.pod.name":      "api-7f9c6d8b5-x2k4q",
	}

	tests := []struct {
		name      string
		container map[string]string
		sandbox   map[string]string
		podName   string
		want      Ownership
	}{
		{
			name:      "bare kubelet pod without sandbox labels",
			container: kube,
			want:      Ownership{Kind: KindKubelet, Scope: "payments", Pod: "api-7f9c6d8b5-x2k4q"},
		},
		{
			name:      "kubelet deployment infers name by dropping two segments",
			container: kube,
			sandbox:   deploySandbox,
			want: Ownership{Kind: KindKubelet, Scope: "payments", Pod: "api-7f9c6d8b5-x2k4q",
				Workload: "api", WorkloadKind: WorkloadDeployment, Inferred: true},
		},
		{
			name: "kubelet statefulset strips ordinal",
			container: map[string]string{
				"io.kubernetes.pod.uid": "uid-2", "io.kubernetes.pod.namespace": "data",
				"io.kubernetes.pod.name": "web-0",
			},
			sandbox: statefulSandbox,
			want: Ownership{Kind: KindKubelet, Scope: "data", Pod: "web-0",
				Workload: "web", WorkloadKind: WorkloadStatefulSet, Inferred: true},
		},
		{
			name: "kubelet daemonset drops one segment",
			container: map[string]string{
				"io.kubernetes.pod.namespace": "monitoring", "io.kubernetes.pod.name": "node-exporter-x2k4q",
			},
			sandbox: daemonSandbox,
			want: Ownership{Kind: KindKubelet, Scope: "monitoring", Pod: "node-exporter-x2k4q",
				Workload: "node-exporter", WorkloadKind: WorkloadDaemonSet, Inferred: true},
		},
		{
			name:      "kubelet job",
			container: kube,
			sandbox:   jobSandbox,
			want: Ownership{Kind: KindKubelet, Scope: "payments", Pod: "api-7f9c6d8b5-x2k4q",
				Workload: "backup-29000000", WorkloadKind: WorkloadJob, Inferred: true},
		},
		{
			name:      "kubelet uses pod name from sandbox fallback when label absent",
			container: map[string]string{"io.kubernetes.pod.uid": "uid-3"},
			podName:   "solo",
			want:      Ownership{Kind: KindKubelet, Pod: "solo"},
		},
		{
			name: "swarm service in a stack",
			container: map[string]string{
				"com.docker.swarm.service.name": "shop_web", "com.docker.stack.namespace": "shop",
			},
			want: Ownership{Kind: KindSwarm, Scope: "shop", Workload: "shop_web", WorkloadKind: WorkloadService},
		},
		{
			name:      "swarm service without stack uses _services scope",
			container: map[string]string{"com.docker.swarm.service.name": "redis"},
			want:      Ownership{Kind: KindSwarm, Scope: "_services", Workload: "redis", WorkloadKind: WorkloadService},
		},
		{
			name: "replica group",
			container: map[string]string{
				"io.conman.replicagroup": "workers", "io.conman.namespace": "jobs",
			},
			want: Ownership{Kind: KindReplicaGroup, Scope: "jobs", Workload: "workers", WorkloadKind: WorkloadReplicaGrp},
		},
		{
			name: "compose project and service",
			container: map[string]string{
				"com.docker.compose.project": "blog", "com.docker.compose.service": "db",
			},
			want: Ownership{Kind: KindCompose, Scope: "blog", Workload: "db", WorkloadKind: WorkloadService},
		},
		{
			name: "compose wins over podman pod",
			container: map[string]string{
				"com.docker.compose.project": "blog", "com.docker.compose.service": "db",
			},
			podName: "mypod",
			want:    Ownership{Kind: KindCompose, Scope: "blog", Workload: "db", WorkloadKind: WorkloadService, Pod: "mypod"},
		},
		{
			name:      "podman pod alone",
			container: map[string]string{"app": "x"},
			podName:   "mypod",
			want:      Ownership{Kind: KindPodmanPod, Scope: "mypod", Pod: "mypod"},
		},
		{
			name:      "standalone container",
			container: map[string]string{"maintainer": "me"},
			want:      Ownership{Kind: KindNone},
		},
		{
			name:      "nil labels are standalone",
			container: nil,
			want:      Ownership{Kind: KindNone},
		},
		{
			name:      "kubelet wins over swarm labels",
			container: map[string]string{"io.kubernetes.pod.namespace": "ns", "com.docker.swarm.service.name": "svc"},
			want:      Ownership{Kind: KindKubelet, Scope: "ns"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DeriveOwnership(tt.container, tt.sandbox, tt.podName)
			if got != tt.want {
				t.Errorf("DeriveOwnership() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
