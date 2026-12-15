package runtime

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"conman-agent/pkg/protocol"

	"github.com/containerd/cgroups/v3/cgroup1/stats"
	cgroup2stats "github.com/containerd/cgroups/v3/cgroup2/stats"
	"github.com/containerd/errdefs"
	specs "github.com/opencontainers/runtime-spec/specs-go"
	"google.golang.org/protobuf/types/known/anypb"
)

// --- events ---

type fakePayload []byte

func (p fakePayload) GetValue() []byte { return []byte(p) }

// protoEvent encodes the fields the decoder reads: field 1 (container ID,
// length-delimited) and optionally field 4 (exit status, varint).
func protoEvent(id string, exit uint64) fakePayload {
	var b []byte
	b = append(b, 0x0a)
	b = binary.AppendUvarint(b, uint64(len(id)))
	b = append(b, id...)
	if exit > 0 {
		b = append(b, 0x20)
		b = binary.AppendUvarint(b, exit)
	}
	return fakePayload(b)
}

func TestDecodeContainerdEventActions(t *testing.T) {
	ts := time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC)
	ev, ok := decodeContainerdEvent("/tasks/exit", "k8s.io", ts, protoEvent("abc123def456", 137))
	if !ok {
		t.Fatal("exit event dropped")
	}
	if ev.Action != "die" || ev.ContainerID != "abc123def456" || ev.Namespace != "k8s.io" {
		t.Fatalf("unexpected event %+v", ev)
	}
	if ev.Attributes["exitCode"] != "137" {
		t.Fatalf("exitCode = %q, want 137", ev.Attributes["exitCode"])
	}
	if ev.ContainerName != "abc123def456" {
		t.Fatalf("name fallback = %q", ev.ContainerName)
	}
	for topic, action := range map[string]string{
		"/tasks/start": "start", "/tasks/oom": "oom", "/tasks/paused": "pause",
		"/tasks/resumed": "unpause", "/tasks/delete": "delete",
		"/containers/create": "create", "/containers/delete": "destroy", "/containers/update": "update",
	} {
		got, ok := decodeContainerdEvent(topic, "default", ts, protoEvent("id1", 0))
		if !ok || got.Action != action {
			t.Errorf("%s -> %+v ok=%v, want action %s", topic, got, ok, action)
		}
	}
}

// TestDecodeDropsExecNoise checks the probe topics that flood k8s nodes.
func TestDecodeDropsExecNoise(t *testing.T) {
	for _, topic := range []string{"/tasks/exec-added", "/tasks/exec-started", "/tasks/create", "/tasks/checkpointed"} {
		if _, ok := decodeContainerdEvent(topic, "k8s.io", time.Now(), protoEvent("id", 0)); ok {
			t.Errorf("%s was not dropped", topic)
		}
	}
}

func TestDecodeDropsEventWithoutID(t *testing.T) {
	if _, ok := decodeContainerdEvent("/tasks/start", "default", time.Now(), fakePayload(nil)); ok {
		t.Fatal("event without container ID must be dropped")
	}
}

// --- cgroup stats ---

