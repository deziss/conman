package agent

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"conman-agent/pkg/protocol"
)

func TestAgentAPIAuth(t *testing.T) {
	tests := []struct {
		name       string
		setHeaders func(*http.Request)
		wantStatus int
	}{
		{
			name:       "missing token",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "wrong token",
			setHeaders: func(r *http.Request) {
				r.Header.Set("X-Agent-Token", "wrong")
			},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "correct token",
			setHeaders: func(r *http.Request) {
				r.Header.Set("X-Agent-Token", "shared-secret")
			},
			wantStatus: http.StatusNoContent,
		},
		{
			name: "correct bearer token",
			setHeaders: func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer shared-secret")
			},
			wantStatus: http.StatusNoContent,
		},
		{
			name: "incorrect second credential",
			setHeaders: func(r *http.Request) {
				r.Header.Set("X-Agent-Token", "shared-secret")
				r.Header.Set("Authorization", "Bearer wrong")
			},
			wantStatus: http.StatusUnauthorized,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nextCalled := false
			handler := agentAPIAuth("shared-secret", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				nextCalled = true
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(http.MethodGet, "/api/test", nil)
			if tt.setHeaders != nil {
				tt.setHeaders(req)
			}
			recorder := httptest.NewRecorder()

			handler.ServeHTTP(recorder, req)

			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, tt.wantStatus)
			}
			if nextCalled != (tt.wantStatus == http.StatusNoContent) {
				t.Fatalf("next handler called = %t, status = %d", nextCalled, recorder.Code)
			}
		})
	}
}

func TestScrapeHandlerProtectsAllAPIPathsAndKeepsHealthMinimal(t *testing.T) {
	a := &Agent{cfg: &Config{
		AgentID:     "sensitive-id",
		AgentName:   "sensitive-name",
		ServerToken: "shared-secret",
	}}
	handler := a.scrapeHandler()

	for _, path := range []string{"/api", "/api/unregistered", "/api/logs?id=container", "/prom/metrics"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("%s without token: status = %d, want %d", path, recorder.Code, http.StatusUnauthorized)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/unregistered", nil)
	req.Header.Set("X-Agent-Token", "shared-secret")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusNotFound {
		t.Errorf("authorized unknown API route: status = %d, want %d", recorder.Code, http.StatusNotFound)
	}

	req = httptest.NewRequest(http.MethodGet, "/health", nil)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("health status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if body := recorder.Body.String(); body != "{\"status\":\"ok\"}\n" {
		t.Fatalf("health body = %q, want minimal status response", body)
	}
	if strings.Contains(recorder.Body.String(), "sensitive-") {
		t.Fatal("health response leaked agent identity")
	}
}

func TestWebSocketOriginPolicy(t *testing.T) {
	tests := []struct {
		name           string
		target         string
		origin         string
		trustedOrigins []string
		wantAllowed    bool
	}{
		{
			name:        "same origin",
			target:      "https://agent.example/api/logs",
			origin:      "https://agent.example",
			wantAllowed: true,
		},
		{
			name:        "same origin default port",
			target:      "https://agent.example:443/api/logs",
			origin:      "https://agent.example",
			wantAllowed: true,
		},
		{
			name:        "foreign origin",
			target:      "https://agent.example/api/logs",
			origin:      "https://evil.example",
			wantAllowed: false,
		},
		{
			name:           "configured trusted origin",
			target:         "http://agent.internal/api/logs",
			origin:         "https://dashboard.example",
			trustedOrigins: []string{"https://dashboard.example"},
			wantAllowed:    true,
		},
		{
			name:        "no origin from authorized non-browser client",
			target:      "http://agent.internal/api/logs",
			wantAllowed: true,
		},
		{
			name:        "malformed origin",
			target:      "https://agent.example/api/logs",
			origin:      "null",
			wantAllowed: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			if strings.HasPrefix(tt.target, "https://") {
				req.TLS = &tls.ConnectionState{}
			}
			if got := websocketOriginAllowed(req, tt.trustedOrigins); got != tt.wantAllowed {
				t.Errorf("websocketOriginAllowed() = %t, want %t", got, tt.wantAllowed)
			}
		})
	}
}

func TestScrapeHandlerRejectsUnauthorizedWebSocketBeforeUpgrade(t *testing.T) {
	a := &Agent{cfg: &Config{ServerToken: "shared-secret"}}
	handler := a.scrapeHandler()

	req := httptest.NewRequest(http.MethodGet, "/api/logs?id=container", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized WebSocket status = %d, want %d", recorder.Code, http.StatusUnauthorized)
	}

	req = httptest.NewRequest(http.MethodGet, "http://agent.internal/api/logs?id=container", nil)
	req.Header.Set("X-Agent-Token", "shared-secret")
	req.Header.Set("Origin", "https://foreign.example")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("foreign-origin WebSocket status = %d, want %d", recorder.Code, http.StatusForbidden)
	}
}

func TestConfigValidateRequiresScrapeToken(t *testing.T) {
	base := &Config{Mode: ModeHybrid, ScrapeEnabled: true, ScrapeBindAddress: "127.0.0.1"}

	for _, tt := range []struct {
		name    string
		token   string
		wantErr bool
	}{
		{name: "missing", wantErr: true},
		{name: "known default", token: "Your-Agent-Token", wantErr: true},
		{name: "compose development token", token: "conman-dev-token", wantErr: true},
		{name: "compose agent token", token: "conman-agent-psk", wantErr: true},
		{name: "configured secret", token: "long-random-secret"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := *base
			cfg.ServerToken = tt.token
			if err := cfg.Validate(); (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %t", err, tt.wantErr)
			}
		})
	}
}

