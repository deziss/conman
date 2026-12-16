package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"conman-agent/pkg/protocol"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/network"
)

// defaultCNIConfDir is where CNI network configs live (CNI_CONF_DIR overrides).
const defaultCNIConfDir = "/etc/cni/net.d"

// nerdctlNetPrefix is the file-name prefix nerdctl gives its conflists. conman
// only lists, creates and removes files with this prefix; anything else in the
// directory belongs to another tool.
const nerdctlNetPrefix = "nerdctl-"

// reservedNetworks cannot be created over or removed.
var reservedNetworks = map[string]bool{"bridge": true, "host": true, "none": true}

// cniConflist keeps the fields conman reads. Plugins stay raw so a conflist
// round-trips without losing options conman does not model.
type cniConflist struct {
	CNIVersion    string            `json:"cniVersion"`
	Name          string            `json:"name"`
	NerdctlID     string            `json:"nerdctlID,omitempty"`
	NerdctlLabels map[string]string `json:"nerdctlLabels,omitempty"`
	Plugins       []json.RawMessage `json:"plugins"`
}

// cniPluginView is the part of a plugin entry conman interprets.
type cniPluginView struct {
	Type string `json:"type"`
	IPAM *struct {
		Type   string `json:"type"`
		Ranges [][]struct {
			Subnet  string `json:"subnet"`
			Gateway string `json:"gateway"`
		} `json:"ranges"`
	} `json:"ipam"`
}

// networkID is nerdctl's network ID: hex sha256 of the network name.
func networkID(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

// parseConflist decodes a conflist file and derives the network view from it.
func parseConflist(raw []byte) (cniConflist, []cniPluginView, error) {
	var cl cniConflist
	if err := json.Unmarshal(raw, &cl); err != nil {
		return cl, nil, err
	}
	if cl.Name == "" || len(cl.Plugins) == 0 {
		return cl, nil, fmt.Errorf("conflist has no name or plugins")
	}
	views := make([]cniPluginView, 0, len(cl.Plugins))
	for _, p := range cl.Plugins {
		var v cniPluginView
		if err := json.Unmarshal(p, &v); err != nil {
			return cl, nil, err
		}
		views = append(views, v)
	}
	return cl, views, nil
}

// marshalConflist writes a conflist with the plugins kept byte-for-byte.
func marshalConflist(cl cniConflist) ([]byte, error) {
	return json.MarshalIndent(cl, "", "  ")
}

// bridgeConflist builds the conflist nerdctl writes for a bridge network: a
// host-local IPAM bridge with portmap, firewall and tuning. The bridge device
// name follows nerdctl's br-<id> convention for user networks.
func bridgeConflist(name, subnet, gateway string, labels map[string]string) (cniConflist, error) {
	if _, _, err := net.ParseCIDR(subnet); err != nil {
		return cniConflist{}, fmt.Errorf("invalid subnet %q: %w", subnet, err)
	}
	id := networkID(name)
	bridgeName := "br-" + id[:12]
	ipam := map[string]any{
		"type":   "host-local",
		"ranges": [][]map[string]string{{{"subnet": subnet, "gateway": gateway}}},
		"routes": []map[string]string{{"dst": "0.0.0.0/0"}},
	}
	plugins := []map[string]any{
		{"type": "bridge", "bridge": bridgeName, "isGateway": true, "ipMasq": true, "hairpinMode": true, "ipam": ipam},
		{"type": "portmap", "capabilities": map[string]bool{"portMappings": true}},
		{"type": "firewall"},
		{"type": "tuning"},
	}
	cl := cniConflist{CNIVersion: "1.0.0", Name: name, NerdctlID: id, NerdctlLabels: labels}
	for _, p := range plugins {
		raw, err := json.Marshal(p)
		if err != nil {
			return cniConflist{}, err
		}
		cl.Plugins = append(cl.Plugins, raw)
	}
	return cl, nil
}

// usedSubnets collects the subnets of every conflist in dir.
func usedSubnets(dir string) []*net.IPNet {
	var out []*net.IPNet
	for _, f := range conflistFiles(dir) {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		_, views, err := parseConflist(raw)
		if err != nil {
			continue
		}
		for _, v := range views {
			if v.IPAM == nil {
				continue
			}
			for _, r := range v.IPAM.Ranges {
				for _, ip := range r {
					if _, n, err := net.ParseCIDR(ip.Subnet); err == nil {
						out = append(out, n)
					}
				}
			}
		}
	}
	return out
}

// nextFreeSubnet returns the first /24 in 10.200.0.0/16..10.254.0.0/16 that
// overlaps none of the used subnets. The gateway is .1 of that /24.
func nextFreeSubnet(used []*net.IPNet) (string, string, error) {
	for second := 200; second <= 254; second++ {
		for third := 0; third <= 255; third++ {
			cidr := fmt.Sprintf("10.%d.%d.0/24", second, third)
			_, candidate, _ := net.ParseCIDR(cidr)
			clash := false
			for _, u := range used {
				if u.Contains(candidate.IP) || candidate.Contains(u.IP) {
					clash = true
					break
				}
			}
			if !clash {
				return cidr, fmt.Sprintf("10.%d.%d.1", second, third), nil
			}
		}
	}
	return "", "", fmt.Errorf("no free 10.200-254.x.0/24 subnet for a new network")
}

// conflistFiles lists every conflist under dir, one level of subdirectories
// included. nerdctl keeps the network of a container namespace it calls
// "default" in the directory itself but writes a namespace's other networks
// into <dir>/<namespace>/, so scanning only the top level would hide every
// compose project network. Files are returned parents-first and sorted, so
// when the same network name appears twice the top-level file wins.
func conflistFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	var subdirs []string
	for _, e := range entries {
		n := e.Name()
		switch {
		case e.IsDir():
			subdirs = append(subdirs, filepath.Join(dir, n))
		case strings.HasSuffix(n, ".conflist"):
			out = append(out, filepath.Join(dir, n))
		}
	}
	sort.Strings(out)
	sort.Strings(subdirs)
	for _, sub := range subdirs {
		out = append(out, conflistFiles(sub)...)
	}
	return out
}

