package workloads

import (
	"sort"
	"time"

	"conman-backend/pkg/protocol"
)

// SwarmNodeClusters maps a Swarm node id to the id of the cluster it belongs to.
//
// A worker cannot read the cluster id from its own Docker daemon, but it does
// know its node id, and every manager reports the swarm's member list. Joining
// the two places a worker's containers in swarm/<clusterID>/<stack>, the same
// scope the managers' services use, instead of one scope per worker host.
//
// The mapping is built from what the managers last reported:
//
//   - Per cluster, only the member list of the freshest manager that reports one
//     is used. Managers of one cluster all see the same members, so an older
//     manager's list can only be staler: a node removed from the cluster drops
//     out as soon as a fresher manager reports without it. A manager that has
//     stopped reporting keeps its last list until another manager reports,
//     which keeps workers in their cluster through a manager outage instead of
//     moving every worker scope to a host key and back.
//   - A manager is authoritative about its own node, so a host that reports both
//     a node id and a cluster id always maps to that cluster, even before any
//     manager has listed it.
//   - If two clusters both claim a node id (possible only through a stale
//     report), the cluster whose manager reported most recently wins.
//
// Hosts that are not part of a swarm, and workers no manager lists, are absent
// from the result; callers fall back to the host id for those.
func SwarmNodeClusters(hosts []Host) map[string]string {
	type source struct {
		cluster string
		hostID  string
		last    time.Time
		nodes   []protocol.SwarmNode
	}
	freshest := make(map[string]source)
	for _, h := range hosts {
		sw := swarmInfoOf(h)
		if sw == nil || sw.ClusterID == "" || len(h.SwarmNodes) == 0 {
			continue
		}
		cur, seen := freshest[sw.ClusterID]
		newer := h.LastReport.After(cur.last) || (h.LastReport.Equal(cur.last) && h.ID < cur.hostID)
		if !seen || newer {
			freshest[sw.ClusterID] = source{cluster: sw.ClusterID, hostID: h.ID, last: h.LastReport, nodes: h.SwarmNodes}
		}
	}

	// Oldest report first, so a newer manager overwrites an older conflicting claim.
	ordered := make([]source, 0, len(freshest))
	for _, s := range freshest {
		ordered = append(ordered, s)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if !ordered[i].last.Equal(ordered[j].last) {
			return ordered[i].last.Before(ordered[j].last)
		}
		return ordered[i].cluster < ordered[j].cluster
	})

	out := make(map[string]string)
	for _, s := range ordered {
		for _, n := range s.nodes {
			if n.ID != "" {
				out[n.ID] = s.cluster
			}
		}
	}
	for _, h := range hosts {
		if sw := swarmInfoOf(h); sw != nil && sw.ClusterID != "" && sw.NodeID != "" {
			out[sw.NodeID] = sw.ClusterID
		}
	}
	return out
}

func swarmInfoOf(h Host) *protocol.SwarmInfo {
	if h.HostInfo == nil {
		return nil
	}
	return h.HostInfo.Swarm
}
