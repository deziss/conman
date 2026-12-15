package agent

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

// The agent resolves its server before dialling, to pin the address and reject
// metadata endpoints. That resolver looped LookupIP over "ip4" then "ip6" and
// treated any failure that was not DNSError.IsNotFound as fatal - but Go answers
// a family with no records by *family*: a DNS miss is a *net.DNSError with
// IsNotFound, while a name that exists in /etc/hosts with no address of that
// family is *net.AddrError "no suitable address found".
//
// So an IPv4-only name - every container name on a bridge network, i.e. the
// normal way to point an agent at its server with compose - failed the ip6 pass
// and lost the perfectly good IPv4 answer. curl and getent resolved it fine in
// the same container; only conman could not, and the agent never registered.

func withStubbedLookup(t *testing.T, stub func(context.Context, string) ([]net.IPAddr, error)) {
	t.Helper()
	original := lookupIPAddr
	lookupIPAddr = stub
	t.Cleanup(func() { lookupIPAddr = original })
}

func TestLookupAllIPAddrsKeepsIPv4WhenHostHasNoIPv6(t *testing.T) {
	// Exactly what Go reports for an A-only name (measured, in the container that
	// failed, with a probe built from this module's Go version): one address and
	// no error, because one query covers both families.
	withStubbedLookup(t, func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("10.4.1.2")}}, nil
	})

	got, err := lookupAllIPAddrs(context.Background(), "conman-server")
	if err != nil {
		t.Fatalf("lookupAllIPAddrs: %v", err)
	}
	if len(got) != 1 || !got[0].IP.Equal(net.ParseIP("10.4.1.2")) {
		t.Fatalf("addresses = %v, want the single IPv4 answer", got)
	}
}

func TestLookupAllIPAddrsReturnsBothFamiliesAndKeepsZones(t *testing.T) {
	withStubbedLookup(t, func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{
			{IP: net.ParseIP("10.0.0.5")},
			{IP: net.ParseIP("fe80::1"), Zone: "eth0"},
		}, nil
	})

	got, err := lookupAllIPAddrs(context.Background(), "dual.example")
	if err != nil {
		t.Fatalf("lookupAllIPAddrs: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("addresses = %v, want both families", got)
	}
	// A link-local zone is part of the address: dropping it makes the address
	// undiallable.
	if got[1].Zone != "eth0" {
		t.Fatalf("zone = %q, want eth0", got[1].Zone)
	}
}

func TestLookupAllIPAddrsUnknownHostYieldsNoAddressesNotAnError(t *testing.T) {
	withStubbedLookup(t, func(context.Context, string) ([]net.IPAddr, error) {
		return nil, &net.DNSError{Err: "no such host", Name: "absent", IsNotFound: true}
	})

	got, err := lookupAllIPAddrs(context.Background(), "absent")
	if err != nil {
		t.Fatalf("lookupAllIPAddrs: %v, want no error so the caller words it", err)
	}
	if len(got) != 0 {
		t.Fatalf("addresses = %v, want none", got)
	}
	// The caller's own check is what produces the operator-facing message.
	_, err = resolveServerAddresses(context.Background(), "absent", "https", false, lookupAllIPAddrs)
	if err == nil {
		t.Fatal("resolveServerAddresses accepted a host with no addresses")
	}
	if want := "resolved to no addresses"; !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want it to mention %q", err, want)
	}
}

func TestLookupAllIPAddrsPropagatesRealResolverFailure(t *testing.T) {
	sentinel := errors.New("resolver exploded")
	withStubbedLookup(t, func(context.Context, string) ([]net.IPAddr, error) {
		return nil, sentinel
	})

	if _, err := lookupAllIPAddrs(context.Background(), "broken"); !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want it to propagate the resolver failure", err)
	}
}

// TestResolveServerAddressesAcceptsIPv4OnlyPrivateName is the end-to-end form of
// the regression: an agent told to reach its server over plain HTTP on a private
// compose network, where the name resolves to IPv4 only.
func TestResolveServerAddressesAcceptsIPv4OnlyPrivateName(t *testing.T) {
	withStubbedLookup(t, func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("10.4.1.2")}}, nil
	})

	addrs, err := resolveServerAddresses(context.Background(), "conman-server", "http", true, lookupAllIPAddrs)
	if err != nil {
		t.Fatalf("resolveServerAddresses: %v", err)
	}
	if len(addrs) != 1 {
		t.Fatalf("addresses = %v, want the IPv4 address", addrs)
	}
}
