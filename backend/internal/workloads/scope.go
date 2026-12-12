package workloads

import (
	"fmt"

	"conman-backend/pkg/protocol"
)

// Scope kinds, the first path segment of every scope key.
const (
	KindK8s        = "k8s"
	KindConman     = "conman"
	KindPodman     = "podman"
	KindContainerd = "containerd"
	KindStandalone = "standalone"
)

// Input is everything Classify needs about one container. Attrs carries the
// labels from a runtime event when the container itself is already gone; they
// are merged under the container's own labels, which win.
//
// SwarmClusters maps Swarm node ids to cluster ids (see SwarmNodeClusters). It
// is optional: without it a worker's swarm containers are placed under the host.
type Input struct {
	HostID        string
	HostName      string
	RuntimeType   string
	HostInfo      *protocol.HostInfo
	Container     protocol.Container
	Sandbox       map[string]string
	Attrs         map[string]string
	SwarmClusters map[string]string
}

// Label keys that Classify reads beyond those DeriveOwnership already uses.
const (
	labelK8sPodUIDKey  = "io.kubernetes.pod.uid"
	labelK8sPodNSKey   = "io.kubernetes.pod.namespace"
	labelDockerSandbox = "io.kubernetes.docker.type"
	labelCRIKind       = "io.cri-containerd.kind"
	labelCRIType       = "io.kubernetes.cri.container-type"
	labelK8sCtrName    = "io.kubernetes.container.name"
)

// Classify assigns a container to exactly one primary scope, using the first
// match in this order (plan section B):
//
//  1. k8s/<cluster>/<namespace>     kubelet pod labels
//  2. swarm/<clusterID>/<stack>     swarm service label (stack or _services)
//  3. conman/<namespace>            io.conman.replicagroup
//  4. podman/<host>/<pod>           Podman pod name
//  5. compose/<host>/<project>      compose project label
//  6. containerd/<host>/<ns>        containerd runtime, non-default namespace
//  7. standalone/<host>             everything else
//
// Sandboxes and pause/infra containers are reported with Hidden set and no
// scope. Compose inside swarm stays compose (swarm needs its service label).
func Classify(in Input) Placement {
	labels := mergeLabels(in.Attrs, in.Container.Labels)
	c := in.Container

	if isSandboxOrInfra(labels, c) {
		return Placement{Hidden: true}
	}
	owner := DeriveOwnership(labels, in.Sandbox, c.PodName)

	switch {
	case hasAny(labels, labelK8sPodUIDKey, labelK8sPodNSKey):
		ns := labels[labelK8sPodNSKey]
		if ns == "" {
			ns = defaultNamespace
		}
		cluster := ClusterName(in.HostInfo)
		return placement(KindK8s, cluster, ns, owner)

	case labels[labelSwarmService] != "":
		stack := labels[labelSwarmStack]
		if stack == "" {
			stack = swarmServicesScope
		}
		return placement(KindSwarm, swarmCluster(in, labels), stack, owner)

	case labels[labelReplicaGroup] != "":
		ns := labels[labelConmanNamespace]
		if ns == "" {
			ns = defaultNamespace
		}
		return placement(KindConman, "", ns, owner)

	case c.PodName != "":
		return placement(KindPodman, in.HostID, c.PodName, owner)

	case labels[labelComposeProject] != "":
		return placement(KindCompose, in.HostID, labels[labelComposeProject], owner)

	case isContainerd(in) && c.Namespace != "" && c.Namespace != containerdNamespace:
		return placement(KindContainerd, in.HostID, c.Namespace, owner)
	}
	return placement(KindStandalone, in.HostID, in.HostName, owner)
}

// swarmCluster is the cluster segment of a swarm scope, the first of these that
// is known:
//
//  1. the cluster id the host's own agent reported (managers only);
//  2. the cluster a manager's node list places the host's node in (workers);
//  3. the host id, so containers of a worker no manager has reported stay
//     together under that host rather than being dropped.
//
// The node id is the host's own (HostInfo.Swarm.NodeID). When the host reports
// none, the com.docker.swarm.node.id label Swarm puts on every task container
// names the node that ran it, which is the same fact for a live container and
// for an event whose container is gone.
func swarmCluster(in Input, labels map[string]string) string {
	nodeID := labels[labelSwarmNodeID]
	if in.HostInfo != nil && in.HostInfo.Swarm != nil {
		if in.HostInfo.Swarm.ClusterID != "" {
			return in.HostInfo.Swarm.ClusterID
		}
		if in.HostInfo.Swarm.NodeID != "" {
			nodeID = in.HostInfo.Swarm.NodeID
		}
	}
	if nodeID != "" {
		if cluster := in.SwarmClusters[nodeID]; cluster != "" {
			return cluster
		}
	}
	return in.HostID
}

