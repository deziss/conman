package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestScrapeListenerRequiresTLSOffLoopback(t *testing.T) {
	tests := []struct {
		name        string
		bindAddress string
		certFile    string
		keyFile     string
		wantErr     bool
	}{
		{name: "loopback IPv4 may use HTTP", bindAddress: "127.0.0.1"},
		{name: "loopback IPv6 may use HTTP", bindAddress: "::1"},
		{name: "localhost may use HTTP", bindAddress: "localhost"},
		{name: "wildcard HTTP rejected", bindAddress: "", wantErr: true},
		{name: "all interface IPv4 HTTP rejected", bindAddress: "0.0.0.0", wantErr: true},
		{name: "public bind HTTP rejected", bindAddress: "192.0.2.10", wantErr: true},
		{name: "partial TLS pair rejected", bindAddress: "127.0.0.1", certFile: "cert.pem", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateScrapeListener(tt.bindAddress, tt.certFile, tt.keyFile)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateScrapeListener() error = %v, wantErr %t", err, tt.wantErr)
			}
		})
	}
}

func TestScrapeListenerValidatesTLSFiles(t *testing.T) {
	certA, keyA := writeTestTLSFiles(t)
	_, keyB := writeTestTLSFiles(t)

	tests := []struct {
		name     string
		certFile string
		keyFile  string
		wantErr  bool
	}{
		{name: "missing certificate", certFile: "missing-cert.pem", keyFile: keyA, wantErr: true},
		{name: "mismatched certificate and key", certFile: certA, keyFile: keyB, wantErr: true},
		{name: "valid certificate and key", certFile: certA, keyFile: keyA},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateScrapeListener("0.0.0.0", tt.certFile, tt.keyFile)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateScrapeListener() error = %v, wantErr %t", err, tt.wantErr)
			}
		})
	}
}

func TestScrapeListenerPrivatePlaintextRequiresOptIn(t *testing.T) {
	tests := []struct {
		name      string
		bind      string
		allow     bool
		wantError bool
	}{
		{name: "loopback", bind: "127.0.0.1", wantError: false},
		{name: "wildcard denied without opt in", bind: "0.0.0.0", wantError: true},
		{name: "wildcard private opt in", bind: "0.0.0.0", allow: true, wantError: false},
		{name: "private IPv4 opt in", bind: "10.20.30.40", allow: true, wantError: false},
		{name: "public IPv4 denied even with opt in", bind: "192.0.2.10", allow: true, wantError: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateScrapeListener(tt.bind, "", "", tt.allow)
			if (err != nil) != tt.wantError {
				t.Fatalf("validateScrapeListener() error = %v, wantError %t", err, tt.wantError)
			}
		})
	}
}

func TestConfigValidateRequiresTLSForExposedScrapeAPI(t *testing.T) {
	cfg := &Config{
		Mode:          ModeScrape,
		ScrapeEnabled: true,
		ServerToken:   "configured-secret",
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("wildcard plaintext scrape listener was accepted")
	}

	cfg.ScrapeBindAddress = "127.0.0.1"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("loopback development listener rejected: %v", err)
	}

	cfg.ScrapeBindAddress = "0.0.0.0"
	cfg.ScrapeAllowInsecurePlaintext = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("explicit private-network plaintext listener rejected: %v", err)
	}
}

func TestScrapeServerServesHTTPS(t *testing.T) {
	certFile, keyFile := writeTestTLSFiles(t)
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("could not load test certificate into trust pool")
	}

	portProbe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := portProbe.Addr().(*net.TCPAddr).Port
	if err := portProbe.Close(); err != nil {
		t.Fatal(err)
	}

	a := &Agent{cfg: &Config{
		ServerToken:       "configured-secret",
		ScrapeBindAddress: "127.0.0.1",
		ScrapePort:        port,
		TLSCert:           certFile,
		TLSKey:            keyFile,
	}}
	ctx, cancel := context.WithCancel(context.Background())
	serverDone := make(chan struct{})
	go func() {
		a.runScrapeServer(ctx)
		close(serverDone)
	}()
	t.Cleanup(func() {
		cancel()
		a.mu.RLock()
		server := a.httpServer
		a.mu.RUnlock()
		if server != nil {
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Second)
			defer shutdownCancel()
			_ = server.Shutdown(shutdownCtx)
		}
	})

	client := &http.Client{
		Timeout: time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
				RootCAs:    roots,
			},
		},
	}
	defer client.CloseIdleConnections()

	requestURL := fmt.Sprintf("https://127.0.0.1:%d/api/unregistered", port)
	deadline := time.Now().Add(2 * time.Second)
	for {
		resp, requestErr := client.Get(requestURL)
		if requestErr == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("HTTPS API status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("HTTPS scrape listener did not become ready: %v", requestErr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Second)
	defer shutdownCancel()
	a.mu.RLock()
	server := a.httpServer
	a.mu.RUnlock()
	if server == nil {
		t.Fatal("scrape HTTP server was not initialized")
	}
	if err := server.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("shutdown TLS listener: %v", err)
	}
	select {
	case <-serverDone:
	case <-time.After(time.Second):
		t.Fatal("scrape server did not stop")
	}
}

func TestPinnedHTTPSPreservesHostAndServerName(t *testing.T) {
	certFile, keyFile := writeTestTLSFiles(t)
	certPair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("could not load test certificate into trust pool")
	}

	type requestInfo struct {
		host       string
		serverName string
	}
	received := make(chan requestInfo, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- requestInfo{host: r.Host, serverName: r.TLS.ServerName}
		w.WriteHeader(http.StatusNoContent)
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certPair}}
	server.StartTLS()
	defer server.Close()

	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	serverURL := "https://agent.local:" + port
	lookup := func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host != "agent.local" {
			t.Fatalf("lookup host = %q, want agent.local", host)
		}
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	}
	dialer := &net.Dialer{}
	client := serverHTTPClientWithResolver(time.Second, serverURL, false, lookup, dialer.DialContext)
	clientTransport := client.Transport.(*http.Transport)
	clientTransport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	defer client.CloseIdleConnections()

	resp, err := client.Get(serverURL + "/report")
	if err != nil {
		t.Fatalf("HTTPS request failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}
	info := <-received
	if info.host != "agent.local:"+port {
		t.Errorf("HTTP Host = %q, want original hostname and port", info.host)
	}
	if info.serverName != "agent.local" {
		t.Errorf("TLS SNI = %q, want original hostname", info.serverName)
	}
}

func writeTestTLSFiles(t *testing.T) (string, string) {
	t.Helper()

	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost", "agent.local"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		t.Fatalf("create test certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatalf("marshal test key: %v", err)
	}

	certFile := writeTestFile(t, ".agent-test-cert-*.pem", pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: certDER,
	}))
	keyFile := writeTestFile(t, ".agent-test-key-*.pem", pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: keyDER,
	}))
	return certFile, keyFile
}

func writeTestFile(t *testing.T, pattern string, data []byte) string {
	t.Helper()

	file, err := os.CreateTemp(".", pattern)
	if err != nil {
		t.Fatalf("create test file in package directory: %v", err)
	}
	name := file.Name()
	t.Cleanup(func() {
		if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
			t.Errorf("remove test file %s: %v", name, err)
		}
	})
	if _, err := file.Write(data); err != nil {
		file.Close()
		t.Fatalf("write test file %s: %v", name, err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close test file %s: %v", name, err)
	}
	return name
}
