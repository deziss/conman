package api

import (
	"errors"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// ---------------------------------------------------------------------------
// Test plumbing
// ---------------------------------------------------------------------------

var wsTestUpgrader = websocket.Upgrader{
	CheckOrigin: func(*http.Request) bool { return true },
}

// handlerFn runs against the upgraded server-side connection. hold is closed
// when the test finishes, so handlers can park on it and keep the socket live
// while assertions are made.
type handlerFn func(ws *websocket.Conn, hold <-chan struct{}) error

type wsTestServer struct {
	URL string
}

func newWSTestServer(t *testing.T, handler handlerFn) *wsTestServer {
	t.Helper()
	return startWSTestServer(t, nil, handler)
}

// startWSTestServer serves the endpoint on the given listener (or a fresh
// loopback one) so tests can wrap the transport.
func startWSTestServer(t *testing.T, ln net.Listener, handler handlerFn) *wsTestServer {
	t.Helper()

	if ln == nil {
		var err error
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
	}

	hold := make(chan struct{})
	srv := &wsTestServer{URL: "ws://" + ln.Addr().String() + "/ws"}
	httpServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := wsTestUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		_ = handler(ws, hold)
	})}

	go func() { _ = httpServer.Serve(ln) }()
	t.Cleanup(func() {
		close(hold)
		_ = httpServer.Close()
		_ = ln.Close()
	})
	return srv
}