func mustAny(t *testing.T, m interface{}) *anypb.Any {
	t.Helper()
	switch v := m.(type) {
	case *stats.Metrics:
		a, err := anypb.New(v)
		if err != nil {
			t.Fatal(err)
		}
		return a
	case *cgroup2stats.Metrics:
		a, err := anypb.New(v)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	t.Fatalf("unsupported %T", m)
	return nil
}

func TestSampleFromCgroupV1(t *testing.T) {
	m := &stats.Metrics{
		CPU:    &stats.CPUStat{Usage: &stats.CPUUsage{Total: 5_000_000_000}},
		Memory: &stats.MemoryStat{Usage: &stats.MemoryEntry{Usage: 100, Limit: 1000}, Cache: 40},
		Pids:   &stats.PidsStat{Current: 7},
		Blkio: &stats.BlkIOStat{IoServiceBytesRecursive: []*stats.BlkIOEntry{
			{Op: "Read", Value: 10}, {Op: "Write", Value: 20}, {Op: "Read", Value: 5},
		}},
	}
	s, err := sampleFromMetric(mustAny(t, m), time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if s.CPUUsageNs != 5_000_000_000 || s.MemUsage != 100 || s.MemLimit != 1000 || s.MemCache != 40 {
		t.Fatalf("v1 sample = %+v", s)
	}
	if s.PidsCurrent != 7 || s.BlkRead != 15 || s.BlkWrite != 20 {
		t.Fatalf("v1 pids/blkio = %+v", s)
	}
}

func TestSampleFromCgroupV2(t *testing.T) {
	m := &cgroup2stats.Metrics{
		CPU:    &cgroup2stats.CPUStat{UsageUsec: 2_500_000},
		Memory: &cgroup2stats.MemoryStat{Usage: 300, UsageLimit: 600, File: 50},
		Pids:   &cgroup2stats.PidsStat{Current: 3},
		Io: &cgroup2stats.IOStat{Usage: []*cgroup2stats.IOEntry{
			{Rbytes: 4, Wbytes: 8}, {Rbytes: 1, Wbytes: 2},
		}},
	}
	s, err := sampleFromMetric(mustAny(t, m), time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if s.CPUUsageNs != 2_500_000_000 {
		t.Fatalf("v2 cpu ns = %d, want usec*1000", s.CPUUsageNs)
	}
	if s.MemUsage != 300 || s.MemLimit != 600 || s.MemCache != 50 || s.PidsCurrent != 3 {
		t.Fatalf("v2 sample = %+v", s)
	}
	if s.BlkRead != 5 || s.BlkWrite != 10 {
		t.Fatalf("v2 blkio = %d/%d", s.BlkRead, s.BlkWrite)
	}
}

func TestSampleFromMetricRejectsMissingData(t *testing.T) {
	if _, err := sampleFromMetric(nil, time.Now()); err == nil {
		t.Fatal("nil metric data must be an error")
	}
}

func TestStatsJSONShape(t *testing.T) {
	prev := rawSample{Read: time.Unix(10, 0), CPUUsageNs: 1_000}
	cur := rawSample{Read: time.Unix(11, 0), CPUUsageNs: 3_000, MemUsage: 64, MemLimit: 128, PidsCurrent: 2}
	nets := map[string]netCounters{"eth0": {RxBytes: 9, TxBytes: 4, RxPackets: 1, TxPackets: 2}}
	body := statsJSON("cid", "/web", cur, prev, 4_000_000, 4, nets)
	if body.ID != "cid" || body.Name != "/web" {
		t.Fatalf("id/name = %q %q", body.ID, body.Name)
	}
	if body.CPUStats.CPUUsage.TotalUsage != 3_000 || body.PreCPUStats.CPUUsage.TotalUsage != 1_000 {
		t.Fatalf("cpu usage = %+v pre %+v", body.CPUStats, body.PreCPUStats)
	}
	if body.CPUStats.SystemUsage != 4_000_000 || body.CPUStats.OnlineCPUs != 4 {
		t.Fatalf("system/online = %+v", body.CPUStats)
	}
	if body.MemoryStats.Usage != 64 || body.MemoryStats.Limit != 128 || body.PidsStats.Current != 2 {
		t.Fatalf("memory/pids = %+v %+v", body.MemoryStats, body.PidsStats)
	}
	if body.Networks["eth0"].RxBytes != 9 || body.Networks["eth0"].TxPackets != 2 {
		t.Fatalf("networks = %+v", body.Networks)
	}
	if !body.PreRead.Equal(prev.Read) || !body.Read.Equal(cur.Read) {
		t.Fatalf("read timestamps wrong")
	}
}

func TestCPUPercent(t *testing.T) {
	cur := rawSample{CPUUsageNs: 2_000_000_000}
	prev := rawSample{CPUUsageNs: 1_000_000_000}
	// 1s of CPU over 4s of host time across 2 CPUs: 1/4 * 2 * 100 = 50%.
	if got := cpuPercent(cur, prev, 8_000_000_000, 4_000_000_000, 2); got != 50 {
		t.Fatalf("cpuPercent = %v, want 50", got)
	}
	if got := cpuPercent(cur, prev, 4, 4, 2); got != 0 {
		t.Fatalf("no system delta must be 0, got %v", got)
	}
}

func TestParseProcStatTotal(t *testing.T) {
	got, err := parseProcStatTotal("cpu  10 0 10 100 0 0 0 0 0 0\ncpu0 1 0 1 10\n")
	if err != nil {
		t.Fatal(err)
	}
	if got != 120*10_000_000 {
		t.Fatalf("total = %d", got)
	}
	if _, err := parseProcStatTotal("intr 1 2 3\n"); err == nil {
		t.Fatal("expected error for a non-cpu header")
	}
}

func TestParseProcNetDevSkipsLoopback(t *testing.T) {
	data := `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo:     100       1    0    0    0     0          0         0      100       1    0    0    0     0       0          0
  eth0:    2000      20    0    0    0     0          0         0     3000      30    0    0    0     0       0          0
`
	nets := parseProcNetDev(data)
	if _, ok := nets["lo"]; ok {
		t.Fatal("loopback must be skipped")
	}
	if n := nets["eth0"]; n.RxBytes != 2000 || n.RxPackets != 20 || n.TxBytes != 3000 || n.TxPackets != 30 {
		t.Fatalf("eth0 = %+v", n)
	}
}

// --- naming, signals, parsing ---

func TestContainerNameDerivation(t *testing.T) {
	cases := []struct {
		name   string
		labels map[string]string
		id     string
		want   string
	}{
		{"nerdctl name wins", map[string]string{labelNerdctlName: "web", labelK8sContainer: "app"}, "abcdef1234567890", "web"},
		{"CRI container name", map[string]string{labelK8sContainer: "app"}, "abcdef1234567890", "app"},
		{"safe short prefix", map[string]string{}, "abcdef1234567890", "abcdef123456"},
		{"short id not truncated", map[string]string{}, "abc", "abc"},
	}
	for _, tc := range cases {
		if got := containerName(tc.labels, tc.id); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestPortsAndNetworksFromNerdctlLabels(t *testing.T) {
	ports := portsFromLabel(`[{"hostIP":"0.0.0.0","hostPort":8080,"containerPort":80,"protocol":"tcp"}]`)
	if len(ports) != 1 || ports[0].PublicPort != 8080 || ports[0].PrivatePort != 80 || ports[0].Type != "tcp" {
		t.Fatalf("ports = %+v", ports)
	}
	if portsFromLabel("not json") != nil {
		t.Fatal("bad json must yield no ports")
	}
	if got := parseNetworks(`["bridge"]`); len(got) != 1 || got[0] != "bridge" {
		t.Fatalf("networks = %v", got)
	}
}

func TestPortsFromNetworkConfig(t *testing.T) {
	write := func(body string) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "network-config.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	dir := write(`{"portMappings":[{"HostPort":5173,"ContainerPort":5173,"Protocol":"tcp","HostIP":"0.0.0.0"},{"HostPort":8443,"ContainerPort":8443,"Protocol":"tcp","HostIP":"127.0.0.1"},{"HostPort":20000,"ContainerPort":20000,"Protocol":"udp","HostIP":"0.0.0.0"}]}`)
	ports := portsFromNetworkConfig(dir)
	if len(ports) != 3 {
		t.Fatalf("ports = %+v", ports)
	}
	if ports[0].PublicPort != 5173 || ports[0].PrivatePort != 5173 || ports[0].Type != "tcp" || ports[0].IP != "0.0.0.0" {
		t.Errorf("port 0 = %+v", ports[0])
	}
	if ports[1].IP != "127.0.0.1" {
		t.Errorf("specific bind IP lost: %+v", ports[1])
	}
	if ports[2].Type != "udp" {
		t.Errorf("udp protocol lost: %+v", ports[2])
	}

	if got := portsFromNetworkConfig(write(`{}`)); got != nil {
		t.Errorf("empty doc must yield no ports, got %+v", got)
	}
	if got := portsFromNetworkConfig(filepath.Join(t.TempDir(), "missing")); got != nil {
		t.Errorf("missing dir must yield no ports, got %+v", got)
	}
	if got := portsFromNetworkConfig(""); got != nil {
		t.Errorf("empty state dir must yield no ports, got %+v", got)
	}
	if got := portsFromNetworkConfig(write(`not json`)); got != nil {
		t.Errorf("bad json must yield no ports, got %+v", got)
	}
}

func TestMountsSkipSystemMounts(t *testing.T) {
	spec := &specs.Spec{Mounts: []specs.Mount{
		{Destination: "/proc", Type: "proc"},
		{Destination: "/data", Type: "bind", Source: "/srv/data", Options: []string{"rbind", "ro"}},
	}}
	got := mountsFromSpec(spec)
	if len(got) != 1 || got[0].Destination != "/data" || got[0].Type != "bind" || got[0].RW {
		t.Fatalf("mounts = %+v", got)
	}
}

func TestNetworkModeOf(t *testing.T) {
	hostSpec := &specs.Spec{Linux: &specs.Linux{}}
	if got := networkModeOf(hostSpec, map[string]string{}); got != "host" {
		t.Fatalf("no netns = %q, want host", got)
	}
	netSpec := &specs.Spec{Linux: &specs.Linux{Namespaces: []specs.LinuxNamespace{{Type: specs.NetworkNamespace}}}}
	if got := networkModeOf(netSpec, map[string]string{labelNerdctlNets: `["mynet"]`}); got != "mynet" {
		t.Fatalf("nerdctl network = %q", got)
	}
	if got := networkModeOf(netSpec, map[string]string{}); got != "default" {
		t.Fatalf("own netns = %q", got)
	}
}

func TestRestartCountFromAnnotation(t *testing.T) {
	spec := &specs.Spec{Annotations: map[string]string{annoK8sRestartCount: "4"}}
	if restartCountOf(spec) != 4 {
		t.Fatal("restart count not read")
	}
	if restartCountOf(&specs.Spec{Annotations: map[string]string{annoK8sRestartCount: "x"}}) != 0 {
		t.Fatal("bad annotation must read as 0")
	}
}

func TestPodFromSandboxRecord(t *testing.T) {
	rec := &containerdRecord{state: "running"}
	rec.info.ID = "sandbox1"
	rec.info.Labels = map[string]string{
		labelCRIKind: "sandbox", labelK8sPodName: "web-0", labelK8sPodNS: "shop", labelK8sPodUID: "uid-1",
	}
	p := podFromRecord(rec)
	if p.Kind != "cri" || p.Name != "web-0" || p.Namespace != "shop" || p.UID != "uid-1" || p.State != "running" {
		t.Fatalf("pod = %+v", p)
	}
}

// --- namespace ambiguity ---

func TestPickNamespace(t *testing.T) {
	if _, err := pickNamespace("abc", nil); !errors.Is(err, errdefs.ErrNotFound) {
		t.Fatalf("zero matches: %v, want not found", err)
	}
	ns, err := pickNamespace("abc", []string{"k8s.io"})
	if err != nil || ns != "k8s.io" {
		t.Fatalf("one match = %q, %v", ns, err)
	}
	_, err = pickNamespace("abc123", []string{"default", "k8s.io"})
	if !errors.Is(err, ErrAmbiguousContainer) {
		t.Fatalf("two matches: %v, want ErrAmbiguousContainer", err)
	}
}

func TestNamespaceContextRoundTrip(t *testing.T) {
	ctx := WithNamespace(context.Background(), "k8s.io")
	if ns, ok := NamespaceFromContext(ctx); !ok || ns != "k8s.io" {
		t.Fatalf("ns = %q %v", ns, ok)
	}
	if _, ok := NamespaceFromContext(WithNamespace(context.Background(), "")); ok {
		t.Fatal("empty namespace must not be pinned")
	}
}

// --- K8s policy ---

func TestGuardOpPolicy(t *testing.T) {
	kubelet := map[string]string{labelK8sContainer: "app", labelK8sPodNS: "shop", labelK8sPodUID: "u"}
	system := map[string]string{labelK8sContainer: "dns", labelK8sPodNS: "kube-system", labelK8sPodUID: "u2"}
	plain := map[string]string{labelNerdctlName: "web"}

	ops := &ContainerdProvider{opts: ContainerdOptions{K8sOps: K8sOpsOps}, protect: map[string]bool{"kube-system": true}}
	observe := &ContainerdProvider{opts: ContainerdOptions{K8sOps: K8sOpsObserve}, protect: map[string]bool{}}

	if err := ops.guardOp("stop", plain, "default"); err != nil {
		t.Fatalf("plain container stop blocked: %v", err)
	}
	if err := ops.guardOp("stop", kubelet, "k8s.io"); err != nil {
		t.Fatalf("kubelet stop in ops mode blocked: %v", err)
	}
	if err := ops.guardOp("stop", system, "k8s.io"); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("protected namespace stop = %v, want ErrNotSupported", err)
	}
	if err := ops.guardOp("remove", system, "k8s.io"); err != nil {
		t.Fatalf("protected namespace remove should follow ops rules, got %v", err)
	}
	if err := observe.guardOp("exec", kubelet, "k8s.io"); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("observe exec = %v, want ErrNotSupported", err)
	}
	if err := observe.guardOp("exec", plain, "default"); err != nil {
		t.Fatalf("observe mode must not affect plain containers: %v", err)
	}
	if err := observe.guardOp("logs", kubelet, "k8s.io"); err != nil {
		t.Fatalf("observe mode must allow reads: %v", err)
	}
}

func TestNewContainerdProviderRejectsBadOpsMode(t *testing.T) {
	_, err := NewContainerdProvider(ContainerdOptions{K8sOps: "yolo"})
	if err == nil || !strings.Contains(err.Error(), "K8S_CONTAINER_OPS") {
		t.Fatalf("err = %v", err)
	}
}

// --- capabilities ---

func TestCapabilitiesReportTruthfully(t *testing.T) {
	c := &ContainerdProvider{}
	caps := c.capabilities(context.Background())
	for _, k := range allCapabilityKeys {
		if _, ok := caps[k]; !ok {
			t.Fatalf("capability %s missing from report", k)
		}
	}
	if got := caps[protocol.CapContainerExec]; !got.Supported || got.Via != "native" {
		t.Fatalf("exec = %+v", got)
	}
	if got := caps[protocol.CapContainerLogs]; !got.Supported || got.Via != "file" {
		t.Fatalf("logs = %+v", got)
	}
	// Phase 2 host facts: list and df are native now; create and compose depend on
	// whether nerdctl is installed on the host, and the reason says so.
	if got := caps[protocol.CapNetworkList]; !got.Supported || got.Via != "file" {
		t.Fatalf("network.list = %+v, want supported via file", got)
	}
	if got := caps[protocol.CapSystemDF]; !got.Supported || got.Via != "native" {
		t.Fatalf("system.df = %+v, want supported via native", got)
	}
	if _, ok := nerdctlOnHost(); !ok {
		if got := caps[protocol.CapComposeApply]; got.Supported || got.Reason == "" {
			t.Fatalf("compose.apply without nerdctl must be unsupported with a reason, got %+v", got)
		}
		if got := caps[protocol.CapContainerCreate]; !got.Supported || got.Reason == "" {
			t.Fatalf("container.create without nerdctl is host-network only and must say so, got %+v", got)
		}
	}
}

// --- log sources ---

func TestConmanLogPath(t *testing.T) {
	// The path is opened by the agent on its own host, so it uses the host
	// separator; only the layout (<dir>/<ns>/<id>.log) is the contract.
	want := filepath.Join("/var/lib/conman-agent/logs", "shop", "c1.log")
	if p, ok := conmanLogPath("binary:///usr/bin/conman-agent?log-driver=%2Fvar%2Flib%2Fconman-agent%2Flogs", "shop", "c1"); !ok || p != want {
		t.Fatalf("path = %q want %q ok=%v", p, want, ok)
	}
	if _, ok := conmanLogPath("file:///tmp/x", "ns", "id"); ok {
		t.Fatal("non-binary URI accepted")
	}
}

func TestLogSourceForNerdctlAndUnknown(t *testing.T) {
	c := &ContainerdProvider{cri: newCRIClient("/nonexistent.sock")}
	src, err := c.logSourceFor(context.Background(), "c1", "default", map[string]string{labelNerdctlState: "/var/lib/nerdctl/x/containers/default/c1"})
	if err != nil || src.path != filepath.Join("/var/lib/nerdctl/x/containers/default/c1", "c1-json.log") {
		t.Fatalf("nerdctl source = %+v, %v", src, err)
	}
	_, err = c.logSourceFor(context.Background(), "c2", "default", map[string]string{})
	if !errors.Is(err, ErrNotSupported) {
		t.Fatalf("no source = %v, want ErrNotSupported", err)
	}
}

func TestParseTail(t *testing.T) {
	cases := map[string]int{"": -1, "all": -1, "10": 10, "-3": -1, "x": -1, "0": 0}
	for in, want := range cases {
		if got := parseTail(in); got != want {
			t.Errorf("parseTail(%q) = %d want %d", in, got, want)
		}
	}
}

func TestLinuxResourcesRoundTrip(t *testing.T) {
	mem := int64(512 << 20)
	shares := int64(512)
	res := linuxResourcesFromConfig(containerResources(mem, shares))
	if res.Memory == nil || *res.Memory.Limit != mem {
		t.Fatalf("memory = %+v", res.Memory)
	}
	back := resourcesFromSpec(res)
	if back.Memory != mem || back.CPUShares != shares {
		t.Fatalf("round trip = %+v", back)
	}
}