func TestConfigValidateTrustedOrigins(t *testing.T) {
	cfg := &Config{
		Mode:              ModeScrape,
		ScrapeEnabled:     true,
		ScrapeBindAddress: "127.0.0.1",
		ServerToken:       "configured-secret",
		TrustedOrigins: []string{
			"https://dashboard.example",
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid trusted origin rejected: %v", err)
	}

	cfg.TrustedOrigins = []string{"https://dashboard.example/path"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("trusted origin containing a path was accepted")
	}
}

func TestValidateServerTransport(t *testing.T) {
	tests := []struct {
		name      string
		serverURL string
		allowHTTP bool
		wantErr   bool
	}{
		{name: "https public endpoint", serverURL: "https://conman.example"},
		{name: "loopback development endpoint", serverURL: "http://localhost:8080"},
		{name: "ipv4 loopback endpoint", serverURL: "http://127.0.0.1:8080"},
		{name: "public http rejected", serverURL: "http://conman.example", wantErr: true},
		{name: "public ip http rejected even with opt-in", serverURL: "http://8.8.8.8", allowHTTP: true, wantErr: true},
		{name: "DNS host checked immediately before dialing", serverURL: "http://conman.example", allowHTTP: true},
		{name: "private http requires opt-in", serverURL: "http://10.2.3.4:8080", wantErr: true},
		{name: "private http with opt-in", serverURL: "http://10.2.3.4:8080", allowHTTP: true},
		{name: "local development domain with opt-in", serverURL: "http://agent.local:8080", allowHTTP: true},
		{name: "local development domain requires opt-in", serverURL: "http://agent.local:8080", wantErr: true},
		{name: "docker host alias with opt-in", serverURL: "http://host.docker.internal:8080", allowHTTP: true},
		{name: "docker host alias requires opt-in", serverURL: "http://host.docker.internal:8080", wantErr: true},
		{name: "metadata IP rejected even with opt-in", serverURL: "http://169.254.169.254", allowHTTP: true, wantErr: true},
		{name: "metadata HTTPS IP rejected", serverURL: "https://169.254.169.254", wantErr: true},
		{name: "unsupported scheme", serverURL: "ftp://conman.example", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateServerTransport(tt.serverURL, tt.allowHTTP)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateServerTransport() error = %v, wantErr %t", err, tt.wantErr)
			}
		})
	}
}

