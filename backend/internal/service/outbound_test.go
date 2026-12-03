package service

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Fake DNS server
//
// safeOutboundDialContext resolves through net.DefaultResolver, so the tests
// that exercise the DNS path install a Resolver{PreferGo: true} pointed at a
// loop-back UDP server answering from a static table. That keeps the lookup
// hermetic (no real DNS, no network) while still going through the production
// resolution + validation code path.
// ---------------------------------------------------------------------------

type fakeDNS struct {
	conn    *net.UDPConn
	answers map[string][]net.IP
}

func newFakeDNS(t *testing.T, answers map[string][]net.IP) *fakeDNS {
	t.Helper()

	pc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen fake DNS: %v", err)
	}
	d := &fakeDNS{conn: pc, answers: answers}

	go d.serve()
	t.Cleanup(func() { _ = pc.Close() })
	return d
}

// useFakeDNSFor makes the resolver used by safeOutboundDialContext consult the
// fake nameserver. net.DefaultResolver is restored after the test; the backend
// suite never runs these tests in parallel.
func useFakeDNSFor(t *testing.T, answers map[string][]net.IP) {
	t.Helper()

	server := newFakeDNS(t, answers)
	previous := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dialer := net.Dialer{Timeout: 2 * time.Second}
			return dialer.DialContext(ctx, "udp", server.conn.LocalAddr().String())
		},
	}
	t.Cleanup(func() { net.DefaultResolver = previous })
}

func (d *fakeDNS) serve() {
	buf := make([]byte, 512)
	for {
		n, peer, err := d.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if resp := d.respond(buf[:n]); resp != nil {
			_, _ = d.conn.WriteToUDP(resp, peer)
		}
	}
}

// respond builds a minimal DNS reply for an A query; every other query type is
// answered NXDOMAIN so the Go resolver only ever sees the addresses listed in
// the answer table.
func (d *fakeDNS) respond(query []byte) []byte {
	if len(query) < 13 {
		return nil
	}

	nameEnd := 12
	for nameEnd < len(query) && query[nameEnd] != 0 {
		if query[nameEnd] >= 0xc0 {
			nameEnd += 2
			break
		}
		nameEnd += 1 + int(query[nameEnd])
	}
	questionEnd := nameEnd + 1 + 4 // label terminator + qtype + qclass
	if questionEnd > len(query) {
		return nil
	}

	qtype := binary.BigEndian.Uint16(query[nameEnd+1 : nameEnd+3])
	ips := d.answers[strings.ToLower(dnsQuestionName(query[12:nameEnd]))]
	if qtype != 1 {
		ips = nil
	}

	var records []byte
	for _, ip := range ips {
		v4 := ip.To4()
		if v4 == nil {
			continue
		}
		records = append(records, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 1, 0, 4)
		records = append(records, v4...)
	}

	header := make([]byte, 12)
	binary.BigEndian.PutUint16(header[0:2], binary.BigEndian.Uint16(query[0:2]))
	header[2] = 0x81 // response, recursion available
	if len(ips) == 0 {
		header[3] = 3 // NXDOMAIN
	} else {
		header[3] = 0x80 // recursion available
	}
	binary.BigEndian.PutUint16(header[4:6], 1)                // QDCOUNT
	binary.BigEndian.PutUint16(header[6:8], uint16(len(ips))) // ANCOUNT

	reply := append(header, query[12:questionEnd]...)
	return append(reply, records...)
}

func dnsQuestionName(labels []byte) string {
	var name strings.Builder
	for i := 0; i < len(labels); {
		length := int(labels[i])
		if length == 0 {
			break
		}
		name.Write(labels[i+1 : i+1+length])
		name.WriteByte('.')
		i += 1 + length
	}
	return name.String()
}

// ---------------------------------------------------------------------------
// forbiddenOutboundIP
// ---------------------------------------------------------------------------

