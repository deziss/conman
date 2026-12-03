package api

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type agentIPLookup func(context.Context, string) ([]net.IP, error)
type agentDialFunc func(context.Context, string, string) (net.Conn, error)

func validateAgentScrapeURL(raw, allowlist string, allowInsecureHTTP bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid scrape URL")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("scrape URL must use http or https")
	}
	if u.Scheme == "http" && !allowInsecureHTTP {
		return nil, fmt.Errorf("plain HTTP scrape URLs require AGENT_ALLOW_INSECURE_HTTP")
	}
	if u.Opaque != "" || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("scrape URL must not contain credentials, query, or fragment")
	}
	if u.Path != "" && u.Path != "/" {
		return nil, fmt.Errorf("scrape URL must contain only an origin")
	}

	host := normalizeAgentHost(u.Hostname())
	if !validAgentHost(host) || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return nil, fmt.Errorf("scrape URL host is not allowed")
	}
	if ip := net.ParseIP(host); ip != nil && forbiddenAgentIP(ip) {
		return nil, fmt.Errorf("scrape URL host is not allowed")
	}
	if !agentHostAllowed(host, allowlist) {
		return nil, fmt.Errorf("scrape URL host is not in AGENT_SCRAPE_ALLOWLIST")
	}

	u.Host = strings.ToLower(u.Host)
	u.Path = ""
	u.RawPath = ""
	return u, nil
}

func normalizeAgentHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

func validAgentHost(host string) bool {
	if host == "" {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

// agentHostAllowed checks the destination name before any name resolution.
//
// A CIDR entry authorizes addresses, not names: a hostname is never literally
// "inside" a prefix, so accepting every hostname as soon as the allowlist
// contains one CIDR made a CIDR-only allowlist behave as no allowlist at all.
// Hostnames must therefore be listed exactly. Resolved addresses are still
// checked against the CIDR entries by agentIPAllowed at dial time, which is
// where CIDRs actually apply.
func agentHostAllowed(host, allowlist string) bool {
	host = normalizeAgentHost(host)
	ip := net.ParseIP(host)
	for _, item := range strings.Split(allowlist, ",") {
		item = normalizeAgentHost(item)
		if item == "" {
			continue
		}
		if _, network, err := net.ParseCIDR(item); err == nil {
			// Only an address can satisfy a prefix; the CIDR says nothing
			// about which hostnames may be used.
			if ip != nil && network.Contains(ip) {
				return true
			}
			continue
		}
		if host == item {
			return true
		}
	}
	return false
}

func agentIPAllowed(host string, ip net.IP, allowlist string) bool {
	host = normalizeAgentHost(host)
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	} else {
		ip = ip.To16()
	}
	if ip == nil {
		return false
	}
	for _, item := range strings.Split(allowlist, ",") {
		item = normalizeAgentHost(item)
		if item == "" {
			continue
		}
		if _, network, err := net.ParseCIDR(item); err == nil {
			if network.Contains(ip) {
				return true
			}
			continue
		}
		if host == item {
			return true
		}
	}
	return false
}

func forbiddenAgentIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	} else {
		ip = ip.To16()
	}
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	for _, raw := range []string{
		"100.100.100.200/32", // Alibaba cloud metadata
		"168.63.129.16/32",   // Azure platform virtual IP
		"fd00:ec2::254/128",  // AWS IPv6 instance metadata
	} {
		_, prefix, _ := net.ParseCIDR(raw)
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func newAgentDialContext(allowlist, scheme string, allowInsecureHTTP bool, lookup agentIPLookup, dial agentDialFunc) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		plainHTTP := scheme == "http" || scheme == "ws"
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("invalid agent address")
		}
		host = normalizeAgentHost(host)
		if !agentHostAllowed(host, allowlist) || (plainHTTP && !allowInsecureHTTP) {
			return nil, fmt.Errorf("agent destination is not allowed")
		}
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber < 1 || portNumber > 65535 {
			return nil, fmt.Errorf("invalid agent port")
		}

		var ips []net.IP
		if ip := net.ParseIP(host); ip != nil {
			ips = []net.IP{ip}
		} else {
			ips, err = lookup(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("resolve agent destination: %w", err)
			}
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("agent destination resolved to no addresses")
		}

		// Reject the entire answer set if any address is unsafe. The validated
		// IPs are then dialed directly, so a later DNS answer cannot rebind the
		// request to an unapproved destination.
		for _, ip := range ips {
			if forbiddenAgentIP(ip) || !agentIPAllowed(host, ip, allowlist) {
				return nil, fmt.Errorf("agent destination resolved to an unsafe address")
			}
			if plainHTTP && !ip.IsPrivate() {
				return nil, fmt.Errorf("plain HTTP is permitted only to private agent addresses")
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
		return nil, fmt.Errorf("connect to agent destination: %w", lastErr)
	}
}

func defaultAgentDialContext(allowlist, scheme string, allowInsecureHTTP bool) func(context.Context, string, string) (net.Conn, error) {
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
	return newAgentDialContext(allowlist, scheme, allowInsecureHTTP, lookup, dialer.DialContext)
}