func TestInsecureDialRejectsPublicOrMixedDNSAnswers(t *testing.T) {
	tests := []struct {
		name      string
		host      string
		addresses []string
	}{
		{name: "local suffix resolving public", host: "agent.local", addresses: []string{"8.8.8.8"}},
		{name: "local suffix mixed answers", host: "agent.local", addresses: []string{"10.2.3.4", "8.8.8.8"}},
		{name: "docker alias resolving public", host: "host.docker.internal", addresses: []string{"1.1.1.1"}},
		{name: "docker alias mixed answers", host: "host.docker.internal", addresses: []string{"192.168.1.20", "1.1.1.1"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookupCalls := 0
			lookup := func(_ context.Context, host string) ([]net.IPAddr, error) {
				lookupCalls++
				if host != tt.host {
					t.Fatalf("lookup host = %q, want %q", host, tt.host)
				}
				return testIPAddrs(tt.addresses), nil
			}
			dialCalls := 0
			dial := func(context.Context, string, string) (net.Conn, error) {
				dialCalls++
				return nil, errors.New("unexpected dial")
			}

			pins := newServerAddressPins()
			dialContext := pinnedServerDialContext("http://"+tt.host+":8080", true, lookup, dial, pins)
			_, err := dialContext(context.Background(), "tcp", tt.host+":8080")
			if err == nil {
				t.Fatal("unsafe DNS answers were accepted")
			}
			if lookupCalls != 1 {
				t.Fatalf("DNS lookup calls = %d, want 1", lookupCalls)
			}
			if dialCalls != 0 {
				t.Fatalf("dial calls = %d, want 0 for unsafe DNS answers", dialCalls)
			}
			if got := serverAddressPinCount(pins); got != 0 {
				t.Fatalf("unsafe DNS answers created %d pins, want none", got)
			}
		})
	}
}

func TestInsecureDialPinsPrivateAddress(t *testing.T) {
	var dialAddress string
	lookup := func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host != "agent.local" {
			t.Fatalf("lookup host = %q, want agent.local", host)
		}
		return testIPAddrs([]string{"10.4.5.6"}), nil
	}
	dial := func(_ context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" {
			t.Errorf("dial network = %q, want tcp", network)
		}
		dialAddress = address
		clientConn, serverConn := net.Pipe()
		serverConn.Close()
		return clientConn, nil
	}

	dialContext := pinnedServerDialContext("http://agent.local:8080", true, lookup, dial, newServerAddressPins())
	conn, err := dialContext(context.Background(), "tcp", "agent.local:8080")
	if err != nil {
		t.Fatalf("pinned dial failed: %v", err)
	}
	conn.Close()
	if dialAddress != "10.4.5.6:8080" {
		t.Fatalf("dial target = %q, want resolved IP and port", dialAddress)
	}
}

func TestInsecureDialRejectsPrivateDNSRebinding(t *testing.T) {
	var lookupCalls atomic.Int32
	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		if lookupCalls.Add(1) == 1 {
			return testIPAddrs([]string{"10.4.5.6"}), nil
		}
		return testIPAddrs([]string{"10.4.5.7"}), nil
	}
	var dialAddressesMu sync.Mutex
	var dialAddresses []string
	dial := func(_ context.Context, _, address string) (net.Conn, error) {
		dialAddressesMu.Lock()
		dialAddresses = append(dialAddresses, address)
		dialAddressesMu.Unlock()
		clientConn, serverConn := net.Pipe()
		serverConn.Close()
		return clientConn, nil
	}
	pins := newServerAddressPins()
	dialContext := pinnedServerDialContext("http://agent.local:8080", true, lookup, dial, pins)

	conn, err := dialContext(context.Background(), "tcp", "agent.local:8080")
	if err != nil {
		t.Fatalf("initial private address dial failed: %v", err)
	}
	conn.Close()
	if _, err := dialContext(context.Background(), "tcp", "agent.local:8080"); err == nil {
		t.Fatal("private-to-private DNS rebinding was accepted")
	}

	dialAddressesMu.Lock()
	defer dialAddressesMu.Unlock()
	if len(dialAddresses) != 1 || dialAddresses[0] != "10.4.5.6:8080" {
		t.Fatalf("dial addresses = %v, want only the first pinned address", dialAddresses)
	}
	pinned, ok := serverAddressPin(pins, "agent.local", "8080")
	if !ok || !pinned.IP.Equal(net.ParseIP("10.4.5.6")) {
		t.Fatalf("process pin = %+v, exists %t; want 10.4.5.6", pinned, ok)
	}
}