// dialWS connects a real gorilla client to the test server.
func dialWS(t *testing.T, srv *wsTestServer) *websocket.Conn {
	t.Helper()

	conn, _, err := websocket.DefaultDialer.Dial(srv.URL, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", srv.URL, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// flakyWriteListener makes writes on already-accepted connections start failing
// while the TCP connection itself stays open. That is what is needed to exercise
// the "ping failed" branch: if the peer simply hung up instead, the client would
// notice the dead socket on its own and the test would prove nothing.
type flakyWriteListener struct {
	net.Listener
	failing atomic.Bool
}

func (l *flakyWriteListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &flakyWriteConn{Conn: conn, failing: &l.failing}, nil
}

func (l *flakyWriteListener) startFailingWrites() { l.failing.Store(true) }

type flakyWriteConn struct {
	net.Conn
	failing *atomic.Bool
}

func (c *flakyWriteConn) Write(p []byte) (int, error) {
	if c.failing.Load() {
		return 0, errors.New("injected write failure")
	}
	return c.Conn.Write(p)
}

// waitFor polls condition until it holds or the deadline passes.
func waitFor(timeout time.Duration, condition func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// countWithin reports how many items arrive on ch during the window.
func countWithin(ch chan struct{}, window time.Duration) int {
	deadline := time.After(window)
	count := 0
	for {
		select {
		case <-ch:
			count++
		case <-deadline:
			return count
		}
	}
}

// pongAndCount records every ping the server sends and answers it with a pong,
// the way a browser does.
func pongAndCount(client *websocket.Conn, pings chan struct{}) {
	client.SetPingHandler(func(appData string) error {
		select {
		case pings <- struct{}{}:
		default:
		}
		return client.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(5*time.Second))
	})
	go func() {
		for {
			if _, _, err := client.ReadMessage(); err != nil {
				return
			}
		}
	}()
}

// stopProtected calls stop and fails the test if it panics.
func stopProtected(t *testing.T, stop func()) {
	t.Helper()

	defer func() {
		if r := recover(); r != nil {
			t.Errorf("second stop() panicked: %v", r)
		}
	}()
	stop()
}

// ---------------------------------------------------------------------------
// wsConfigure
// ---------------------------------------------------------------------------

func TestWSConfigureEnforcesReadLimit(t *testing.T) {
	tests := []struct {
		name      string
		readLimit int64
		payload   int
		wantErr   bool
	}{
		{name: "exec input limit rejects one byte over", readLimit: wsReadLimitExecInput, payload: wsReadLimitExecInput + 1, wantErr: true},
		{name: "exec input limit accepts exactly the limit", readLimit: wsReadLimitExecInput, payload: wsReadLimitExecInput},
		{name: "exec input limit accepts small frames", readLimit: wsReadLimitExecInput, payload: 128},
		{name: "relay limit rejects one byte over", readLimit: wsReadLimitRelay, payload: wsReadLimitRelay + 1, wantErr: true},
		{name: "relay limit accepts frames an exec limit would reject", readLimit: wsReadLimitRelay, payload: wsReadLimitExecInput + 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reading := make(chan error, 1)
			srv := newWSTestServer(t, func(ws *websocket.Conn, _ <-chan struct{}) error {
				wsConfigure(ws, tt.readLimit)
				_, _, err := ws.ReadMessage()
				reading <- err
				return nil
			})
			client := dialWS(t, srv)

			if err := client.WriteMessage(websocket.TextMessage, make([]byte, tt.payload)); err != nil {
				t.Fatalf("client write: %v", err)
			}

			select {
			case err := <-reading:
				if tt.wantErr {
					if !errors.Is(err, websocket.ErrReadLimit) {
						t.Fatalf("server read error = %v, want %v", err, websocket.ErrReadLimit)
					}
				} else if err != nil {
					t.Fatalf("server rejected an in-limit message: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("server never processed the message")
			}
		})
	}
}

// ---------------------------------------------------------------------------
// wsKeepalive
// ---------------------------------------------------------------------------

func TestWSKeepalivePongRefreshesReadDeadline(t *testing.T) {
	// Timings are deliberately loose: the assertion is only "the read outlived
	// the pong timeout", which holds with a wide margin and fails immediately
	// (not flakily) if the pong handler stops refreshing the deadline.
	const (
		pingInterval = 20 * time.Millisecond
		pongTimeout  = 500 * time.Millisecond
		initialDelay = 100 * time.Millisecond
	)

	done := make(chan time.Duration, 1)

	// Mirrors the exec handler: keepalive plus a ReadMessage loop that relies on
	// incoming pongs to stay alive.
	srv := newWSTestServer(t, func(ws *websocket.Conn, _ <-chan struct{}) error {
		stop := wsKeepalive(ws, pingInterval, pongTimeout)
		defer stop()

		_ = ws.SetReadDeadline(time.Now().Add(initialDelay))
		start := time.Now()
		_, _, err := ws.ReadMessage()
		if err == nil {
			done <- -1
			return nil
		}
		done <- time.Since(start)
		return nil
	})
	// gorilla only answers protocol pings from its read loop, like a browser
	// does, so pump the client socket.
	client := dialWS(t, srv)
	pongAndCount(client, make(chan struct{}, 256))

	// The read should only end once the peer is really gone, well after the
	// initial read deadline has come and gone many times over.
	time.AfterFunc(pongTimeout*2, func() { _ = client.Close() })

	var elapsed time.Duration
	select {
	case elapsed = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("server read never returned")
	}

	if elapsed < 0 {
		t.Fatal("expected the read to fail once the client went away, got a clean message")
	}
	if elapsed < pongTimeout {
		t.Fatalf("read deadline expired after %v despite incoming pongs (initial deadline %v, pong timeout %v)",
			elapsed, initialDelay, pongTimeout)
	}
}

func TestWSKeepaliveStopIsIdempotentAndStopsPinging(t *testing.T) {
	const pingInterval = 20 * time.Millisecond

	pings := make(chan struct{}, 256)
	stopped := make(chan func(), 1)

	srv := newWSTestServer(t, func(ws *websocket.Conn, hold <-chan struct{}) error {
		stop := wsKeepalive(ws, pingInterval, time.Hour)
		stopped <- stop
		<-hold
		return nil
	})
	client := dialWS(t, srv)
	pongAndCount(client, pings)

	select {
	case <-pings:
	case <-time.After(10 * time.Second):
		t.Fatal("no ping received while the keepalive was running")
	}

	stop := <-stopped
	stop()
	stopProtected(t, stop) // a second call must be a no-op, not a close-of-closed panic

	// Let anything already in flight land, drain it, then require silence.
	time.Sleep(3 * pingInterval)
	for len(pings) > 0 {
		<-pings
	}
	if got := countWithin(pings, 10*pingInterval); got != 0 {
		t.Fatalf("keepalive sent %d more pings after stop()", got)
	}
}

func TestWSKeepaliveStopTerminatesPingGoroutine(t *testing.T) {
	stopThenRequireNoGoroutineLeak(t, func(ws *websocket.Conn) func() {
		return wsKeepalive(ws, 20*time.Millisecond, time.Hour)
	})
}

// ---------------------------------------------------------------------------
// wsPingCloser
// ---------------------------------------------------------------------------

func TestWSPingCloserStopIsIdempotentAndStopsPinging(t *testing.T) {
	const pingInterval = 20 * time.Millisecond

	pings := make(chan struct{}, 256)
	stopped := make(chan func(), 1)

	srv := newWSTestServer(t, func(ws *websocket.Conn, hold <-chan struct{}) error {
		stop := wsPingCloser(ws, pingInterval)
		stopped <- stop
		<-hold
		return nil
	})
	client := dialWS(t, srv)
	pongAndCount(client, pings)

	select {
	case <-pings:
	case <-time.After(10 * time.Second):
		t.Fatal("no ping received while the ping-closer was running")
	}

	stop := <-stopped
	stop()
	stopProtected(t, stop)

	time.Sleep(3 * pingInterval)
	for len(pings) > 0 {
		<-pings
	}
	if got := countWithin(pings, 10*pingInterval); got != 0 {
		t.Fatalf("ping-closer sent %d more pings after stop()", got)
	}
}

func TestWSPingCloserStopTerminatesPingGoroutine(t *testing.T) {
	stopThenRequireNoGoroutineLeak(t, func(ws *websocket.Conn) func() {
		return wsPingCloser(ws, 20*time.Millisecond)
	})
}

// TestWSPingCloserFailedPingClosesConnection is the point of wsPingCloser: on a
// send-only stream nothing else ever notices a dead peer, so a failed ping must
// tear the socket down. The write failure is injected at the transport while the
// TCP connection stays open, so a close from production code is the only thing
// that can possibly unblock the client's read.
func TestWSPingCloserFailedPingClosesConnection(t *testing.T) {
	ln := &flakyWriteListener{Listener: mustTCPListener(t)}

	srv := startWSTestServer(t, ln, func(ws *websocket.Conn, hold <-chan struct{}) error {
		stop := wsPingCloser(ws, 20*time.Millisecond)
		defer stop()
		<-hold
		return nil
	})
	client := dialWS(t, srv)

	// The handshake is done; every later server write now fails, keepalive
	// pings included.
	ln.startFailingWrites()

	// A ping that was already on the wire can still land, so keep reading until
	// the socket dies. Without the close it never does and the read simply hits
	// its deadline, which is exactly the wedged-stream bug the helper prevents.
	client.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		_, _, err := client.ReadMessage()
		if err != nil {
			if os.IsTimeout(err) {
				t.Fatalf("client read timed out instead of the socket being closed: %v", err)
			}
			return
		}
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// stopThenRequireNoGoroutineLeak starts `start` on several connections, stops
// every one of them twice, and requires the helper goroutines to have exited.
func stopThenRequireNoGoroutineLeak(t *testing.T, start func(ws *websocket.Conn) func()) {
	t.Helper()

	const conns = 10

	var (
		mu    sync.Mutex
		stops []func()
	)

	srv := newWSTestServer(t, func(ws *websocket.Conn, hold <-chan struct{}) error {
		stop := start(ws)
		mu.Lock()
		stops = append(stops, stop)
		mu.Unlock()
		<-hold
		return nil
	})

	for i := 0; i < conns; i++ {
		dialWS(t, srv)
	}

	if !waitFor(10*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(stops) == conns
	}) {
		mu.Lock()
		got := len(stops)
		mu.Unlock()
		t.Fatalf("only %d of %d handlers started", got, conns)
	}

	// Give the helper goroutines a chance to exist before sampling.
	time.Sleep(200 * time.Millisecond)
	runtime.GC()
	withHelpers := runtime.NumGoroutine()

	mu.Lock()
	collected := append([]func(){}, stops...)
	mu.Unlock()

	for _, stop := range collected {
		stop()
		stopProtected(t, stop)
	}

	// Parked handlers stay parked for the whole test, so a drop of `conns` can
	// only come from the keepalive goroutines returning.
	if !waitFor(10*time.Second, func() bool {
		return runtime.NumGoroutine() <= withHelpers-conns
	}) {
		runtime.GC()
		t.Fatalf("stop() leaked goroutines: %d goroutines while running, still %d after stopping all %d helpers",
			withHelpers, runtime.NumGoroutine(), conns)
	}
}

func mustTCPListener(t *testing.T) net.Listener {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return ln
}