func TestForbiddenOutboundIPClassification(t *testing.T) {
	tests := []struct {
		name string
		ip   string
		want bool
	}{
		// Always refused: link-local, metadata, multicast, unspecified,
		// broadcast and anything that cannot be mapped to a real address.
		{name: "IPv4 link-local", ip: "169.254.1.1", want: true},
		{name: "IPv4 cloud metadata", ip: "169.254.169.254", want: true},
		{name: "AWS IPv6 metadata", ip: "fd00:ec2::254", want: true},
		{name: "IPv4 broadcast", ip: "255.255.255.255", want: true},
		{name: "IPv4 unspecified", ip: "0.0.0.0", want: true},
		{name: "IPv6 unspecified", ip: "::", want: true},
		{name: "IPv6 link-local", ip: "fe80::1", want: true},
		{name: "IPv4 multicast", ip: "224.0.0.1", want: true},
		{name: "IPv6 multicast", ip: "ff02::1", want: true},
		{name: "IPv4-mapped IPv6 metadata", ip: "::ffff:169.254.169.254", want: true},
		{name: "IPv4-mapped IPv6 broadcast", ip: "::ffff:255.255.255.255", want: true},

		// Deliberately reachable: webhook targets are legitimately internal
		// services (a LAN Slack bridge, a local collector, ...).
		{name: "IPv4 loopback allowed", ip: "127.0.0.1", want: false},
		{name: "IPv6 loopback allowed", ip: "::1", want: false},
		{name: "RFC1918 allowed", ip: "10.0.0.12", want: false},
		{name: "RFC1918 192.168 allowed", ip: "192.168.1.5", want: false},
		{name: "IPv6 ULA allowed", ip: "fd00::10", want: false},
		{name: "public IPv4 allowed", ip: "93.184.216.34", want: false},
		{name: "public IPv6 allowed", ip: "2606:2800:220:1:248:1893:25c8:1946", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip := net.ParseIP(tt.ip)
			if ip == nil {
				t.Fatalf("test bug: %q is not a valid IP", tt.ip)
			}
			if got := forbiddenOutboundIP(ip); got != tt.want {
				t.Fatalf("forbiddenOutboundIP(%s) = %v, want %v", tt.ip, got, tt.want)
			}
		})
	}
}

func TestForbiddenOutboundIPRejectsMalformedAddress(t *testing.T) {
	// netip cannot map a 12-byte slice; the guard must fail closed rather
	// than dial an address it cannot classify.
	if !forbiddenOutboundIP(net.IP(make([]byte, 12))) {
		t.Fatal("expected an unmappable address to be refused")
	}
	if !forbiddenOutboundIP(nil) {
		t.Fatal("expected a nil address to be refused")
	}
}

// ---------------------------------------------------------------------------
// Literal-IP fast path
// ---------------------------------------------------------------------------
func TestSafeOutboundDialContextRejectsForbiddenLiteralIPs(t *testing.T) {
	tests := []struct {
		name string
		addr string
	}{
		{name: "metadata IPv4", addr: "169.254.169.254:80"},
		{name: "AWS IPv6 metadata", addr: "[fd00:ec2::254]:443"},
		{name: "link-local", addr: "169.254.10.10:80"},
		{name: "unspecified", addr: "0.0.0.0:80"},
		{name: "broadcast", addr: "255.255.255.255:80"},
		{name: "multicast", addr: "224.0.0.250:80"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			conn, err := safeOutboundDialContext(ctx, "tcp", tt.addr)
			if conn != nil {
				_ = conn.Close()
				t.Fatalf("dialing %s returned a connection", tt.addr)
			}
			if err == nil || !strings.Contains(err.Error(), "not allowed") {
				t.Fatalf("dialing %s returned %v, want a rejection error", tt.addr, err)
			}
		})
	}
}

func TestSafeOutboundDialContextRejectsMalformedAddress(t *testing.T) {
	if _, err := safeOutboundDialContext(context.Background(), "tcp", "127.0.0.1"); err == nil {
		t.Fatal("expected an address without a port to be rejected")
	}
}

// ---------------------------------------------------------------------------
// Hostname path (DNS rebinding surface)
// ---------------------------------------------------------------------------

