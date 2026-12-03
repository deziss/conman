package service

import (
	"context"
	"errors"
	"net"
	"testing"
)

func TestGenericRegistryManifestURLRejectsUnsafeHostsAndSchemes(t *testing.T) {
	tests := []struct {
		name     string
		registry string
	}{
		{name: "localhost", registry: "localhost:5000"},
		{name: "IPv4 loopback", registry: "127.0.0.1:5000"},
		{name: "IPv6 loopback", registry: "[::1]:5000"},
		{name: "IPv6 link local", registry: "[fe80::1]:5000"},
		{name: "cloud metadata", registry: "169.254.169.254"},
		{name: "metadata alias", registry: "100.100.100.200"},
		{name: "private address", registry: "10.0.0.12:5000"},
		{name: "URL scheme", registry: "http://registry.example.com"},
		{name: "userinfo", registry: "user:pass@registry.example.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := genericRegistryManifestURL(RegistryInfo{
				Registry: tt.registry, Namespace: "team", Repository: "image", Tag: "v1",
			})
			if err == nil {
				t.Fatalf("genericRegistryManifestURL(%q) unexpectedly succeeded", tt.registry)
			}
		})
	}
}

func TestGenericRegistryManifestURLAllowsPublicCustomRegistry(t *testing.T) {
	target, err := genericRegistryManifestURL(RegistryInfo{
		Registry:   "registry.example.com:5443",
		Namespace:  "team",
		Repository: "image",
		Tag:        "v1.2.3",
	})
	if err != nil {
		t.Fatalf("expected public custom registry URL to be accepted: %v", err)
	}
	if target.Scheme != "https" || target.Host != "registry.example.com:5443" ||
		target.Path != "/v2/team/image/manifests/v1.2.3" {
		t.Fatalf("unexpected registry URL: %s", target)
	}
}

func TestSafeRegistryDialContextRejectsUnsafeDNSAnswers(t *testing.T) {
	dialCalled := false
	dial := safeRegistryDialContext(
		func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("8.8.8.8"), net.ParseIP("169.254.169.254")}, nil
		},
		func(context.Context, string, string) (net.Conn, error) {
			dialCalled = true
			return nil, errors.New("unexpected dial")
		},
	)

	if _, err := dial(context.Background(), "tcp", "registry.example.com:443"); err == nil {
		t.Fatal("expected mixed public/metadata DNS answer to be rejected")
	}
	if dialCalled {
		t.Fatal("unsafe DNS answer was dialed")
	}
}

func TestSafeRegistryDialContextPinsValidatedDNSAddress(t *testing.T) {
	var dialAddress string
	dial := safeRegistryDialContext(
		func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("8.8.8.8")}, nil
		},
		func(_ context.Context, _, address string) (net.Conn, error) {
			dialAddress = address
			return nil, errors.New("stop after verifying pinned address")
		},
	)

	if _, err := dial(context.Background(), "tcp", "registry.example.com:443"); err == nil {
		t.Fatal("expected test dialer error")
	}
	if dialAddress != "8.8.8.8:443" {
		t.Fatalf("dialed %q instead of pinned DNS address", dialAddress)
	}
}

func TestPublicRegistryAddressClassification(t *testing.T) {
	tests := []struct {
		ip   string
		want bool
	}{
		{ip: "8.8.8.8", want: true},
		{ip: "127.0.0.1", want: false},
		{ip: "10.0.0.1", want: false},
		{ip: "169.254.169.254", want: false},
		{ip: "::1", want: false},
		{ip: "fe80::1", want: false},
		{ip: "fd00::1", want: false},
		{ip: "100.100.100.200", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.ip, func(t *testing.T) {
			if got := isPublicRegistryIP(net.ParseIP(tt.ip)); got != tt.want {
				t.Fatalf("isPublicRegistryIP(%s) = %v, want %v", tt.ip, got, tt.want)
			}
		})
	}
}
