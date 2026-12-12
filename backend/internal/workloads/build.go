package workloads

import (
	"sort"
	"time"

	"conman-backend/pkg/protocol"
)

// ctrStats is the event-derived health of one container, keyed by host and
// container id. Restarts come from two sources, runtime "restart" events and
// report-derived RestartCount increases (source "report"). Both can describe
// the same restart, so the rollup takes the larger of the two rather than the
// sum. That keeps the count right when either source loses events.
type ctrStats struct {
	scope      string
	rtRestarts int
	rpRestarts int
	ooms       int
	dies10     int
}

func (s *ctrStats) restarts() int {
	if s.rtRestarts > s.rpRestarts {
		return s.rtRestarts
	}
	return s.rpRestarts
}

func tallyFacts(facts []Fact, now time.Time) map[string]*ctrStats {
	out := make(map[string]*ctrStats)
	hourAgo := now.Add(-RestartWindow)
	crashAgo := now.Add(-CrashLoopWindow)
	for _, f := range facts {
		if f.TS.Before(hourAgo) || f.ScopeKey == "" {
			continue
		}
		key := f.AgentID + "/" + f.ContainerID
		st := out[key]
		if st == nil {
			st = &ctrStats{scope: f.ScopeKey}
			out[key] = st
		}
		switch f.Action {
		case "restart":
			if f.Source == "report" {
				st.rpRestarts++
			} else {
				st.rtRestarts++
			}
		case "oom", "oom_killed":
			st.ooms++
		case "die":
			if !f.TS.Before(crashAgo) {
				st.dies10++
			}
		}
	}
	return out
}

// scopeAcc accumulates one scope while Build walks the fleet.
type scopeAcc struct {
	summary   ScopeSummary
	hosts     map[string]HostRef
	allFresh  bool
	workloads map[string]*wlAcc
	pods      map[string]bool
	restarts  int
	ooms      int
	crash     bool
	running   int
	total     int
}

type wlAcc struct {
	view WorkloadView
	pods map[string]*PodView
}

// Build derives every scope in the fleet, with its workload tree, sorted by
// key. facts are the runtime events within the retention-bounded read window;
// lastEvent maps scope key to the newest event time for that scope. now is the
// read time used for freshness and the rolling windows.
func Build(fleet Fleet, facts []Fact, lastEvent map[string]time.Time, now time.Time) []ScopeDetail {
	stats := tallyFacts(facts, now)
	accs := make(map[string]*scopeAcc)
	swarmClusters := SwarmNodeClusters(fleet.Hosts)

	for _, h := range fleet.Hosts {
		fresh := !h.LastReport.IsZero() && now.Sub(h.LastReport) <= FreshWindow
		for _, c := range h.Containers {
			pl := Classify(Input{
				HostID:        h.ID,
				HostName:      h.Name,
				RuntimeType:   h.RuntimeType,
				HostInfo:      h.HostInfo,
				Container:     c,
				Sandbox:       SandboxLabels(h.Pods, c),
				SwarmClusters: swarmClusters,
			})
			if pl.Hidden {
				continue
			}
			acc := accs[pl.Key]
			if acc == nil {
				acc = &scopeAcc{
					summary:   ScopeSummary{Key: pl.Key, Kind: pl.Kind, Cluster: pl.Cluster, Name: pl.Name},
					hosts:     make(map[string]HostRef),
					allFresh:  true,
					workloads: make(map[string]*wlAcc),
					pods:      make(map[string]bool),
				}
				accs[pl.Key] = acc
			}
			acc.add(h, c, pl, stats[h.ID+"/"+c.ID], fresh)
		}
	}

	// Swarm services add the desired count to their workload, and a service with
	// no container on any reporting host still appears, so a scaled-to-zero or
	// not-yet-started service is visible in its scope.
	applySwarmServices(fleet, accs)
	applyReplicaGroups(fleet.ReplicaGroups, accs)

	// Restart and OOM counts are attributed by the scope recorded on the event
	// itself, so a container that vanished from the report still counts.
	for _, st := range stats {
		acc := accs[st.scope]
		if acc == nil {
			continue
		}
		acc.restarts += st.restarts()
		acc.ooms += st.ooms
	}

	out := make([]ScopeDetail, 0, len(accs))
	for _, acc := range accs {
		out = append(out, acc.finish(now, lastEvent))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scope.Key < out[j].Scope.Key })
	return out
}

