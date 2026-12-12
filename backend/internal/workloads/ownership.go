// Package workloads derives who owns a container (Kubernetes pod, Swarm
// service, compose project, conman replica group, Podman pod) from the raw
// labels and pod facts an agent reports. It is pure: no I/O, no shared state.
package workloads

import "strings"

// Ownership kinds. Frontend mirrors these in frontend/src/types/host.ts.
const (
	KindKubelet      = "kubelet"
	KindSwarm        = "swarm"
	KindCompose      = "compose"
	KindReplicaGroup = "replica_group"
	KindPodmanPod    = "podman_pod"
	KindNone         = "none"
)

// Workload kinds reported in Ownership.WorkloadKind.
const (
	WorkloadDeployment  = "Deployment"
	WorkloadStatefulSet = "StatefulSet"
	WorkloadDaemonSet   = "DaemonSet"
	WorkloadJob         = "Job"
	WorkloadService     = "Service"
	WorkloadReplicaGrp  = WorkloadKindReplicaGroup
)

// Label keys the derivation reads.
const (
	labelK8sPodUID       = "io.kubernetes.pod.uid"
	labelK8sPodNamespace = "io.kubernetes.pod.namespace"
	labelK8sPodName      = "io.kubernetes.pod.name"
	labelPodTemplateHash = "pod-template-hash"
	labelControllerRev   = "controller-revision-hash"
	labelPodTemplateGen  = "pod-template-generation"
	labelStatefulPodName = "statefulset.kubernetes.io/pod-name"
	labelBatchJobName    = "batch.kubernetes.io/job-name"
	labelLegacyJobName   = "job-name"
	labelSwarmService    = "com.docker.swarm.service.name"
	labelSwarmStack      = "com.docker.stack.namespace"
	labelSwarmNodeID     = "com.docker.swarm.node.id"
	labelComposeProject  = "com.docker.compose.project"
	labelComposeService  = "com.docker.compose.service"
	labelReplicaGroup    = "io.conman.replicagroup"
	labelConmanNamespace = "io.conman.namespace"
)

// swarmServicesScope is the scope used for Swarm services that were not
// deployed as part of a stack.
const swarmServicesScope = "_services"

// Ownership is the server-derived owner of one container. JSON field names
// match the frontend ContainerOwnership type.
type Ownership struct {
	Kind         string `json:"kind"`
	Scope        string `json:"scope,omitempty"`
	Workload     string `json:"workload,omitempty"`
	WorkloadKind string `json:"workload_kind,omitempty"`
	Inferred     bool   `json:"inferred,omitempty"`
	Pod          string `json:"pod,omitempty"`
}

// DeriveOwnership classifies a container.
//
// containerLabels are the container's own labels. sandboxLabels are the labels
// of the pod sandbox the container joined (kubelet copies pod labels onto the
// sandbox only), or nil when there is none. podName is the Podman pod name or
// the pod name reported with the container, or "".
//
// Precedence: kubelet, swarm, replica group, compose, Podman pod. The first
// match wins; a Podman pod is only reported when nothing more specific claims
// the container.
func DeriveOwnership(containerLabels, sandboxLabels map[string]string, podName string) Ownership {
	if _, ok := containerLabels[labelK8sPodUID]; ok {
		return deriveKubelet(containerLabels, sandboxLabels, podName)
	}
	if _, ok := containerLabels[labelK8sPodNamespace]; ok {
		return deriveKubelet(containerLabels, sandboxLabels, podName)
	}
	if svc := containerLabels[labelSwarmService]; svc != "" {
		scope := containerLabels[labelSwarmStack]
		if scope == "" {
			scope = swarmServicesScope
		}
		return Ownership{Kind: KindSwarm, Scope: scope, Workload: svc, WorkloadKind: WorkloadService, Pod: podName}
	}
	if grp := containerLabels[labelReplicaGroup]; grp != "" {
		return Ownership{Kind: KindReplicaGroup, Scope: containerLabels[labelConmanNamespace], Workload: grp, WorkloadKind: WorkloadReplicaGrp, Pod: podName}
	}
	if project := containerLabels[labelComposeProject]; project != "" {
		return Ownership{Kind: KindCompose, Scope: project, Workload: containerLabels[labelComposeService], WorkloadKind: WorkloadService, Pod: podName}
	}
	if podName != "" {
		return Ownership{Kind: KindPodmanPod, Scope: podName, Pod: podName}
	}
	return Ownership{Kind: KindNone}
}

func deriveKubelet(containerLabels, sandboxLabels map[string]string, podName string) Ownership {
	pod := containerLabels[labelK8sPodName]
	if pod == "" {
		pod = podName
	}
	out := Ownership{
		Kind:  KindKubelet,
		Scope: containerLabels[labelK8sPodNamespace],
		Pod:   pod,
	}
	if sandboxLabels == nil {
		return out
	}
	if _, ok := sandboxLabels[labelStatefulPodName]; ok && hasKey(sandboxLabels, labelControllerRev) {
		out.Workload = trimOrdinal(sandboxLabels[labelStatefulPodName])
		out.WorkloadKind = WorkloadStatefulSet
		out.Inferred = true
		return out
	}
	if hasKey(sandboxLabels, labelControllerRev) && hasKey(sandboxLabels, labelPodTemplateGen) {
		out.Workload = trimSegments(pod, 1)
		out.WorkloadKind = WorkloadDaemonSet
		out.Inferred = true
		return out
	}
	if hasKey(sandboxLabels, labelPodTemplateHash) {
		out.Workload = trimSegments(pod, 2)
		out.WorkloadKind = WorkloadDeployment
		out.Inferred = true
		return out
	}
	if job := firstNonEmpty(sandboxLabels[labelBatchJobName], sandboxLabels[labelLegacyJobName]); job != "" {
		out.Workload = job
		out.WorkloadKind = WorkloadJob
		out.Inferred = true
		return out
	}
	return out
}

// trimSegments drops the last n dash-separated segments of a controller-made
// pod name: a Deployment pod ("api-7f9c6d8b5-x2k4q") loses two (hash and
// random suffix) to yield "api"; a DaemonSet pod ("agent-x2k4q") loses one.
// If trimming would leave nothing, the name is returned unchanged.
func trimSegments(pod string, n int) string {
	parts := strings.Split(pod, "-")
	if len(parts) <= n {
		return pod
	}
	return strings.Join(parts[:len(parts)-n], "-")
}

// trimOrdinal drops the trailing "-<ordinal>" of a StatefulSet pod name.
func trimOrdinal(pod string) string {
	i := strings.LastIndex(pod, "-")
	if i <= 0 {
		return pod
	}
	return pod[:i]
}

func hasKey(m map[string]string, key string) bool {
	_, ok := m[key]
	return ok
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