func TestInsecureDialKeepsPinnedAddressWhenDNSOrderChanges(t *testing.T) {
	answers := [][]string{
		{"10.4.5.6", "10.4.5.7"},
		{"10.4.5.7", "10.4.5.6"},
		{"10.4.5.6", "10.4.5.7"},
	}
	var lookupCalls atomic.Int32
	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		index := int(lookupCalls.Add(1) - 1)
		return testIPAddrs(answers[index]), nil
	}
	var dialAddresses []string
	dial := func(_ context.Context, _, address string) (net.Conn, error) {
		dialAddresses = append(dialAddresses, address)
		clientConn, serverConn := net.Pipe()
		serverConn.Close()
		return clientConn, nil
	}
	pins := newServerAddressPins()
	dialContext := pinnedServerDialContext("http://agent.local:8080", true, lookup, dial, pins)

	for i := 0; i < len(answers); i++ {
		conn, err := dialContext(context.Background(), "tcp", "agent.local:8080")
		if err != nil {
			t.Fatalf("dial %d failed with valid pinned DNS answer: %v", i, err)
		}
		conn.Close()
	}
	if len(dialAddresses) != len(answers) {
		t.Fatalf("dial count = %d, want %d", len(dialAddresses), len(answers))
	}
	for i, address := range dialAddresses {
		if address != "10.4.5.6:8080" {
			t.Errorf("dial %d target = %q, want pinned address 10.4.5.6:8080", i, address)
		}
	}
}

func TestInsecureDialConcurrentFirstResolutionCreatesOneStablePin(t *testing.T) {
	pins := newServerAddressPins()
	lookupReady := sync.WaitGroup{}
	lookupReady.Add(2)
	var lookupCalls atomic.Int32
	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		index := lookupCalls.Add(1)
		lookupReady.Done()
		lookupReady.Wait()
		if index == 1 {
			return testIPAddrs([]string{"10.4.5.6"}), nil
		}
		return testIPAddrs([]string{"10.4.5.7"}), nil
	}
	var dialCalls atomic.Int32
	var dialAddressesMu sync.Mutex
	var dialAddresses []string
	dial := func(_ context.Context, _, address string) (net.Conn, error) {
		dialCalls.Add(1)
		dialAddressesMu.Lock()
		dialAddresses = append(dialAddresses, address)
		dialAddressesMu.Unlock()
		clientConn, serverConn := net.Pipe()
		serverConn.Close()
		return clientConn, nil
	}
	dialContext := pinnedServerDialContext("http://agent.local:8080", true, lookup, dial, pins)

	results := make(chan error, 2)
	for range 2 {
		go func() {
			conn, err := dialContext(context.Background(), "tcp", "agent.local:8080")
			if conn != nil {
				conn.Close()
			}
			results <- err
		}()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("concurrent resolutions returned errors %v and %v; want exactly one pinned winner", first, second)
	}
	if got := dialCalls.Load(); got != 1 {
		t.Fatalf("dial calls = %d, want one winner", got)
	}
	dialAddressesMu.Lock()
	if len(dialAddresses) != 1 {
		t.Fatalf("dial addresses = %v, want exactly one pinned target", dialAddresses)
	}
	pinned, ok := serverAddressPin(pins, "agent.local", "8080")
	if !ok || dialAddresses[0] != net.JoinHostPort(pinned.IP.String(), "8080") {
		t.Fatalf("dial target %v does not match process pin %+v", dialAddresses, pinned)
	}
	dialAddressesMu.Unlock()
}

