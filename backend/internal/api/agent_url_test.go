package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestValidateAgentScrapeURL(t *testing.T) {
	tests := []struct {
		name       string
		raw        string
		allowlist  string
		allowHTTP  bool
		wantErr    bool
		wantScheme string
	}{
		{name: "allowlisted HTTPS", raw: "https://agent.example.test:5073", allowlist: "agent.example.test", wantScheme: "https"},
		{name: "HTTP denied by default", raw: "http://agent.example.test:5073", allowlist: "agent.example.test", wantErr: true},
		{name: "opted-in private HTTP", raw: "http://10.2.3.4:5073", allowlist: "10.2.3.4", allowHTTP: true, wantScheme: "http"},
		{name: "public arbitrary host", raw: "https://arbitrary.example.test", allowlist: "agent.example.test", wantErr: true},
		{name: "loopback", raw: "https://127.0.0.1:5073", allowlist: "127.0.0.1", wantErr: true},
		{name: "IPv6 loopback", raw: "https://[::1]:5073", allowlist: "::1", wantErr: true},
		{name: "link local", raw: "https://[fe80::1]:5073", allowlist: "fe80::1", wantErr: true},
		{name: "metadata IP", raw: "https://169.254.169.254", allowlist: "169.254.169.254", wantErr: true},
		{name: "userinfo", raw: "https://user:pass@agent.example.test", allowlist: "agent.example.test", wantErr: true},
		{name: "query", raw: "https://agent.example.test?token=secret", allowlist: "agent.example.test", wantErr: true},
		{name: "unsupported scheme", raw: "ftp://agent.example.test", allowlist: "agent.example.test", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := validateAgentScrapeURL(tt.raw, tt.allowlist, tt.allowHTTP)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateAgentScrapeURL() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && got.Scheme != tt.wantScheme {
				t.Fatalf("scheme = %q, want %q", got.Scheme, tt.wantScheme)
			}
		})
	}
}

func TestAgentHostAllowed(t *testing.T) {
	tests := []struct {
		name      string
		host      string
		allowlist string
		want      bool
	}{
		{name: "exact hostname", host: "agent.example.test", allowlist: "agent.example.test", want: true},
		{name: "unlisted hostname", host: "other.example.test", allowlist: "agent.example.test", want: false},
		{name: "suffix spoof", host: "agent.example.test.evil.test", allowlist: "agent.example.test", want: false},
		{name: "prefix spoof", host: "evil-agent.example.test", allowlist: "agent.example.test", want: false},
		{name: "second entry matches", host: "agent-02", allowlist: "agent-01, agent-02 ,agent-03", want: true},
		// A CIDR authorizes addresses, never names.
		{name: "hostname against CIDR-only allowlist", host: "any.host.test", allowlist: "10.0.0.0/8", want: false},
		{name: "address inside CIDR", host: "10.1.2.3", allowlist: "10.0.0.0/8", want: true},
		{name: "address outside CIDR", host: "11.1.2.3", allowlist: "10.0.0.0/8", want: false},
		{name: "IPv6 inside CIDR", host: "fd00::5", allowlist: "fd00::/64", want: true},
		{name: "mixed allowlist keeps hostname entry", host: "agent-01", allowlist: "10.0.0.0/8,agent-01", want: true},
		{name: "mixed allowlist still rejects unknown name", host: "agent-99", allowlist: "10.0.0.0/8,agent-01", want: false},
		{name: "case insensitive", host: "AGENT-01.Example.TEST", allowlist: "agent-01.example.test", want: true},
		{name: "empty allowlist", host: "agent-01", allowlist: "", want: false},
		{name: "blank entries ignored", host: "agent-01", allowlist: ",,agent-01,", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := agentHostAllowed(tt.host, tt.allowlist); got != tt.want {
				t.Errorf("agentHostAllowed(%q, %q) = %v, want %v", tt.host, tt.allowlist, got, tt.want)
			}
		})
	}
}

// A CIDR-only allowlist must not turn registration into an open redirect: the
// hostname check happens before resolution, so an unlisted name is refused even
// though a later address check would have applied the prefix.
func TestValidateAgentScrapeURLRejectsUnlistedHostnameWithCIDRAllowlist(t *testing.T) {
	if _, err := validateAgentScrapeURL("https://metrics.internal.test:5073", "10.0.0.0/8", false); err == nil {
		t.Fatal("expected unlisted hostname to be rejected by a CIDR-only allowlist")
	}
	if _, err := validateAgentScrapeURL("https://10.1.2.3:5073", "10.0.0.0/8", false); err != nil {
		t.Fatalf("address inside the allowlisted prefix should be accepted: %v", err)
	}
}