// SwarmScopeKey is the scope key of a Swarm service: swarm/<clusterID>/<stack>,
// or swarm/<clusterID>/_services for a service outside any stack. The cluster
// id is the exact string the manager reported; the dashboard matches on it.
func SwarmScopeKey(clusterID, stack string) string {
	if stack == "" {
		stack = swarmServicesScope
	}
	return fmt.Sprintf("%s/%s/%s", KindSwarm, clusterID, stack)
}

// placement builds the key for kinds whose key has a cluster-or-host segment.
// Conman scopes are global, so their cluster is empty and the key has no
// middle segment.
func placement(kind, cluster, name string, owner Ownership) Placement {
	var key string
	switch kind {
	case KindConman:
		key = fmt.Sprintf("%s/%s", kind, name)
	case KindStandalone:
		key = fmt.Sprintf("%s/%s", kind, cluster) // cluster carries the host id here
	default:
		key = fmt.Sprintf("%s/%s/%s", kind, cluster, name)
	}
	return Placement{Key: key, Kind: kind, Cluster: clusterField(kind, cluster), Name: name, Owner: owner}
}

// clusterField is the Cluster column of a summary: the k8s cluster name or the
// swarm cluster id. Other kinds have no cluster.
func clusterField(kind, cluster string) string {
	switch kind {
	case KindK8s, KindSwarm:
		return cluster
	}
	return ""
}

// ClusterName is the cluster segment for Kubernetes scopes: the agent's
// CLUSTER_NAME, or "default" when unset. Two clusters that both leave it unset
// share scope keys; that is documented, not something the server can tell apart.
func ClusterName(hi *protocol.HostInfo) string {
	if hi != nil && hi.ClusterName != "" {
		return hi.ClusterName
	}
	return defaultCluster
}

func isContainerd(in Input) bool {
	if in.HostInfo != nil && in.HostInfo.RuntimeType != "" {
		return in.HostInfo.RuntimeType == "containerd"
	}
	return in.RuntimeType == "containerd"
}

func mergeLabels(attrs, labels map[string]string) map[string]string {
	if len(attrs) == 0 {
		return labels
	}
	out := make(map[string]string, len(attrs)+len(labels))
	for k, v := range attrs {
		out[k] = v
	}
	for k, v := range labels {
		out[k] = v
	}
	return out
}

func hasAny(m map[string]string, keys ...string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

// isSandboxOrInfra reports containers that are plumbing rather than workloads:
// CRI pod sandboxes (containerd and cri-dockerd), kubelet pause containers and
// Podman pod infra containers.
func isSandboxOrInfra(labels map[string]string, c protocol.Container) bool {
	if labels[labelDockerSandbox] == "podsandbox" {
		return true
	}
	if labels[labelCRIKind] == "sandbox" || labels[labelCRIType] == "sandbox" {
		return true
	}
	if labels[labelK8sCtrName] == "POD" {
		return true
	}
	return c.PodName != "" && c.Name == c.PodName+"-infra"
}

// SandboxLabels returns the labels of the pod sandbox a container joined, or
// nil. Containers join on pod id, or on io.kubernetes.pod.uid.
func SandboxLabels(pods []protocol.Pod, c protocol.Container) map[string]string {
	if p := findSandbox(pods, c); p != nil {
		if p.Labels == nil {
			return map[string]string{}
		}
		return p.Labels
	}
	return nil
}

func findSandbox(pods []protocol.Pod, c protocol.Container) *protocol.Pod {
	uid := c.Labels[labelK8sPodUIDKey]
	for i := range pods {
		p := &pods[i]
		if (c.PodID != "" && p.ID == c.PodID) || (uid != "" && p.UID == uid) {
			return p
		}
	}
	return nil
}