func TestServerHTTPClientLookupFailureDoesNotDial(t *testing.T) {
	dialCalls := 0
	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return nil, errors.New("DNS unavailable")
	}
	dial := func(context.Context, string, string) (net.Conn, error) {
		dialCalls++
		return nil, errors.New("unexpected dial")
	}
	pins := newServerAddressPins()
	client := serverHTTPClientWithResolverAndPins(
		time.Second,
		"http://agent.local:8080",
		true,
		lookup,
		dial,
		pins,
	)
	req, err := http.NewRequest(http.MethodPost, "http://agent.local:8080/report", strings.NewReader("sensitive report"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Agent-Token", "shared-secret")

	_, err = client.Do(req)
	if err == nil {
		t.Fatal("request succeeded without DNS resolution")
	}
	if dialCalls != 0 {
		t.Fatalf("dial calls = %d, want 0 after failed lookup", dialCalls)
	}
	if got := serverAddressPinCount(pins); got != 0 {
		t.Fatalf("failed DNS lookup created %d pins, want none", got)
	}
}

func TestInsecureDialRejectsMetadataAddresses(t *testing.T) {
	metadataAddresses := []string{
		"169.254.169.254",
		"169.254.170.2",
		"169.254.0.23",
		"100.100.100.200",
		"fd00:ec2::254",
		"fd20:ce::254",
		"fe80::a9fe:a9fe",
		"fe80::a9fe:aa02",
		"::ffff:169.254.169.254",
	}
	for _, metadataIP := range metadataAddresses {
		t.Run(metadataIP, func(t *testing.T) {
			dialCalls := 0
			lookup := func(context.Context, string) ([]net.IPAddr, error) {
				return testIPAddrs([]string{metadataIP}), nil
			}
			dial := func(context.Context, string, string) (net.Conn, error) {
				dialCalls++
				return nil, errors.New("unexpected dial")
			}
			dialContext := pinnedServerDialContext("http://metadata.test:8080", true, lookup, dial, newServerAddressPins())
			_, err := dialContext(context.Background(), "tcp", "metadata.test:8080")
			if err == nil {
				t.Fatal("metadata address was accepted")
			}
			if dialCalls != 0 {
				t.Fatalf("dial calls = %d, want 0", dialCalls)
			}
		})
	}
}

func testIPAddrs(values []string) []net.IPAddr {
	addresses := make([]net.IPAddr, 0, len(values))
	for _, value := range values {
		addresses = append(addresses, net.IPAddr{IP: net.ParseIP(value)})
	}
	return addresses
}

func serverAddressPinCount(pins *serverAddressPins) int {
	pins.mu.Lock()
	defer pins.mu.Unlock()
	return len(pins.addresses)
}

func serverAddressPin(pins *serverAddressPins, host, port string) (net.IPAddr, bool) {
	pins.mu.Lock()
	defer pins.mu.Unlock()
	address, ok := pins.addresses[net.JoinHostPort(canonicalServerHost(host), port)]
	return cloneIPAddr(address), ok
}

func TestConfigValidateHTTPSForPush(t *testing.T) {
	cfg := &Config{
		Mode:        ModePush,
		PushEnabled: true,
		ServerURL:   "http://conman.example",
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "CONMAN_ALLOW_INSECURE_TRANSPORT") {
		t.Fatalf("Validate() error = %v, want actionable HTTPS guidance", err)
	}

	cfg.ServerURL = "http://localhost:8080"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("loopback development URL rejected: %v", err)
	}
}

func TestServerHTTPClientDoesNotFollowRedirects(t *testing.T) {
	var redirected atomic.Bool
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Store(true)
		if r.Header.Get("X-Agent-Token") != "" {
			t.Error("agent token was forwarded to redirect destination")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer destination.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	defer redirector.Close()

	req, err := http.NewRequest(http.MethodGet, redirector.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Agent-Token", "shared-secret")

	dialer := &net.Dialer{}
	client := serverHTTPClientWithResolverAndPins(
		time.Second,
		redirector.URL,
		false,
		lookupAllIPAddrs,
		dialer.DialContext,
		newServerAddressPins(),
	)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusFound)
	}
	if redirected.Load() {
		t.Fatal("HTTP client followed a redirect")
	}
}