func TestBuildAgentTargetURLRemovesCredentialQueryParameters(t *testing.T) {
	target, err := buildAgentTargetURL(
		"https://agent.example.test:5073",
		"/api/logs?id=container-1",
		url.Values{
			"token":        {"dashboard-jwt"},
			"X-Master-Key": {"master-secret"},
			"api_key":      {"api-secret"},
			"tail":         {"100"},
		},
		"agent.example.test",
		false,
	)
	if err != nil {
		t.Fatal(err)
	}
	if target.Scheme != "https" {
		t.Fatalf("scheme = %q, want https", target.Scheme)
	}
	query := target.Query()
	if query.Get("id") != "container-1" || query.Get("tail") != "100" {
		t.Fatalf("safe query parameters missing: %v", query)
	}
	for _, key := range []string{"token", "X-Master-Key", "api_key"} {
		if query.Has(key) {
			t.Errorf("credential query key %q was forwarded", key)
		}
	}
}

func TestAgentDialerPinsAndFiltersDNSAnswers(t *testing.T) {
	t.Run("metadata answer rejected before dial", func(t *testing.T) {
		dialCalled := false
		dial := newAgentDialContext(
			"agent.example.test",
			"https",
			false,
			func(context.Context, string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("169.254.169.254")}, nil
			},
			func(context.Context, string, string) (net.Conn, error) {
				dialCalled = true
				return nil, errors.New("unexpected dial")
			},
		)
		if _, err := dial(context.Background(), "tcp", "agent.example.test:5073"); err == nil {
			t.Fatal("expected metadata destination to be rejected")
		}
		if dialCalled {
			t.Fatal("metadata address was dialed")
		}
	})

	t.Run("HTTP allowed only to private address after opt-in", func(t *testing.T) {
		var dialAddress string
		dial := newAgentDialContext(
			"agent.internal",
			"http",
			true,
			func(context.Context, string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("10.2.3.4")}, nil
			},
			func(_ context.Context, _, address string) (net.Conn, error) {
				dialAddress = address
				return nil, errors.New("captured")
			},
		)
		if _, err := dial(context.Background(), "tcp", "agent.internal:5073"); err == nil {
			t.Fatal("expected captured dial error")
		}
		if dialAddress != "10.2.3.4:5073" {
			t.Fatalf("dialed %q, expected pinned private address", dialAddress)
		}
	})

	t.Run("HTTP cannot reach public address even when opted in", func(t *testing.T) {
		dial := newAgentDialContext(
			"agent.example.test",
			"http",
			true,
			func(context.Context, string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("8.8.8.8")}, nil
			},
			func(context.Context, string, string) (net.Conn, error) {
				t.Fatal("public HTTP destination must not be dialed")
				return nil, nil
			},
		)
		if _, err := dial(context.Background(), "tcp", "agent.example.test:80"); err == nil {
			t.Fatal("expected public HTTP destination to be rejected")
		}
	})

	t.Run("WebSocket cannot reach public address even when opted in", func(t *testing.T) {
		dial := newAgentDialContext(
			"agent.example.test",
			"ws",
			true,
			func(context.Context, string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("8.8.8.8")}, nil
			},
			func(context.Context, string, string) (net.Conn, error) {
				t.Fatal("public WebSocket destination must not be dialed")
				return nil, nil
			},
		)
		if _, err := dial(context.Background(), "tcp", "agent.example.test:80"); err == nil {
			t.Fatal("expected public WebSocket destination to be rejected")
		}
	})
}

func TestAgentHTTPSClientUsesDefaultCertificateVerification(t *testing.T) {
	target, err := url.Parse("https://agent.example.test:5073")
	if err != nil {
		t.Fatal(err)
	}
	client := newAgentHTTPClient(target, "agent.example.test", false, time.Second, time.Second)
	defer client.CloseIdleConnections()

	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", client.Transport)
	}
	if transport.TLSClientConfig != nil && transport.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("agent HTTPS transport must never disable certificate verification")
	}
}