func (a *scopeAcc) add(h Host, c protocol.Container, pl Placement, st *ctrStats, fresh bool) {
	if !fresh {
		a.allFresh = false
	}
	a.hosts[h.ID] = HostRef{ID: h.ID, Name: h.Name}

	crash := st != nil && st.dies10 >= CrashLoopThreshold
	if crash {
		a.crash = true
	}
	a.total++
	if c.State == "running" {
		a.running++
	}

	cv := ContainerView{
		ID:               c.ID,
		Name:             c.Name,
		HostID:           h.ID,
		HostName:         h.Name,
		State:            c.State,
		Status:           c.Status,
		Image:            c.Image,
		RestartCount:     c.RestartCount,
		Namespace:        containerNamespace(c),
		RuntimeNamespace: c.Namespace,
		Ownership:        pl.Owner,
		CrashLoop:        crash,
	}

	owner := pl.Owner
	if owner.Pod != "" {
		a.addPodContainer(h, c, owner, cv)
		return
	}

	name := owner.Workload
	if name == "" {
		name = c.Name
	}
	w := a.workload(containerKind(owner, "Container"), name, owner)
	w.view.Containers = append(w.view.Containers, cv)
}

func (a *scopeAcc) addPodContainer(h Host, c protocol.Container, owner Ownership, cv ContainerView) {
	name := owner.Workload
	if name == "" {
		name = owner.Pod
	}
	w := a.workload(containerKind(owner, "Pod"), name, owner)

	podKey := h.ID + "/" + owner.Pod
	pod := w.pods[podKey]
	if pod == nil {
		pod = &PodView{
			Name:      owner.Pod,
			UID:       c.Labels["io.kubernetes.pod.uid"],
			Namespace: containerNamespace(c),
			HostID:    h.ID,
			HostName:  h.Name,
			State:     podState(h.Pods, c),
			Labels:    podLabels(h.Pods, c),
		}
		w.pods[podKey] = pod
	}
	pod.Containers = append(pod.Containers, cv)
	pod.Restarts += c.RestartCount
	a.pods[podKey] = true
}

// workload returns the accumulator for one workload, creating it on first
// sight. Inferred is sticky: once any container proves the workload was
// inferred, the workload is marked inferred.
func (a *scopeAcc) workload(kind, name string, owner Ownership) *wlAcc {
	key := kind + "/" + name + "/" + owner.Kind
	w := a.workloads[key]
	if w == nil {
		w = &wlAcc{
			view: WorkloadView{Name: name, Kind: kind, OwnerKind: owner.Kind, Pods: []PodView{}, Containers: []ContainerView{}},
			pods: make(map[string]*PodView),
		}
		a.workloads[key] = w
	}
	if owner.Inferred {
		w.view.Inferred = true
	}
	return w
}

func (a *scopeAcc) finish(now time.Time, lastEvent map[string]time.Time) ScopeDetail {
	s := a.summary
	s.Hosts = make([]HostRef, 0, len(a.hosts))
	for _, hr := range a.hosts {
		s.Hosts = append(s.Hosts, hr)
	}
	sort.Slice(s.Hosts, func(i, j int) bool { return s.Hosts[i].Name < s.Hosts[j].Name })
	s.Containers = Counts{Running: a.running, Total: a.total}
	s.Pods = len(a.pods)
	s.Workloads = len(a.workloads)
	s.RestartsLastHour = a.restarts
	s.OOMsLastHour = a.ooms
	s.CrashLoop = a.crash
	s.Fresh = a.allFresh && len(a.hosts) > 0
	if t, ok := lastEvent[s.Key]; ok && !t.IsZero() {
		tt := t
		s.LastEventAt = &tt
	}

	detail := ScopeDetail{Scope: s, Workloads: make([]WorkloadView, 0, len(a.workloads))}
	for _, w := range a.workloads {
		v := w.view
		for _, pod := range w.pods {
			sort.Slice(pod.Containers, func(i, j int) bool { return pod.Containers[i].Name < pod.Containers[j].Name })
			v.Pods = append(v.Pods, *pod)
		}
		for i := range v.Pods {
			if v.Pods[i].State == "" {
				v.Pods[i].State = derivedPodState(v.Pods[i].Containers)
			}
			for _, cv := range v.Pods[i].Containers {
				if cv.State == "running" {
					v.Running++
				}
			}
		}
		for _, cv := range v.Containers {
			if cv.State == "running" {
				v.Running++
			}
		}
		sort.Slice(v.Pods, func(i, j int) bool { return v.Pods[i].Name+v.Pods[i].HostID < v.Pods[j].Name+v.Pods[j].HostID })
		sort.Slice(v.Containers, func(i, j int) bool { return v.Containers[i].Name < v.Containers[j].Name })
		detail.Workloads = append(detail.Workloads, v)
	}
	sort.Slice(detail.Workloads, func(i, j int) bool {
		if detail.Workloads[i].Name != detail.Workloads[j].Name {
			return detail.Workloads[i].Name < detail.Workloads[j].Name
		}
		return detail.Workloads[i].Kind < detail.Workloads[j].Kind
	})
	return detail
}