func (c *ContainerdProvider) cniDir() string {
	return c.opts.CNIConfDir
}

// loadNetworks reads every conflist in the CNI directory. Unreadable or invalid
// files are skipped, as nerdctl skips them.
func (c *ContainerdProvider) loadNetworks() map[string]networkFile {
	out := map[string]networkFile{}
	for _, f := range conflistFiles(c.cniDir()) {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		cl, views, err := parseConflist(raw)
		if err != nil {
			continue
		}
		// First file for a name wins: conflistFiles returns the top-level
		// directory before its subdirectories.
		if _, dup := out[cl.Name]; dup {
			continue
		}
		out[cl.Name] = networkFile{path: f, conflist: cl, views: views}
	}
	return out
}

type networkFile struct {
	path     string
	conflist cniConflist
	views    []cniPluginView
}

func (n networkFile) protocol(containers int) protocol.Network {
	driver := ""
	if len(n.views) > 0 {
		driver = n.views[0].Type
	}
	pn := protocol.Network{
		ID:         n.conflist.NerdctlID,
		Name:       n.conflist.Name,
		Driver:     driver,
		Scope:      "local",
		Labels:     n.conflist.NerdctlLabels,
		Containers: containers,
		IPAM:       protocol.IPAM{Driver: "host-local"},
	}
	if pn.ID == "" {
		pn.ID = networkID(pn.Name)
	}
	for _, v := range n.views {
		if v.IPAM == nil {
			continue
		}
		pn.IPAM.Driver = v.IPAM.Type
		for _, r := range v.IPAM.Ranges {
			for _, ip := range r {
				pn.IPAM.Config = append(pn.IPAM.Config, protocol.IPAMConfig{Subnet: ip.Subnet, Gateway: ip.Gateway})
			}
		}
	}
	return pn
}

// networkUsers counts containers per network name from the nerdctl/networks
// label, across every watched namespace.
func (c *ContainerdProvider) networkUsers(ctx context.Context) map[string]int {
	counts := map[string]int{}
	records, _, err := c.scan(ctx)
	if err != nil {
		return counts
	}
	for _, rec := range records {
		labels := rec.info.Labels
		for _, n := range parseNetworks(labels[labelNerdctlNets]) {
			counts[n]++
		}
	}
	return counts
}

func (c *ContainerdProvider) ListNetworks(ctx context.Context) ([]protocol.Network, error) {
	users := c.networkUsers(ctx)
	nets := c.loadNetworks()
	names := make([]string, 0, len(nets))
	for n := range nets {
		names = append(names, n)
	}
	sort.Strings(names)
	out := []protocol.Network{}
	for _, n := range names {
		out = append(out, nets[n].protocol(users[n]))
	}
	return out, nil
}

// findNetwork resolves a network by name or ID.
func (c *ContainerdProvider) findNetwork(id string) (networkFile, error) {
	for _, n := range c.loadNetworks() {
		if n.conflist.Name == id || n.conflist.NerdctlID == id {
			return n, nil
		}
	}
	return networkFile{}, fmt.Errorf("network %s: not found", id)
}

func (c *ContainerdProvider) InspectNetwork(ctx context.Context, id string) (*protocol.Network, error) {
	n, err := c.findNetwork(id)
	if err != nil {
		return nil, err
	}
	pn := n.protocol(c.networkUsers(ctx)[n.conflist.Name])
	return &pn, nil
}

