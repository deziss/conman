package replicas

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

func okHost(id string) Host {
	return Host{ID: id, Name: id, Known: true, Reachable: true, CanCreate: true}
}

func hostsOf(ids ...string) map[string]Host {
	m := map[string]Host{}
	for _, id := range ids {
		m[id] = okHost(id)
	}
	return m
}

func rep(idx int, agent, state string, gen int64) Replica {
	return Replica{AgentID: agent, ContainerID: agent + "-c" + string(rune('0'+idx)) + "-" + state, Index: idx, Generation: gen, State: state}
}

func group(desired int, gen int64, strategy string, hosts ...string) GroupState {
	return GroupState{Name: "web", Namespace: "shop", Desired: desired, Generation: gen, HostIDs: hosts, Strategy: strategy, MaxUnavailable: 1}
}

func kinds(acts []Action) []string {
	out := make([]string, 0, len(acts))
	for _, a := range acts {
		out = append(out, a.Kind+":"+a.AgentID+":"+itoa(a.Index))
	}
	return out
}

func itoa(i int) string { return string(rune('0' + i)) }

func TestPlanTable(t *testing.T) {
	type tc struct {
		name     string
		in       Input
		want     []string // kind:agent:index, in order
		wantNone bool
	}
	cases := []tc{
		{
			name: "missing indices are created spread across hosts, tie to placement order",
			in: Input{Group: group(3, 1, "spread", "h1", "h2"),
				Replicas: []Replica{rep(0, "h1", "running", 1)},
				Hosts:    hostsOf("h1", "h2")},
			want: []string{"create:h2:1", "create:h1:2"},
		},
		{
			name: "pack puts every missing index on the first host",
			in: Input{Group: group(2, 1, "pack", "h1", "h2"),
				Hosts: hostsOf("h1", "h2")},
			want: []string{"create:h1:0", "create:h1:1"},
		},
		{
			name: "scale down removes highest index first",
			in: Input{Group: group(1, 1, "spread", "h1"),
				Replicas: []Replica{rep(0, "h1", "running", 1), rep(1, "h1", "running", 1), rep(2, "h1", "running", 1)},
				Hosts:    hostsOf("h1")},
			want: []string{"remove:h1:2", "remove:h1:1"},
		},
		{
			name: "duplicate index keeps the running replica and removes the exited one",
			in: Input{Group: group(1, 1, "spread", "h1", "h2"),
				Replicas: []Replica{rep(0, "h1", "exited", 1), rep(0, "h2", "running", 1)},
				Hosts:    hostsOf("h1", "h2")},
			want: []string{"remove:h1:0"},
		},
		{
			name: "duplicate index: the current created replica is started, the serving stale one stays",
			in: Input{Group: group(1, 2, "spread", "h1", "h2"),
				Replicas: []Replica{rep(0, "h1", "created", 2), rep(0, "h2", "running", 1)},
				Hosts:    hostsOf("h1", "h2")},
			want: []string{"start:h1:0"},
		},
		{
			name: "rolling replace removes and recreates one stale replica within max_unavailable",
			in: Input{Group: group(2, 2, "spread", "h1"),
				Replicas: []Replica{rep(0, "h1", "running", 1), rep(1, "h1", "running", 1)},
				Hosts:    hostsOf("h1")},
			want: []string{"remove:h1:0", "create:h1:0"},
		},
		{
			name: "rolling replace of a running replica waits while another replica is unavailable",
			in: Input{Group: group(2, 2, "spread", "h1"),
				Replicas: []Replica{rep(0, "h1", "exited", 1), rep(1, "h1", "running", 1)},
				Hosts:    hostsOf("h1")},
			// Index 0 is not running, so replacing it costs no budget. Index 1
			// is running and would take the single unavailable slot, so it waits.
			want: []string{"remove:h1:0", "create:h1:0"},
		},
		{
			name: "rolling replace is held during the pause window",
			in: Input{Group: group(1, 2, "spread", "h1"),
				Replicas:        []Replica{rep(0, "h1", "running", 1)},
				Hosts:           hostsOf("h1"),
				RollPausedUntil: t0.Add(time.Minute), Now: t0},
			wantNone: true,
		},
		{
			name: "stale replica that is already not running is replaced without budget",
			in: Input{Group: GroupState{Name: "web", Namespace: "shop", Desired: 1, Generation: 2, HostIDs: []string{"h1"}, Strategy: "spread", MaxUnavailable: 1},
				Replicas: []Replica{rep(0, "h1", "exited", 1)},
				Hosts:    hostsOf("h1")},
			want: []string{"remove:h1:0", "create:h1:0"},
		},
		{
			name: "crash backoff: exited replica waits until NotBefore",
			in: Input{Group: group(1, 1, "spread", "h1"),
				Replicas: []Replica{rep(0, "h1", "exited", 1)},
				Hosts:    hostsOf("h1"), Now: t0,
				Restarts: map[string]RestartState{"h1-c0-exited": {Count: 1, NotBefore: t0.Add(10 * time.Second)}}},
			wantNone: true,
		},
		{
			name: "crash backoff: exited replica restarts once the backoff has passed",
			in: Input{Group: group(1, 1, "spread", "h1"),
				Replicas: []Replica{rep(0, "h1", "exited", 1)},
				Hosts:    hostsOf("h1"), Now: t0.Add(11 * time.Second),
				Restarts: map[string]RestartState{"h1-c0-exited": {Count: 1, NotBefore: t0.Add(10 * time.Second)}}},
			want: []string{"start:h1:0"},
		},
		{
			name: "created replica is started",
			in: Input{Group: group(1, 1, "spread", "h1"),
				Replicas: []Replica{rep(0, "h1", "created", 1)},
				Hosts:    hostsOf("h1"), Now: t0},
			want: []string{"start:h1:0"},
		},
		{
			name: "paused group gets no actions",
			in: Input{Group: func() GroupState { g := group(3, 2, "spread", "h1"); g.Paused = true; return g }(),
				Replicas: []Replica{rep(0, "h1", "exited", 1)},
				Hosts:    hostsOf("h1")},
			wantNone: true,
		},
		{
			name: "replica on a host removed from placement is replaced first and kept until the replacement runs",
			in: Input{Group: group(1, 1, "spread", "h1"),
				Replicas: []Replica{rep(0, "h9", "running", 1)},
				Hosts:    hostsOf("h1", "h9")},
			want: []string{"create:h1:0"},
		},
		{
			name: "host removed from placement is removed once the current replica is running",
			in: Input{Group: group(1, 1, "spread", "h1"),
				Replicas: []Replica{rep(0, "h1", "running", 1), rep(0, "h9", "running", 1)},
				Hosts:    hostsOf("h1", "h9")},
			want: []string{"remove:h9:0"},
		},
		{
			name: "unreachable host: its replica is reported not moved, and no duplicate is created",
			in: Input{Group: group(2, 1, "spread", "h1", "h2"),
				Replicas: []Replica{rep(0, "h1", "running", 1)},
				Hosts: map[string]Host{
					"h1": {ID: "h1", Name: "h1", Known: true, Reachable: false, CanCreate: true},
					"h2": okHost("h2"),
				}},
			want: []string{"create:h2:1"},
		},
		{
			name: "unreachable host gets no create when it is the only placement",
			in: Input{Group: group(1, 1, "spread", "h1"),
				Hosts: map[string]Host{"h1": {ID: "h1", Name: "h1", Known: true, Reachable: false, CanCreate: true}}},
			wantNone: true,
		},
		{
			name: "host in placement without container.create is not a target",
			in: Input{Group: group(1, 1, "spread", "h1", "h2"),
				Hosts: map[string]Host{
					"h1": {ID: "h1", Name: "h1", Known: true, Reachable: true, CanCreate: false},
					"h2": okHost("h2"),
				}},
			want: []string{"create:h2:0"},
		},
		{
			name: "fixed host port allows one replica per host",
			in: Input{Group: func() GroupState { g := group(2, 1, "spread", "h1", "h2"); g.FixedHostPorts = true; return g }(),
				Replicas: []Replica{rep(0, "h1", "running", 1)},
				Hosts:    hostsOf("h1", "h2")},
			want: []string{"create:h2:1"},
		},
		{
			name: "containerd without nerdctl takes no published ports",
			in: Input{Group: func() GroupState { g := group(1, 1, "spread", "h1"); g.Ports = 1; return g }(),
				Hosts: map[string]Host{"h1": {ID: "h1", Name: "h1", Known: true, Reachable: true, CanCreate: true, HostNetworkOnly: true}}},
			wantNone: true,
		},
		{
			name: "already converged group has no actions",
			in: Input{Group: group(2, 1, "spread", "h1"),
				Replicas: []Replica{rep(0, "h1", "running", 1), rep(1, "h1", "running", 1)},
				Hosts:    hostsOf("h1")},
			wantNone: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.in.Now.IsZero() {
				c.in.Now = t0
			}
			got := kinds(Plan(c.in))
			if c.wantNone {
				if len(got) != 0 {
					t.Fatalf("want no actions, got %v", got)
				}
				return
			}
			if !equalStrings(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestPlanRollingActionsAreMarked(t *testing.T) {
	acts := Plan(Input{Group: group(1, 2, "spread", "h1"), Replicas: []Replica{rep(0, "h1", "running", 1)},
		Hosts: hostsOf("h1"), Now: t0})
	if len(acts) != 2 || !acts[0].Rolling || !acts[1].Rolling {
		t.Fatalf("rolling replace actions not marked: %+v", acts)
	}
}

func TestPlanNilHostsDoNothing(t *testing.T) {
	if acts := Plan(Input{Group: group(2, 1, "spread", "h1"), Now: t0}); len(acts) != 0 {
		t.Fatalf("unknown hosts must not be targets: %v", acts)
	}
}

func TestBackoffSchedule(t *testing.T) {
	want := map[int]time.Duration{0: 0, 1: 10 * time.Second, 2: 20 * time.Second, 3: 40 * time.Second, 4: 80 * time.Second, 5: 160 * time.Second, 6: 5 * time.Minute, 20: 5 * time.Minute}
	for n, d := range want {
		if got := Backoff(n); got != d {
			t.Errorf("Backoff(%d) = %v, want %v", n, got, d)
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