func TestOutboundHTTPClientRefusesHostnameResolvingToForbiddenAddress(t *testing.T) {
	const host = "webhook.internal.example"

	var hits atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer origin.Close()

	// 0.0.0.0 is refused by the guard, but a real dial of it lands on this
	// loopback server, so a hit proves the guard was skipped rather than the
	// dial merely failing for an unrelated reason.
	useFakeDNSFor(t, map[string][]net.IP{
		host + ".": {net.IPv4(0, 0, 0, 0)},
	})

	port := origin.Listener.Addr().(*net.TCPAddr).Port
	client := NewOutboundHTTPClient(3 * time.Second)
	resp, err := client.Get(fmt.Sprintf("http://%s:%d/hook", host, port))
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected the request to be refused, got a response")
	}
	if !strings.Contains(err.Error(), "forbidden address") {
		t.Fatalf("error = %v, want a forbidden-address rejection", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("the refused destination was still dialed (%d requests)", hits.Load())
	}
}

func TestOutboundHTTPClientRefusesMixedDNSAnswerWithMetadataAddress(t *testing.T) {
	const host = "mixed.internal.example"

	// One acceptable and one forbidden record: the whole answer must be
	// rejected, not silently downgraded to the acceptable record.
	useFakeDNSFor(t, map[string][]net.IP{
		host + ".": {net.ParseIP("127.0.0.1"), net.ParseIP("169.254.169.254")},
	})

	client := NewOutboundHTTPClient(3 * time.Second)
	resp, err := client.Get("http://" + host + "/hook")
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected a mixed public/metadata DNS answer to be refused")
	}
	if !strings.Contains(err.Error(), "169.254.169.254") {
		t.Fatalf("error = %v, want the forbidden address to be named", err)
	}
}

func TestOutboundHTTPClientDialsAllowedHostname(t *testing.T) {
	const host = "collector.internal.example"

	var path string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer origin.Close()

	useFakeDNSFor(t, map[string][]net.IP{
		host + ".": {net.IPv4(127, 0, 0, 1)},
	})

	port := origin.Listener.Addr().(*net.TCPAddr).Port
	client := NewOutboundHTTPClient(3 * time.Second)
	resp, err := client.Get(fmt.Sprintf("http://%s:%d/hook", host, port))
	if err != nil {
		t.Fatalf("expected an internal webhook target to be reachable: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", resp.StatusCode)
	}
	if path != "/hook" {
		t.Fatalf("path = %q, want /hook", path)
	}
}

// ---------------------------------------------------------------------------
// Redirect policy
// ---------------------------------------------------------------------------

func TestOutboundHTTPClientDoesNotFollowRedirects(t *testing.T) {
	var redirectTargetHits int

	redirectTarget := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		redirectTargetHits++
	}))
	defer redirectTarget.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", redirectTarget.URL)
		w.WriteHeader(http.StatusFound)
	}))
	defer origin.Close()

	client := NewOutboundHTTPClient(3 * time.Second)
	resp, err := client.Get(origin.URL + "/hook")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want the 302 to be surfaced to the caller", resp.StatusCode)
	}
	if redirectTargetHits != 0 {
		t.Fatalf("the redirect target was dialed %d times, redirects must never be followed", redirectTargetHits)
	}
}

// ---------------------------------------------------------------------------
// Client construction
// ---------------------------------------------------------------------------

func TestNewOutboundHTTPClientHardening(t *testing.T) {
	client := NewOutboundHTTPClient(7 * time.Second)

	if client.Timeout != 7*time.Second {
		t.Errorf("Timeout = %v, want 7s", client.Timeout)
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Transport = %T, want *http.Transport", client.Transport)
	}
	if transport.DialContext == nil {
		t.Fatal("Transport has no validating DialContext, so resolved IPs are never checked")
	}
	if client.CheckRedirect == nil {
		t.Fatal("Client has no CheckRedirect, so redirects would be followed")
	}
	if err := client.CheckRedirect(&http.Request{}, []*http.Request{{}}); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("CheckRedirect = %v, want http.ErrUseLastResponse", err)
	}
}