func (c *ContainerdProvider) InspectNetworkDetail(ctx context.Context, id string) (types.NetworkResource, error) {
	pn, err := c.InspectNetwork(ctx, id)
	if err != nil {
		return types.NetworkResource{}, err
	}
	res := types.NetworkResource{
		ID: pn.ID, Name: pn.Name, Driver: pn.Driver, Scope: pn.Scope,
		Labels: pn.Labels, Created: time.Time{},
	}
	res.IPAM.Driver = pn.IPAM.Driver
	for _, cfg := range pn.IPAM.Config {
		res.IPAM.Config = append(res.IPAM.Config, network.IPAMConfig{Subnet: cfg.Subnet, Gateway: cfg.Gateway})
	}
	return res, nil
}

// CreateNetwork creates a bridge network. With the host nerdctl it runs
// `nerdctl network create`, which also validates the CNI plugins; without it,
// conman writes the same conflist nerdctl would.
func (c *ContainerdProvider) CreateNetwork(ctx context.Context, name string, driver string) (string, error) {
	if driver == "" {
		driver = "bridge"
	}
	if driver != "bridge" {
		return "", fmt.Errorf("%w: network driver %q is not supported on containerd (bridge only)", ErrNotSupported, driver)
	}
	if !containerNameRE.MatchString(name) || reservedNetworks[name] {
		return "", fmt.Errorf("invalid network name %q", name)
	}
	if _, err := c.findNetwork(name); err == nil {
		return "", fmt.Errorf("network %s already exists", name)
	}
	if bin, ok := nerdctlOnHost(); ok {
		nctl := newNerdctlCLI(bin, c.opts.SocketPath, c.defaultNamespaceName(ctx))
		if out, err := nctl.run(ctx, "network", "create", "--driver=bridge", name); err != nil {
			return "", fmt.Errorf("nerdctl network create: %w: %s", err, strings.TrimSpace(string(out)))
		}
		return networkID(name), nil
	}
	subnet, gateway, err := nextFreeSubnet(usedSubnets(c.cniDir()))
	if err != nil {
		return "", err
	}
	cl, err := bridgeConflist(name, subnet, gateway, nil)
	if err != nil {
		return "", err
	}
	raw, err := marshalConflist(cl)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(c.cniDir(), 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(c.cniDir(), nerdctlNetPrefix+name+".conflist")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.Write(raw); err != nil {
		return "", err
	}
	return networkID(name), nil
}

func (c *ContainerdProvider) defaultNamespaceName(ctx context.Context) string {
	if ns, ok := NamespaceFromContext(ctx); ok {
		return ns
	}
	w, err := c.watchedNamespaces(ctx)
	if err != nil || len(w) == 0 {
		return "default"
	}
	return w[0]
}

// RemoveNetwork deletes a nerdctl-managed conflist that no container uses.
func (c *ContainerdProvider) RemoveNetwork(ctx context.Context, id string) error {
	n, err := c.findNetwork(id)
	if err != nil {
		return err
	}
	if reservedNetworks[n.conflist.Name] {
		return fmt.Errorf("network %s is built in and cannot be removed", n.conflist.Name)
	}
	if !strings.HasPrefix(filepath.Base(n.path), nerdctlNetPrefix) {
		return fmt.Errorf("network %s is not managed by nerdctl; conman removes only %s* files", n.conflist.Name, nerdctlNetPrefix)
	}
	if users := c.networkUsers(ctx)[n.conflist.Name]; users > 0 {
		return fmt.Errorf("network %s is in use by %d container(s)", n.conflist.Name, users)
	}
	return os.Remove(n.path)
}

// ConnectContainerToNetwork is not supported: containerd attaches networks when
// a container is created, so the container has to be re-created.
func (c *ContainerdProvider) ConnectContainerToNetwork(ctx context.Context, containerID, networkID string) error {
	return fmt.Errorf("%w: connecting a running container to a network needs a re-create on containerd; set the network when creating the container", ErrNotSupported)
}

// PruneNetworks removes every nerdctl-managed network with no containers.
func (c *ContainerdProvider) PruneNetworks(ctx context.Context) (types.NetworksPruneReport, error) {
	report := types.NetworksPruneReport{}
	users := c.networkUsers(ctx)
	for _, n := range c.loadNetworks() {
		if reservedNetworks[n.conflist.Name] || users[n.conflist.Name] > 0 {
			continue
		}
		if !strings.HasPrefix(filepath.Base(n.path), nerdctlNetPrefix) {
			continue
		}
		if err := os.Remove(n.path); err != nil {
			return report, err
		}
		report.NetworksDeleted = append(report.NetworksDeleted, n.conflist.Name)
	}
	sort.Strings(report.NetworksDeleted)
	return report, nil
}

// DuplicateNetwork is a Docker API operation with no containerd equivalent.
func (c *ContainerdProvider) DuplicateNetwork(ctx context.Context, srcID string) (types.NetworkCreateResponse, error) {
	return types.NetworkCreateResponse{}, fmt.Errorf("%w: duplicating a network is not supported on containerd", ErrNotSupported)
}
