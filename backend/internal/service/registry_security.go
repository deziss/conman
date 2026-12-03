package service

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type registryIPLookup func(context.Context, string) ([]net.IP, error)
type registryDialFunc func(context.Context, string, string) (net.Conn, error)

var nonPublicRegistryPrefixes = func() []netip.Prefix {
	raw := []string{
		"0.0.0.0/8",
		"100.64.0.0/10",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.88.99.0/24",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"224.0.0.0/4",
		"240.0.0.0/4",
		"2001:db8::/32",
		"64:ff9b::/96",
		"64:ff9b:1::/48",
	}
	prefixes := make([]netip.Prefix, 0, len(raw))
	for _, value := range raw {
		prefixes = append(prefixes, netip.MustParsePrefix(value))
	}
	return prefixes
}()

func validatePublicRegistryHost(registry string) (string, error) {
	if registry == "" || strings.Contains(registry, "://") || strings.ContainsAny(registry, "/?#@") {
		return "", fmt.Errorf("registry must be a public host, not a URL")
	}
	u, err := url.Parse("https://" + registry)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("invalid registry host")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return "", fmt.Errorf("registry host is not public")
	}

	if ip := net.ParseIP(host); ip == nil {
		if !strings.Contains(host, ".") || len(host) > 253 {
			return "", fmt.Errorf("registry host must be a public DNS name or IP")
		}
		for _, label := range strings.Split(host, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return "", fmt.Errorf("invalid registry DNS name")
			}
			for _, r := range label {
				if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' {
					return "", fmt.Errorf("invalid registry DNS name")
				}
			}
		}
	} else if !isPublicRegistryIP(ip) {
		return "", fmt.Errorf("registry IP is not public")
	}

	port := u.Port()
	if port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", fmt.Errorf("invalid registry port")
		}
	}
	if strings.Contains(host, ":") {
		if port == "" {
			return "[" + host + "]", nil
		}
		return net.JoinHostPort(host, port), nil
	}
	if port != "" {
		return net.JoinHostPort(host, port), nil
	}
	return host, nil
}

func isPublicRegistryIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	address, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	address = address.Unmap()
	if !address.IsGlobalUnicast() || address.IsPrivate() || address.IsLoopback() ||
		address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() || address.IsUnspecified() ||
		address.IsMulticast() {
		return false
	}
	for _, prefix := range nonPublicRegistryPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

func safeRegistryDialContext(lookup registryIPLookup, dial registryDialFunc) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("invalid registry address")
		}
		if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
			return nil, fmt.Errorf("invalid registry port")
		}

		var ips []net.IP
		if ip := net.ParseIP(host); ip != nil {
			ips = []net.IP{ip}
		} else {
			ips, err = lookup(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("resolve registry host: %w", err)
			}
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("registry host resolved to no addresses")
		}
		for _, ip := range ips {
			if !isPublicRegistryIP(ip) {
				return nil, fmt.Errorf("registry host resolved to a non-public address")
			}
		}

		var lastErr error
		for _, ip := range ips {
			conn, err := dial(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, fmt.Errorf("connect to registry: %w", lastErr)
	}
}

func newPublicRegistryHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	lookup := func(ctx context.Context, host string) ([]net.IP, error) {
		entries, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		ips := make([]net.IP, len(entries))
		for i, entry := range entries {
			ips[i] = entry.IP
		}
		return ips, nil
	}
	transport := &http.Transport{
		Proxy:       nil,
		DialContext: safeRegistryDialContext(lookup, dialer.DialContext),
	}
	return &http.Client{
		Timeout:   15 * time.Second,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func validRegistryRepository(repo string) bool {
	if repo == "" {
		return false
	}
	for _, segment := range strings.Split(repo, "/") {
		if segment == "" || segment[0] == '.' || segment[0] == '-' || segment[0] == '_' ||
			segment[len(segment)-1] == '.' || segment[len(segment)-1] == '-' || segment[len(segment)-1] == '_' {
			return false
		}
		for _, r := range segment {
			if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '.' && r != '_' && r != '-' {
				return false
			}
		}
	}
	return true
}

func validRegistryTag(tag string) bool {
	if len(tag) == 0 || len(tag) > 128 || !((tag[0] >= 'a' && tag[0] <= 'z') ||
		(tag[0] >= 'A' && tag[0] <= 'Z') || (tag[0] >= '0' && tag[0] <= '9') || tag[0] == '_') {
		return false
	}
	for _, r := range tag {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') &&
			!(r >= '0' && r <= '9') && r != '_' && r != '.' && r != '-' {
			return false
		}
	}
	return true
}

func genericRegistryManifestURL(info RegistryInfo) (*url.URL, error) {
	host, err := validatePublicRegistryHost(info.Registry)
	if err != nil {
		return nil, err
	}
	repository := strings.Trim(info.Namespace+"/"+info.Repository, "/")
	if !validRegistryRepository(repository) || !validRegistryTag(info.Tag) {
		return nil, fmt.Errorf("invalid registry image reference")
	}
	return &url.URL{
		Scheme: "https",
		Host:   host,
		Path:   "/v2/" + repository + "/manifests/" + info.Tag,
	}, nil
}
