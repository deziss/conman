//go:build loadtest

// Command loadtest measures the consolidated-logs path under load. It has two
// roles, run as separate processes so that CPU and memory are attributed
// correctly:
//
//	server  the logfanout hub. It dials the real agent's WS /api/logs/multi
//	        and serves the hub's frames over a loopback WebSocket, the way the
//	        browser route does.
//	client  a browser-equivalent WebSocket client. It records every frame,
//	        computes latency, samples /proc for the server, the agent and
//	        itself once a second, and writes the summary.
//
// Bypassed on purpose: the HTTP auth middleware, the licence gate, the
// per-host SSRF allowlist in agent_proxy.go, and the workloads read model
// (membership is a static list of the benchmark containers). Build with
// -tags loadtest; this file is never part of a normal build.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"conman-backend/internal/logfanout"

	"github.com/gorilla/websocket"
)

const (
	specKey     = "bench:consolidated-logs"
	benchHost   = "bench-host"
	histStepMS  = 0.1    // latency histogram bucket width
	histBuckets = 100000 // covers 0 to 10 s
	clkTck      = 100.0  // USER_HZ on Linux
	ringCap     = 5000   // hub default LOG_FANOUT_BUFFER_LINES
)

var upgrader = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: loadtest server|client")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "server":
		err = runServer()
	case "client":
		err = runClient()
	default:
		err = fmt.Errorf("unknown role %q", os.Args[1])
	}
	if err != nil {
		log.Fatal(err)
	}
}

func envStr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func envInt(name string, def int64) int64 {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		log.Fatalf("%s: %v", name, err)
	}
	return n
}

func containerNames() []string {
	raw := os.Getenv("BENCH_CONTAINERS")
	if raw == "" {
		return nil
	}
	return strings.Split(raw, ",")
}

// staticResolver returns the same membership for every spec. The benchmark
// has one scope, so the read model is not in the path.
type staticResolver struct {
	members []logfanout.Member
	agents  map[string]logfanout.AgentInfo
}

func (r staticResolver) Resolve(context.Context, logfanout.Spec) (logfanout.Resolution, error) {
	return logfanout.Resolution{Members: r.members, Agents: r.agents}, nil
}

// dialAgent is the benchmark's agent dialer. It mirrors the backend's
// dialAgentWebSocketCtx minus the SSRF allowlist and the token-strength check.
func dialAgent(ctx context.Context, scrapeURL, path string, query url.Values) (*websocket.Conn, error) {
	u, err := url.Parse(scrapeURL)
	if err != nil {
		return nil, err
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return nil, fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	u.Path = path
	u.RawQuery = query.Encode()
	h := http.Header{}
	h.Set("X-Agent-Token", os.Getenv("AGENT_TOKEN"))
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, _, err := d.DialContext(ctx, u.String(), h)
	return conn, err
}

func runServer() error {
	agentURL := os.Getenv("AGENT_URL")
	if agentURL == "" {
		return fmt.Errorf("AGENT_URL is required")
	}
	names := containerNames()
	if len(names) == 0 {
		return fmt.Errorf("BENCH_CONTAINERS is required")
	}
	members := make([]logfanout.Member, 0, len(names))
	for _, n := range names {
		members = append(members, logfanout.Member{
			ID: n, Name: n, Workload: "bench", HostID: benchHost, HostName: "bench-agent",
		})
	}
	agents := map[string]logfanout.AgentInfo{
		benchHost: {ID: benchHost, Name: "bench-agent", Mode: "scrape", ScrapeURL: agentURL},
	}
	mgr, err := logfanout.NewManager(logfanout.Config{
		Resolver: staticResolver{members: members, agents: agents},
		Dial:     dialAgent,
		Logf:     log.Printf,
	})
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) { serveWS(mgr, w, r) })
	srv := &http.Server{Addr: "127.0.0.1:" + envStr("SERVER_PORT", "8099"), Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("listen: %v", err)
		}
	}()
	log.Printf("hub server up: %d containers, agent %s", len(names), agentURL)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, os.Interrupt)
	<-sig
	mgr.Close()
	return srv.Close()
}