func TestValidateTrivyImageReference(t *testing.T) {
	tests := []struct {
		name      string
		imageRef  string
		wantError bool
	}{
		{name: "missing image", wantError: true},
		{name: "mutable latest tag", imageRef: "aquasec/trivy:latest", wantError: true},
		{name: "mutable version tag", imageRef: "aquasec/trivy:0.60", wantError: true},
		{name: "invalid digest", imageRef: "aquasec/trivy:0.60@sha256:abcd", wantError: true},
		{name: "pinned digest", imageRef: "aquasec/trivy:0.60@sha256:" + strings.Repeat("a", 64)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateTrivyImageReference(tt.imageRef)
			if (err != nil) != tt.wantError {
				t.Fatalf("validateTrivyImageReference() error = %v, wantError %t", err, tt.wantError)
			}
		})
	}
}

func TestTrivyScanArgsOffline(t *testing.T) {
	pinned := "aquasec/trivy:0.68.2@sha256:" + strings.Repeat("a", 64)

	online := strings.Join(trivyScanArgs(pinned, "nginx:1.27", false), " ")
	if strings.Contains(online, "--offline-scan") || strings.Contains(online, "--skip-db-update") {
		t.Fatalf("online scan must not suppress database updates: %s", online)
	}
	if !strings.Contains(online, pinned) || !strings.HasSuffix(online, "nginx:1.27") {
		t.Fatalf("online scan argv wrong: %s", online)
	}

	off := strings.Join(trivyScanArgs(pinned, "nginx:1.27", true), " ")
	for _, flag := range []string{"--offline-scan", "--skip-db-update", "--skip-java-db-update"} {
		if !strings.Contains(off, flag) {
			t.Errorf("offline scan missing %s: %s", flag, off)
		}
	}
	// The socket mount and the pinned image must survive the refactor, and the
	// scanned reference has to stay the last argv so it cannot be read as a flag.
	if !strings.Contains(off, "-v /var/run/docker.sock:/var/run/docker.sock") {
		t.Errorf("offline scan lost the socket mount: %s", off)
	}
	if !strings.HasSuffix(off, "nginx:1.27") {
		t.Errorf("image reference must be last: %s", off)
	}
}

// scanCapableRuntime reports image scanning as supported so the handler reaches
// the Trivy image configuration check that sits behind the capability gate.
type scanCapableRuntime struct{ unsupportedRuntime }

func (scanCapableRuntime) Capabilities(context.Context) map[string]protocol.Capability {
	return map[string]protocol.Capability{protocol.CapImageScan: {Supported: true}}
}

func TestScanImageRejectsMutableTrivyImage(t *testing.T) {
	// The container-based scan path is only taken when a docker CLI exists, so
	// stub one: without it the handler correctly prefers the host trivy binary
	// and this check is never reached.
	fakeDockerOnPath(t)
	a := &Agent{cfg: &Config{TrivyImage: "aquasec/trivy:latest"}, runtime: scanCapableRuntime{}}
	req := httptest.NewRequest(http.MethodGet, "/api/images/scan?image=target", nil)
	recorder := httptest.NewRecorder()

	a.handleScanImage(recorder, req)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("scan status = %d, want %d", recorder.Code, http.StatusServiceUnavailable)
	}
	if !strings.Contains(recorder.Body.String(), "CONMAN_TRIVY_IMAGE") {
		t.Fatalf("scan error = %q, want actionable image configuration error", recorder.Body.String())
	}
}

func TestValidateImageReference(t *testing.T) {
	cases := []struct {
		ref       string
		wantError bool
	}{
		{ref: "nginx:latest"},
		{ref: "registry.example.com:5000/team/app@sha256:" + strings.Repeat("a", 64)},
		{ref: "alpine"},
		{ref: "", wantError: true},
		{ref: "sha256:abcdef1234567890"},
		{ref: "-fm", wantError: true},
		{ref: "--privileged", wantError: true},
		{ref: "nginx;rm -rf /", wantError: true},
		{ref: "nginx latest", wantError: true},
		{ref: "$(id)", wantError: true},
		{ref: "nginx:latest\n", wantError: true},
		{ref: strings.Repeat("a", 513), wantError: true},
	}
	for _, tc := range cases {
		err := validateImageReference(tc.ref)
		if (err != nil) != tc.wantError {
			t.Fatalf("validateImageReference(%q) error = %v, wantError %t", tc.ref, err, tc.wantError)
		}
	}
}

