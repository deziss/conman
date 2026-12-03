package service

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"time"
)

// Outbound HTTP clients for operator-configured destinations (alert webhooks,
// Com0 endpoints). These URLs come from authenticated admins, but the server
// dialing them is still an SSRF surface, so:
//
//   - every resolved IP is validated at dial time (DNS-rebinding safe: the
//     validated address is the one dialed),
//   - link-local / cloud-metadata / multicast / unspecified addresses are
//     always refused (IMDS-style credential theft is the lethal edge),
//   - private/loopback ranges stay reachable because webhook targets are
//     legitimately internal services (e.g. a LAN Slack bridge),
//   - redirects are never followed: a redirect would replay the webhook body
//     and headers to a second, attacker-chosen host.

// forbiddenOutboundIP reports whether an IP must never be dialed for an
// operator-configured outbound call.
func forbiddenOutboundIP(ip net.IP) bool {
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() ||
		ip.IsUnspecified() || ip.Equal(net.IPv4bcast) {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	// Cloud metadata endpoints live in link-local space, but block the
	// well-known addresses explicitly too in case of weird proxying.
	if addr.String() == "169.254.169.254" || addr.String() == "fd00:ec2::254" {
		return true
	}
	return false
}

// safeOutboundDialContext resolves the host, rejects forbidden addresses, and
// dials the first acceptable resolved IP directly.
func safeOutboundDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}

	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}

	// Fast-path: literal IPs are validated without resolution.
	if ip := net.ParseIP(host); ip != nil {
		if forbiddenOutboundIP(ip) {
			return nil, fmt.Errorf("destination %s is not allowed", host)
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}

	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no addresses for %s", host)
	}
	for _, entry := range ips {
		if forbiddenOutboundIP(entry.IP) {
			return nil, fmt.Errorf("destination %s resolves to a forbidden address (%s)", host, entry.IP)
		}
	}
	var lastErr error
	for _, entry := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(entry.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, fmt.Errorf("connect to %s: %w", host, lastErr)
}

// NewOutboundHTTPClient builds the client used for operator-configured
// outbound notification calls.
func NewOutboundHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: safeOutboundDialContext,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