// serveWS mirrors the browser route: subscribe, write each frame as one text
// message, and close the socket when the hub drops this subscriber.
func serveWS(mgr *logfanout.Manager, w http.ResponseWriter, r *http.Request) {
	tail, err := strconv.Atoi(r.URL.Query().Get("tail"))
	if err != nil || tail < 1 {
		tail = 1
	}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := mgr.Subscribe(ctx, logfanout.Spec{Key: specKey, Hosts: []string{benchHost}, Tail: tail})
	if err != nil {
		_ = ws.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"type":"error","message":%q}`, err.Error())))
		return
	}
	defer sub.Close()
	go func() {
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				cancel()
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case f, ok := <-sub.C:
			if !ok {
				_ = ws.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "slow consumer"),
					time.Now().Add(time.Second))
				return
			}
			_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := ws.WriteMessage(websocket.TextMessage, f.Data); err != nil {
				return
			}
		}
	}
}

// ---- client role ----

type sample struct {
	T     float64 // seconds since START
	Who   string
	RSSKB int64
	HWMKB int64
	Ticks int64 // utime + stime, clock ticks
}

func readProc(pid int) (rss, hwm, ticks int64, err error) {
	st, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, 0, 0, err
	}
	for _, line := range strings.Split(string(st), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "VmRSS:":
			rss, _ = strconv.ParseInt(f[1], 10, 64)
		case "VmHWM:":
			hwm, _ = strconv.ParseInt(f[1], 10, 64)
		}
	}
	sb, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, 0, 0, err
	}
	s := string(sb)
	// Fields after the ")" that closes the comm name start at field 3 (state).
	// utime is field 14 and stime field 15.
	f := strings.Fields(s[strings.LastIndex(s, ")")+2:])
	if len(f) < 13 {
		return 0, 0, 0, fmt.Errorf("short stat for %d", pid)
	}
	ut, _ := strconv.ParseInt(f[11], 10, 64)
	stt, _ := strconv.ParseInt(f[12], 10, 64)
	return rss, hwm, ut + stt, nil
}

func sampleLoop(pids map[string]int, start time.Time, stop <-chan struct{}, out *[]sample, done chan<- struct{}) {
	defer close(done)
	tk := time.NewTicker(time.Second)
	defer tk.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-tk.C:
			for who, pid := range pids {
				rss, hwm, ticks, err := readProc(pid)
				if err != nil {
					continue
				}
				*out = append(*out, sample{T: now.Sub(start).Seconds(), Who: who, RSSKB: rss, HWMKB: hwm, Ticks: ticks})
			}
		}
	}
}

type container struct {
	count    int64 // sequence lines delivered
	maxSeq   int64
	produced int64 // from the generator's done line
	hasDone  bool
}

type clientStats struct {
	frames        map[string]int64
	lines         int64
	late          int64
	droppedFrm    int64
	droppedLines  int64
	statusMsgs    []string
	perC          map[string]*container
	hist          []uint64
	histOver      int64
	latCount      int64
	latSumMS      float64
	latMaxMS      float64
	firstLineT    time.Time
	lastLineT     time.Time
	sources       int
	linesFrameMax int
	achieved      []float64
	disconnectS   float64 // seconds since START when the stream ended early, 0 if not
	err           string
}

func newStats() *clientStats {
	return &clientStats{frames: map[string]int64{}, perC: map[string]*container{}, hist: make([]uint64, histBuckets)}
}

type wireLine struct {
	C    string `json:"c"`
	T    string `json:"t"`
	S    string `json:"s"`
	M    string `json:"m"`
	Late bool   `json:"late"`
}

func parseSeq(m string) (int64, bool) {
	i := strings.Index(m, " seq=")
	if i < 0 {
		return 0, false
	}
	rest := m[i+5:]
	if j := strings.IndexByte(rest, ' '); j >= 0 {
		rest = rest[:j]
	}
	n, err := strconv.ParseInt(rest, 10, 64)
	return n, err == nil
}

func (s *clientStats) onFrame(data []byte, recv time.Time) {
	var env struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(data, &env) != nil {
		return
	}
	s.frames[env.Type]++
	switch env.Type {
	case "lines":
		var f struct {
			Lines []wireLine `json:"lines"`
		}
		if json.Unmarshal(data, &f) != nil {
			return
		}
		if len(f.Lines) > s.linesFrameMax {
			s.linesFrameMax = len(f.Lines)
		}
		for _, l := range f.Lines {
			if l.Late {
				s.late++
			}
			s.onLine(l, recv)
		}
	case "dropped":
		var f struct {
			N int64 `json:"n"`
		}
		_ = json.Unmarshal(data, &f)
		s.droppedFrm++
		s.droppedLines += f.N
	case "status":
		var f struct {
			Agent, State, Message string
		}
		_ = json.Unmarshal(data, &f)
		msg := f.State + ": " + f.Message
		if len(s.statusMsgs) < 20 && !contains(s.statusMsgs, msg) {
			s.statusMsgs = append(s.statusMsgs, msg)
		}
	case "sources":
		var f struct {
			Containers []json.RawMessage `json:"containers"`
		}
		_ = json.Unmarshal(data, &f)
		s.sources = len(f.Containers)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func (s *clientStats) onLine(l wireLine, recv time.Time) {
	c := s.perC[l.C]
	if c == nil {
		c = &container{}
		s.perC[l.C] = c
	}
	if strings.Contains(l.M, " done gen=") {
		var emitted int64
		var achieved float64
		for _, f := range strings.Fields(l.M) {
			if v, ok := strings.CutPrefix(f, "emitted="); ok {
				emitted, _ = strconv.ParseInt(v, 10, 64)
			}
			if v, ok := strings.CutPrefix(f, "achieved="); ok {
				achieved, _ = strconv.ParseFloat(v, 64)
			}
		}
		c.produced = emitted
		c.hasDone = true
		s.achieved = append(s.achieved, achieved)
		return
	}
	seq, ok := parseSeq(l.M)
	if !ok {
		return
	}
	s.lines++
	c.count++
	if seq > c.maxSeq {
		c.maxSeq = seq
	}
	sp := strings.IndexByte(l.M, ' ')
	if sp < 0 {
		return
	}
	ts, err := time.Parse(time.RFC3339Nano, l.M[:sp])
	if err != nil {
		return
	}
	if s.firstLineT.IsZero() || ts.Before(s.firstLineT) {
		s.firstLineT = ts
	}
	if ts.After(s.lastLineT) {
		s.lastLineT = ts
	}
	ms := float64(recv.Sub(ts).Nanoseconds()) / 1e6
	if ms < 0 {
		ms = 0
	}
	s.latCount++
	s.latSumMS += ms
	if ms > s.latMaxMS {
		s.latMaxMS = ms
	}
	idx := int(ms / histStepMS)
	if idx >= histBuckets {
		s.histOver++
	} else {
		s.hist[idx]++
	}
}

func (s *clientStats) pct(p float64) float64 {
	if s.latCount == 0 {
		return 0
	}
	target := uint64(math.Ceil(p * float64(s.latCount)))
	var cum uint64
	for i, v := range s.hist {
		cum += v
		if cum >= target {
			return float64(i+1) * histStepMS
		}
	}
	return 10000
}

func dialClient(wsURL string, tail int) (*websocket.Conn, error) {
	conn, _, err := websocket.DefaultDialer.Dial(fmt.Sprintf("%s?tail=%d", wsURL, tail), nil)
	return conn, err
}

// readStream reads frames until the deadline. A read error before the
// deadline means the hub dropped this client, and is recorded.
func readStream(conn *websocket.Conn, end time.Time, start time.Time, s *clientStats) {
	for {
		_ = conn.SetReadDeadline(end)
		_, msg, err := conn.ReadMessage()
		if err != nil {
			if time.Now().Before(end.Add(-50 * time.Millisecond)) {
				s.disconnectS = time.Since(start).Seconds()
				s.err = err.Error()
			}
			return
		}
		s.onFrame(msg, time.Now())
	}
}

// readRingReplay reads the first lines frame a new subscriber gets, which is
// the hub's ring buffer replay.
func readRingReplay(conn *websocket.Conn) (lines int, first, last time.Time, sources int) {
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	probe := newStats()
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return 0, time.Time{}, time.Time{}, 0
		}
		var env struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(msg, &env)
		probe.onFrame(msg, time.Now())
		if env.Type == "lines" {
			return int(probe.lines), probe.firstLineT, probe.lastLineT, probe.sources
		}
	}
}

func runClient() error {
	wsURL := envStr("CLIENT_WS_URL", "")
	if wsURL == "" {
		return fmt.Errorf("CLIENT_WS_URL is required")
	}
	start := time.Unix(0, envInt("START_NS", 0))
	dur := time.Duration(envInt("DURATION_S", 60)) * time.Second
	drain := time.Duration(envInt("DRAIN_S", 10)) * time.Second
	rate := envInt("RATE", 200)
	expect := envInt("EXPECT_CONTAINERS", 100)
	outDir := envStr("OUT_DIR", ".")

	pids := map[string]int{
		"server": int(envInt("SERVER_PID", 0)),
		"agent":  int(envInt("AGENT_PID", 0)),
		"client": os.Getpid(),
	}
	var samples []sample
	stop := make(chan struct{})
	sampled := make(chan struct{})
	// Sampling starts well before the window so the baseline is visible.
	go sampleLoop(pids, start, stop, &samples, sampled)

	if d := time.Until(start.Add(-3 * time.Second)); d > 0 {
		time.Sleep(d)
	}
	conn, err := dialClient(wsURL, 1)
	if err != nil {
		close(stop)
		<-sampled
		return fmt.Errorf("dial hub: %w", err)
	}
	st := newStats()
	end := start.Add(dur + drain)
	readStream(conn, end, start, st)
	_ = conn.Close()
	log.Printf("main stream done: lines=%d sources=%d frames=%v", st.lines, st.sources, st.frames)

	// Ring buffer probe: a second subscriber asks for the maximum tail.
	time.Sleep(time.Second)
	ringLines := 0
	var ringFirst, ringLast time.Time
	if rc, err := dialClient(wsURL, ringCap); err == nil {
		ringLines, ringFirst, ringLast, _ = readRingReplay(rc)
		_ = rc.Close()
	} else {
		log.Printf("ring probe dial failed: %v", err)
	}
	// Keep sampling a little after the run so the tail of the curves is visible.
	time.Sleep(2 * time.Second)
	close(stop)
	<-sampled

	sum := summarise(st, pids, samples, start, dur, rate, expect, ringLines, ringFirst, ringLast)
	return writeOutputs(outDir, sum, samples, st, start)
}

// ---- summary ----

type summary struct {
	Config struct {
		Containers   int64 `json:"containers"`
		RatePerSec   int64 `json:"rate_per_container"`
		DurationSec  int64 `json:"duration_s"`
		RingCapacity int   `json:"ring_capacity"`
	} `json:"config"`
	ProducedLines    int64    `json:"produced_lines"`
	ProducedSource   string   `json:"produced_source"`
	DeliveredLines   int64    `json:"delivered_lines"`
	MissingLines     int64    `json:"missing_lines"`
	DeliveredPct     float64  `json:"delivered_pct"`
	AchievedRateMin  float64  `json:"achieved_rate_min"`
	AchievedRateMax  float64  `json:"achieved_rate_max"`
	AchievedRateMean float64  `json:"achieved_rate_mean"`
	SourcesInFrame   int      `json:"sources_in_frame"`
	DroppedFrames    int64    `json:"dropped_frames"`
	DroppedLines     int64    `json:"dropped_lines_reported"`
	LateLines        int64    `json:"late_lines"`
	LatencyCount     int64    `json:"latency_samples"`
	LatencyP50MS     float64  `json:"latency_p50_ms"`
	LatencyP95MS     float64  `json:"latency_p95_ms"`
	LatencyP99MS     float64  `json:"latency_p99_ms"`
	LatencyMeanMS    float64  `json:"latency_mean_ms"`
	LatencyMaxMS     float64  `json:"latency_max_ms"`
	LatencyOverMS    int64    `json:"latency_over_10s"`
	MaxLinesPerFrame int      `json:"max_lines_per_frame"`
	DisconnectedAtS  float64  `json:"disconnected_at_s"`
	DisconnectError  string   `json:"disconnect_error,omitempty"`
	StatusMessages   []string `json:"status_messages,omitempty"`
	Ring             struct {
		Capacity    int     `json:"capacity"`
		ReplayLines int     `json:"replay_lines"`
		SpanSec     float64 `json:"span_s"`
	} `json:"ring"`
	Process map[string]procSummary `json:"process"`
}

type procSummary struct {
	RSSSteadyMiB float64 `json:"rss_steady_mib"`
	RSSMaxMiB    float64 `json:"rss_sampled_max_mib"`
	HWMPeakMiB   float64 `json:"vmhwm_peak_mib"`
	CPUAvgPct    float64 `json:"cpu_avg_pct"`
	CPUPeakPct   float64 `json:"cpu_peak_1s_pct"`
}

func summarise(st *clientStats, pids map[string]int, samples []sample, start time.Time, dur time.Duration,
	rate, expect int64, ringLines int, ringFirst, ringLast time.Time) summary {
	var sum summary
	sum.Config.Containers = expect
	sum.Config.RatePerSec = rate
	sum.Config.DurationSec = int64(dur.Seconds())
	sum.Config.RingCapacity = ringCap

	var produced int64
	var delivered int64
	var missing int64
	allDone := true
	for _, c := range st.perC {
		delivered += c.count
		if c.hasDone {
			produced += c.produced
		} else {
			allDone = false
		}
	}
	// Containers without a done line fall back to the nominal rate.
	if allDone && len(st.perC) > 0 {
		sum.ProducedSource = "generator done lines"
	} else {
		produced = expect * rate * int64(dur.Seconds())
		sum.ProducedSource = "nominal (done lines missing)"
	}
	for _, c := range st.perC {
		if c.hasDone {
			missing += c.produced - c.count
		}
	}
	sum.ProducedLines = produced
	sum.DeliveredLines = delivered
	sum.MissingLines = produced - delivered
	if produced > 0 {
		sum.DeliveredPct = 100 * float64(delivered) / float64(produced)
	}
	if n := len(st.achieved); n > 0 {
		sum.AchievedRateMin, sum.AchievedRateMax = st.achieved[0], st.achieved[0]
		var tot float64
		for _, a := range st.achieved {
			tot += a
			sum.AchievedRateMin = math.Min(sum.AchievedRateMin, a)
			sum.AchievedRateMax = math.Max(sum.AchievedRateMax, a)
		}
		sum.AchievedRateMean = tot / float64(n)
	}
	sum.SourcesInFrame = st.sources
	sum.DroppedFrames = st.droppedFrm
	sum.DroppedLines = st.droppedLines
	sum.LateLines = st.late
	sum.LatencyCount = st.latCount
	sum.LatencyP50MS = st.pct(0.50)
	sum.LatencyP95MS = st.pct(0.95)
	sum.LatencyP99MS = st.pct(0.99)
	if st.latCount > 0 {
		sum.LatencyMeanMS = st.latSumMS / float64(st.latCount)
	}
	sum.LatencyMaxMS = st.latMaxMS
	sum.LatencyOverMS = st.histOver
	sum.MaxLinesPerFrame = st.linesFrameMax
	sum.DisconnectedAtS = st.disconnectS
	sum.DisconnectError = st.err
	sum.StatusMessages = st.statusMsgs

	sum.Ring.Capacity = ringCap
	sum.Ring.ReplayLines = ringLines
	if !ringFirst.IsZero() && !ringLast.IsZero() {
		sum.Ring.SpanSec = ringLast.Sub(ringFirst).Seconds()
	}

	sum.Process = map[string]procSummary{}
	for who := range pids {
		sum.Process[who] = procStats(samples, who, start, dur)
	}
	return sum
}

const mib = 1024.0

func procStats(samples []sample, who string, start time.Time, dur time.Duration) procSummary {
	var ps procSummary
	var rss []float64
	var first, last *sample
	var prev *sample
	winEnd := dur.Seconds()
	for i := range samples {
		s := &samples[i]
		if s.Who != who {
			continue
		}
		if float64(s.HWMKB)/mib > ps.HWMPeakMiB {
			ps.HWMPeakMiB = float64(s.HWMKB) / mib
		}
		if float64(s.RSSKB)/mib > ps.RSSMaxMiB {
			ps.RSSMaxMiB = float64(s.RSSKB) / mib
		}
		if s.T >= 10 && s.T <= winEnd {
			rss = append(rss, float64(s.RSSKB)/mib)
		}
		if prev != nil && s.T > prev.T && s.T >= 0 && s.T <= winEnd+1 {
			pct := float64(s.Ticks-prev.Ticks) / clkTck / (s.T - prev.T) * 100
			if pct > ps.CPUPeakPct {
				ps.CPUPeakPct = pct
			}
		}
		if s.T >= 0 && first == nil {
			first = s
		}
		if s.T <= winEnd {
			last = s
		}
		prev = s
	}
	if len(rss) > 0 {
		sort.Float64s(rss)
		ps.RSSSteadyMiB = rss[len(rss)/2]
	}
	if first != nil && last != nil && last.T > first.T {
		ps.CPUAvgPct = float64(last.Ticks-first.Ticks) / clkTck / (last.T - first.T) * 100
	}
	return ps
}

func writeOutputs(dir string, sum summary, samples []sample, st *clientStats, start time.Time) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	js, err := json.MarshalIndent(sum, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(dir+"/summary.json", js, 0o644); err != nil {
		return err
	}
	var csv strings.Builder
	csv.WriteString("t_s,process,rss_kib,vmhwm_kib,cpu_ticks\n")
	for _, s := range samples {
		fmt.Fprintf(&csv, "%.0f,%s,%d,%d,%d\n", s.T, s.Who, s.RSSKB, s.HWMKB, s.Ticks)
	}
	if err := os.WriteFile(dir+"/samples.csv", []byte(csv.String()), 0o644); err != nil {
		return err
	}
	md := renderMarkdown(sum)
	if err := os.WriteFile(dir+"/summary.md", []byte(md), 0o644); err != nil {
		return err
	}
	fmt.Print(md)
	return nil
}

func renderMarkdown(s summary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### Consolidated logs load run\n\n")
	fmt.Fprintf(&b, "| Metric | Value |\n|---|---|\n")
	fmt.Fprintf(&b, "| Containers x rate x duration | %d x %d/s x %d s |\n", s.Config.Containers, s.Config.RatePerSec, s.Config.DurationSec)
	fmt.Fprintf(&b, "| Produced lines (%s) | %d |\n", s.ProducedSource, s.ProducedLines)
	fmt.Fprintf(&b, "| Delivered to client | %d (%.3f%%) |\n", s.DeliveredLines, s.DeliveredPct)
	fmt.Fprintf(&b, "| Missing (produced - delivered) | %d |\n", s.MissingLines)
	fmt.Fprintf(&b, "| Achieved generator rate per container (min / mean / max) | %.1f / %.1f / %.1f lines/s |\n", s.AchievedRateMin, s.AchievedRateMean, s.AchievedRateMax)
	fmt.Fprintf(&b, "| Sources in membership frame | %d |\n", s.SourcesInFrame)
	fmt.Fprintf(&b, "| Dropped markers (frames / lines reported) | %d / %d |\n", s.DroppedFrames, s.DroppedLines)
	fmt.Fprintf(&b, "| Late-marked lines | %d |\n", s.LateLines)
	fmt.Fprintf(&b, "| Latency p50 / p95 / p99 (ms, embedded ts to client receipt) | %.1f / %.1f / %.1f |\n", s.LatencyP50MS, s.LatencyP95MS, s.LatencyP99MS)
	fmt.Fprintf(&b, "| Latency mean / max (ms) | %.1f / %.1f |\n", s.LatencyMeanMS, s.LatencyMaxMS)
	fmt.Fprintf(&b, "| Latency samples above 10 s | %d |\n", s.LatencyOverMS)
	fmt.Fprintf(&b, "| Largest lines frame | %d lines |\n", s.MaxLinesPerFrame)
	fmt.Fprintf(&b, "| Ring replay (tail %d) | %d lines covering %.2f s |\n", s.Ring.Capacity, s.Ring.ReplayLines, s.Ring.SpanSec)
	if s.DisconnectedAtS > 0 {
		fmt.Fprintf(&b, "| Client disconnected early at | %.1f s (%s) |\n", s.DisconnectedAtS, s.DisconnectError)
	}
	fmt.Fprintf(&b, "\n| Process | RSS steady (MiB) | RSS sampled max (MiB) | VmHWM peak (MiB) | CPU avg (%%) | CPU 1 s peak (%%) |\n|---|---|---|---|---|---|\n")
	for _, who := range []string{"agent", "server", "client"} {
		p, ok := s.Process[who]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "| %s | %.1f | %.1f | %.1f | %.1f | %.1f |\n", who, p.RSSSteadyMiB, p.RSSMaxMiB, p.HWMPeakMiB, p.CPUAvgPct, p.CPUPeakPct)
	}
	if len(s.StatusMessages) > 0 {
		fmt.Fprintf(&b, "\nStatus messages seen:\n\n")
		for _, m := range s.StatusMessages {
			fmt.Fprintf(&b, "- %s\n", m)
		}
	}
	return b.String()
}