func TestScanImageRejectsLeadingDashImage(t *testing.T) {
	a := &Agent{cfg: &Config{TrivyImage: "aquasec/trivy:0.60@sha256:" + strings.Repeat("a", 64)}}
	for _, ref := range []string{"-d", "--privileged"} {
		req := httptest.NewRequest(http.MethodGet, "/api/images/scan?image="+ref, nil)
		recorder := httptest.NewRecorder()
		a.handleScanImage(recorder, req)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("scan(%q) status = %d, want %d", ref, recorder.Code, http.StatusBadRequest)
		}
	}
}

func TestValidatePsArgs(t *testing.T) {
	valid := []string{"aux", "name=nginx", "pid", "user.args"}
	invalid := []string{"", "-", "-ef", "-ofoo=bar", "--format=foo", "-eo pid;touch /tmp/pwned", "$(id)", "a|b", "-ef\n-x", "`id`", "a b"}
	for _, arg := range valid {
		if !validatePsArgs(arg) {
			t.Fatalf("validatePsArgs(%q) = false, want true", arg)
		}
	}
	for _, arg := range invalid {
		if validatePsArgs(arg) {
			t.Fatalf("validatePsArgs(%q) = true, want false", arg)
		}
	}
}

func TestContainerTopRejectsInjectionArgs(t *testing.T) {
	a := &Agent{cfg: &Config{}}
	for _, raw := range []string{"-eo=foo", "a;touch /tmp/x", "-ef&&id"} {
		req := httptest.NewRequest(http.MethodGet, "/api/containers/top?id=c1&ps_args="+url.QueryEscape(raw), nil)
		recorder := httptest.NewRecorder()
		a.handleContainerTop(recorder, req)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("top(%q) status = %d, want %d", raw, recorder.Code, http.StatusBadRequest)
		}
	}
}

func TestValidateShellArg(t *testing.T) {
	for _, ok := range []string{"", "auto", "/bin/sh", "/bin/bash", "/bin/ash", "/usr/bin/sh", "/usr/bin/bash", "sh", "bash"} {
		if !validateShellArg(ok) {
			t.Fatalf("validateShellArg(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"/bin/cat", "-c", "sh -c id", "/etc/passwd", "AUTO"} {
		if validateShellArg(bad) {
			t.Fatalf("validateShellArg(%q) = true, want false", bad)
		}
	}
}

// A replica the backend controller created is exempt from the conman- name
// rule, so a namespace starting with "conman" can still be scaled and replaced.
// Core Conman containers, unlabelled containers and core images stay protected.
func TestReplicaGroupContainerExemptFromNameRule(t *testing.T) {
	replica := func(name, image string, labels map[string]string) *protocol.Container {
		return &protocol.Container{Name: name, Image: image, Labels: labels}
	}
	labels := map[string]string{replicaGroupLabel: "web", replicaNamespaceLabel: "conman-it"}
	tests := []struct {
		name string
		info *protocol.Container
		want bool
	}{
		{"replica of a conman namespace", replica("conman-it-web-0", "busybox:1.36", labels), true},
		{"core container with no replica labels", replica("conman-server", "busybox:1.36", nil), false},
		{"group label without namespace label", replica("conman-it-web-0", "busybox:1.36", map[string]string{replicaGroupLabel: "web"}), false},
		{"replica running a conman core image", replica("conman-it-web-0", "conman-server:2.0", labels), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isReplicaGroupContainer(tc.info); got != tc.want {
				t.Fatalf("isReplicaGroupContainer(%+v) = %v, want %v", tc.info, got, tc.want)
			}
		})
	}
}
