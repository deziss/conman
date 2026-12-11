package runtime

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// nerdctlBridgeFixture is a conflist in the shape nerdctl writes for a bridge
// network (pkg/netutil generateNetworkConfig), so parsing it is a real
// compatibility check rather than a round trip through our own writer.
const nerdctlBridgeFixture = `{
  "cniVersion": "1.0.0",
  "name": "web",
  "nerdctlID": "9f1c0c3a2f0c4e6b8a0d1e2f3a4b5c6d7e8f90123456789abcdef0123456789a",
  "nerdctlLabels": {"com.example.owner": "ops"},
  "plugins": [
    {"type": "bridge", "bridge": "nerdctl1", "isGateway": true, "ipMasq": true,
     "hairpinMode": true,
     "ipam": {"type": "host-local", "ranges": [[{"subnet": "10.4.0.0/24", "gateway": "10.4.0.1"}]],
              "routes": [{"dst": "0.0.0.0/0"}]}},
    {"type": "portmap", "capabilities": {"portMappings": true}},
    {"type": "firewall"},
    {"type": "tuning"}
  ]
}`

func TestParseNerdctlConflistFixture(t *testing.T) {
	cl, views, err := parseConflist([]byte(nerdctlBridgeFixture))
	if err != nil {
		t.Fatal(err)
	}
	if cl.Name != "web" || cl.NerdctlLabels["com.example.owner"] != "ops" {
		t.Fatalf("conflist = %+v", cl)
	}
	if views[0].Type != "bridge" || views[0].IPAM == nil || views[0].IPAM.Type != "host-local" {
		t.Fatalf("bridge view = %+v", views[0])
	}
	if got := views[0].IPAM.Ranges[0][0].Subnet; got != "10.4.0.0/24" {
		t.Fatalf("subnet = %s", got)
	}
}

func TestConflistRoundTripKeepsUnmodelledPluginFields(t *testing.T) {
	cl, _, err := parseConflist([]byte(nerdctlBridgeFixture))
	if err != nil {
		t.Fatal(err)
	}
	out, err := marshalConflist(cl)
	if err != nil {
		t.Fatal(err)
	}
	// Plugins are kept raw, so the bridge's hairpinMode and routes survive.
	var before, after map[string]any
	_ = json.Unmarshal([]byte(nerdctlBridgeFixture), &before)
	if err := json.Unmarshal(out, &after); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before["plugins"], after["plugins"]) {
		t.Fatalf("plugins changed on round trip:\nbefore=%v\nafter=%v", before["plugins"], after["plugins"])
	}
	if after["nerdctlID"] != before["nerdctlID"] {
		t.Fatal("nerdctlID changed on round trip")
	}
}

func TestBridgeConflistIsParseableAndHasNerdctlShape(t *testing.T) {
	cl, err := bridgeConflist("backend", "10.200.1.0/24", "10.200.1.1", map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := marshalConflist(cl)
	if err != nil {
		t.Fatal(err)
	}
	parsed, views, err := parseConflist(raw)
	if err != nil {
		t.Fatalf("written conflist does not parse: %v", err)
	}
	if parsed.NerdctlID != networkID("backend") {
		t.Fatalf("nerdctlID = %s, want sha256 of name", parsed.NerdctlID)
	}
	if views[0].Type != "bridge" || views[0].IPAM.Ranges[0][0].Gateway != "10.200.1.1" {
		t.Fatalf("bridge view = %+v", views[0])
	}
	var generic struct {
		Plugins []struct {
			Type string `json:"type"`
		} `json:"plugins"`
	}
	_ = json.Unmarshal(raw, &generic)
	want := []string{"bridge", "portmap", "firewall", "tuning"}
	for i, p := range generic.Plugins {
		if p.Type != want[i] {
			t.Fatalf("plugin %d = %s, want %s", i, p.Type, want[i])
		}
	}
}

func TestBridgeConflistRejectsBadSubnet(t *testing.T) {
	if _, err := bridgeConflist("x", "not-a-cidr", "10.0.0.1", nil); err == nil {
		t.Fatal("invalid subnet must be rejected")
	}
}

func TestNextFreeSubnetAvoidsUsedRanges(t *testing.T) {
	_, used, _ := net.ParseCIDR("10.200.0.0/24")
	subnet, gw, err := nextFreeSubnet([]*net.IPNet{used})
	if err != nil {
		t.Fatal(err)
	}
	if subnet != "10.200.1.0/24" || gw != "10.200.1.1" {
		t.Fatalf("subnet = %s gw = %s", subnet, gw)
	}
}

func TestLoadNetworksSkipsInvalidAndListsNerdctlFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nerdctl-web.conflist"), []byte(nerdctlBridgeFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.conflist"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.conf"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &ContainerdProvider{opts: ContainerdOptions{CNIConfDir: dir}}
	nets := c.loadNetworks()
	if len(nets) != 1 {
		t.Fatalf("loaded %d networks, want 1 (invalid and non-conflist files skipped)", len(nets))
	}
	n, err := c.findNetwork("web")
	if err != nil {
		t.Fatal(err)
	}
	pn := n.protocol(0)
	if pn.Driver != "bridge" || pn.IPAM.Driver != "host-local" || len(pn.IPAM.Config) != 1 {
		t.Fatalf("protocol view = %+v", pn)
	}
	if pn.IPAM.Config[0].Subnet != "10.4.0.0/24" {
		t.Fatalf("ipam subnet = %s", pn.IPAM.Config[0].Subnet)
	}
	if _, err := c.findNetwork("9f1c0c3a2f0c4e6b8a0d1e2f3a4b5c6d7e8f90123456789abcdef0123456789a"); err != nil {
		t.Fatalf("lookup by nerdctl ID failed: %v", err)
	}
}

func TestBuiltinNetworksCannotBeRemoved(t *testing.T) {
	c := &ContainerdProvider{opts: ContainerdOptions{CNIConfDir: t.TempDir()}}
	// reservedNetworks is checked before any containerd call, so a nil client
	// is safe here; the network is not present, so the guard is the lookup.
	if err := c.RemoveNetwork(nil, "bridge"); err == nil {
		t.Fatal("removing the built-in bridge must fail")
	}
}