func containerNamespace(c protocol.Container) string {
	if c.Namespace != "" {
		return c.Namespace
	}
	return c.Labels["io.kubernetes.pod.namespace"]
}

// podState prefers the state the agent reported for the sandbox.
func podState(pods []protocol.Pod, c protocol.Container) string {
	if p := findSandbox(pods, c); p != nil {
		return p.State
	}
	return ""
}

// podLabels copies the sandbox labels so the view never aliases agent state.
func podLabels(pods []protocol.Pod, c protocol.Container) map[string]string {
	out := map[string]string{}
	if p := findSandbox(pods, c); p != nil {
		for k, v := range p.Labels {
			out[k] = v
		}
	}
	return out
}

func derivedPodState(containers []ContainerView) string {
	for _, cv := range containers {
		if cv.State == "running" {
			return "running"
		}
	}
	return "stopped"
}

// WorkloadKindService is the workload kind of every Swarm service in a swarm
// scope. Lowercase on purpose: the dashboard keys its swarm controls on it.
const WorkloadKindService = "service"

// WorkloadKindReplicaGroup is the workload kind of a conman replica group. It
// matches the Kind a group's ownership reports, so containers and the group
// itself land in one workload.
const WorkloadKindReplicaGroup = "replica_group"

// containerKind is the workload kind a container's owner maps to. Swarm
// containers are always the lowercase service kind, whether or not they carry a
// pod, so the same service merges into one workload. Other owners keep the kind
// they report, or fallback when they report none.
func containerKind(owner Ownership, fallback string) string {
	switch owner.Kind {
	case KindSwarm:
		return WorkloadKindService
	case KindReplicaGroup:
		return WorkloadKindReplicaGroup
	}
	if owner.WorkloadKind != "" {
		return owner.WorkloadKind
	}
	return fallback
}

// applySwarmServices adds one workload per Swarm service, keyed by the exact
// cluster id the managers reported. Managers of one cluster all report the same
// services, so a service is taken once, from the manager with the newest report.
func applySwarmServices(fleet Fleet, accs map[string]*scopeAcc) {
	type entry struct {
		cluster string
		svc     protocol.SwarmService
		last    time.Time
	}
	chosen := make(map[string]entry)
	for _, h := range fleet.Hosts {
		if h.HostInfo == nil || h.HostInfo.Swarm == nil || h.HostInfo.Swarm.ClusterID == "" {
			continue
		}
		cluster := h.HostInfo.Swarm.ClusterID
		for _, s := range h.Services {
			k := cluster + "\x00" + s.ID
			if prev, ok := chosen[k]; ok && !h.LastReport.After(prev.last) {
				continue
			}
			chosen[k] = entry{cluster: cluster, svc: s, last: h.LastReport}
		}
	}
	for _, e := range chosen {
		stack := e.svc.Stack
		key := SwarmScopeKey(e.cluster, stack)
		acc := accs[key]
		if acc == nil {
			name := stack
			if name == "" {
				name = swarmServicesScope
			}
			acc = &scopeAcc{
				summary:   ScopeSummary{Key: key, Kind: KindSwarm, Cluster: e.cluster, Name: name},
				hosts:     make(map[string]HostRef),
				allFresh:  true,
				workloads: make(map[string]*wlAcc),
				pods:      make(map[string]bool),
			}
			accs[key] = acc
		}
		owner := Ownership{Kind: KindSwarm, Scope: stack, Workload: e.svc.Name, WorkloadKind: WorkloadService}
		if owner.Scope == "" {
			owner.Scope = swarmServicesScope
		}
		w := acc.workload(WorkloadKindService, e.svc.Name, owner)
		desired := e.svc.Desired
		w.view.Desired = &desired
	}
}

// applyReplicaGroups adds one workload per replica group to its conman/<ns>
// scope, carrying the group's desired count. The containers of a group merge
// into that workload through the same owner key, so a group with no containers
// is still listed.
func applyReplicaGroups(groups []ReplicaGroupRef, accs map[string]*scopeAcc) {
	for _, g := range groups {
		key := "conman/" + g.Namespace
		acc := accs[key]
		if acc == nil {
			acc = &scopeAcc{
				summary:   ScopeSummary{Key: key, Kind: KindConman, Name: g.Namespace},
				hosts:     make(map[string]HostRef),
				allFresh:  true,
				workloads: make(map[string]*wlAcc),
				pods:      make(map[string]bool),
			}
			accs[key] = acc
		}
		owner := Ownership{Kind: KindReplicaGroup, Scope: g.Namespace, Workload: g.Name, WorkloadKind: WorkloadReplicaGrp}
		w := acc.workload(WorkloadKindReplicaGroup, g.Name, owner)
		desired := g.Desired
		w.view.Desired = &desired
	}
}
