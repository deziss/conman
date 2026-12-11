package runtime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"conman-agent/pkg/protocol"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/volume"
)

// defaultNerdctlDataRoot is nerdctl's data root (NERDCTL_DATA_ROOT overrides it).
const defaultNerdctlDataRoot = "/var/lib/nerdctl"

// volumeMetaFile is the per-volume metadata file nerdctl writes next to _data.
const volumeMetaFile = "volume.json"

// volumeDataDir is the directory a volume's contents live in.
const volumeDataDir = "_data"

var volumeNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)

// nerdctlDataStore returns <dataRoot>/<hash>, where the hash is the first eight
// hex digits of sha256 of the containerd socket path with symlinks resolved.
// This is nerdctl's own layout (pkg/clientutil.DataStore), so volumes created
// by either tool are the same directories.
func nerdctlDataStore(dataRoot, socket string) string {
	addr := strings.TrimPrefix(socket, "unix://")
	if resolved, err := filepath.EvalSymlinks(addr); err == nil {
		addr = resolved
	}
	sum := sha256.Sum256([]byte(addr))
	return filepath.Join(dataRoot, hex.EncodeToString(sum[:])[:8])
}

// volumeStore is the nerdctl volume tree for one data store:
// <store>/volumes/<namespace>/<name>/{volume.json,_data}.
type volumeStore struct {
	root string
}

func (c *ContainerdProvider) volumes() volumeStore {
	return volumeStore{root: filepath.Join(nerdctlDataStore(c.opts.DataRoot, c.opts.SocketPath), "volumes")}
}

// volumeRecord is one volume as found on disk.
type volumeRecord struct {
	name       string
	ns         string
	mountpoint string
	labels     map[string]string
	created    time.Time
}

func (s volumeStore) nsDir(ns string) string { return filepath.Join(s.root, ns) }

// readVolume loads one volume directory. A directory without _data is not a
// volume and is skipped.
func (s volumeStore) readVolume(ns, name string) (volumeRecord, bool) {
	dir := filepath.Join(s.nsDir(ns), name)
	data := filepath.Join(dir, volumeDataDir)
	st, err := os.Stat(data)
	if err != nil || !st.IsDir() {
		return volumeRecord{}, false
	}
	rec := volumeRecord{name: name, ns: ns, mountpoint: data, created: st.ModTime()}
	if raw, err := os.ReadFile(filepath.Join(dir, volumeMetaFile)); err == nil {
		var meta struct {
			Labels map[string]string `json:"labels"`
		}
		if json.Unmarshal(raw, &meta) == nil {
			rec.labels = meta.Labels
		}
	}
	return rec, true
}

// list returns the volumes in one namespace, sorted by name.
func (s volumeStore) list(ns string) []volumeRecord {
	entries, err := os.ReadDir(s.nsDir(ns))
	if err != nil {
		return nil
	}
	var out []volumeRecord
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if rec, ok := s.readVolume(ns, e.Name()); ok {
			out = append(out, rec)
		}
	}
	return out
}

// dirSize sums regular file sizes under root without following symlinks.
func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

// volumeNamespaces is the namespace a volume operation applies to: the one
// pinned on ctx, else every watched namespace.
func (c *ContainerdProvider) volumeNamespaces(ctx context.Context) ([]string, error) {
	if ns, ok := NamespaceFromContext(ctx); ok {
		return []string{ns}, nil
	}
	return c.watchedNamespaces(ctx)
}

// mountedSources counts container mounts by "namespace|source path". A volume
// is in use when its _data directory is the source of any container mount.
func (c *ContainerdProvider) mountedSources(ctx context.Context) (map[string][]string, error) {
	records, _, err := c.scan(ctx)
	if err != nil {
		return nil, err
	}
	used := map[string][]string{}
	for _, rec := range records {
		spec := rec.specOf(ctx)
		if spec == nil {
			continue
		}
		for _, m := range spec.Mounts {
			key := rec.ns + "|" + filepath.Clean(m.Source)
			used[key] = append(used[key], shortID(rec.ctr.ID()))
		}
	}
	return used, nil
}

func (c *ContainerdProvider) volumeProtocol(rec volumeRecord, refs int) protocol.Volume {
	created := ""
	if !rec.created.IsZero() {
		created = rec.created.UTC().Format(time.RFC3339)
	}
	return protocol.Volume{
		Name:       rec.name,
		Driver:     "local",
		Mountpoint: rec.mountpoint,
		CreatedAt:  created,
		Labels:     rec.labels,
		Scope:      "local",
		UsageData:  &protocol.VolumeUsage{Size: dirSize(rec.mountpoint), RefCount: int64(refs)},
	}
}

// findVolume locates a volume by name across the namespaces in scope. A name in
// more than one namespace is ambiguous and must be pinned with ?ns=.
func (c *ContainerdProvider) findVolume(ctx context.Context, name string) (volumeRecord, error) {
	nss, err := c.volumeNamespaces(ctx)
	if err != nil {
		return volumeRecord{}, err
	}
	var found []volumeRecord
	store := c.volumes()
	for _, ns := range nss {
		if rec, ok := store.readVolume(ns, name); ok {
			found = append(found, rec)
		}
	}
	switch len(found) {
	case 0:
		return volumeRecord{}, fmt.Errorf("volume %s: not found", name)
	case 1:
		return found[0], nil
	default:
		return volumeRecord{}, fmt.Errorf("%w: volume %s exists in %d namespaces; specify the namespace", ErrAmbiguousContainer, name, len(found))
	}
}

func (c *ContainerdProvider) ListVolumes(ctx context.Context) ([]protocol.Volume, error) {
	nss, err := c.volumeNamespaces(ctx)
	if err != nil {
		return nil, err
	}
	used, err := c.mountedSources(ctx)
	if err != nil {
		return nil, err
	}
	out := []protocol.Volume{}
	for _, ns := range nss {
		for _, rec := range c.volumes().list(ns) {
			refs := len(used[ns+"|"+filepath.Clean(rec.mountpoint)])
			out = append(out, c.volumeProtocol(rec, refs))
		}
	}
	return out, nil
}

func (c *ContainerdProvider) InspectVolume(ctx context.Context, name string) (*protocol.Volume, error) {
	rec, err := c.findVolume(ctx, name)
	if err != nil {
		return nil, err
	}
	used, err := c.mountedSources(ctx)
	if err != nil {
		return nil, err
	}
	v := c.volumeProtocol(rec, len(used[rec.ns+"|"+filepath.Clean(rec.mountpoint)]))
	return &v, nil
}

func (c *ContainerdProvider) InspectVolumeDetail(ctx context.Context, name string) (volume.Volume, error) {
	v, err := c.InspectVolume(ctx, name)
	if err != nil {
		return volume.Volume{}, err
	}
	return volume.Volume{
		Name:       v.Name,
		Driver:     v.Driver,
		Mountpoint: v.Mountpoint,
		CreatedAt:  v.CreatedAt,
		Labels:     v.Labels,
		Scope:      v.Scope,
	}, nil
}

// CreateVolume makes a volume directory in the namespace on ctx (or the first
// watched one) with the metadata nerdctl reads.
func (c *ContainerdProvider) CreateVolume(ctx context.Context, opts volume.CreateOptions) (volume.Volume, error) {
	name := opts.Name
	if name == "" {
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err != nil {
			return volume.Volume{}, err
		}
		name = hex.EncodeToString(buf)
	}
	if !volumeNameRE.MatchString(name) {
		return volume.Volume{}, fmt.Errorf("invalid volume name %q", name)
	}
	if opts.Driver != "" && opts.Driver != "local" {
		return volume.Volume{}, fmt.Errorf("%w: volume driver %q is not supported on containerd (only local)", ErrNotSupported, opts.Driver)
	}
	nss, err := c.volumeNamespaces(ctx)
	if err != nil {
		return volume.Volume{}, err
	}
	ns := nss[0]
	dir := filepath.Join(c.volumes().nsDir(ns), name)
	if _, err := os.Stat(dir); err == nil {
		return volume.Volume{}, fmt.Errorf("volume %s already exists in namespace %s", name, ns)
	}
	if err := os.MkdirAll(filepath.Join(dir, volumeDataDir), 0o755); err != nil {
		return volume.Volume{}, err
	}
	meta, _ := json.Marshal(map[string]any{"labels": opts.Labels})
	if err := os.WriteFile(filepath.Join(dir, volumeMetaFile), meta, 0o644); err != nil {
		return volume.Volume{}, err
	}
	rec, ok := c.volumes().readVolume(ns, name)
	if !ok {
		return volume.Volume{}, fmt.Errorf("volume %s was not created", name)
	}
	v := c.volumeProtocol(rec, 0)
	return volume.Volume{Name: v.Name, Driver: v.Driver, Mountpoint: v.Mountpoint, CreatedAt: v.CreatedAt, Labels: v.Labels, Scope: v.Scope}, nil
}

// RemoveVolume deletes a volume and its data. A volume that a container mounts,
// running or not, is refused: removing it would pull data out from under it.
func (c *ContainerdProvider) RemoveVolume(ctx context.Context, name string, force bool) error {
	rec, err := c.findVolume(ctx, name)
	if err != nil {
		return err
	}
	used, err := c.mountedSources(ctx)
	if err != nil {
		return err
	}
	if users := used[rec.ns+"|"+filepath.Clean(rec.mountpoint)]; len(users) > 0 {
		return fmt.Errorf("volume %s is in use by container %s", name, strings.Join(users, ", "))
	}
	return os.RemoveAll(filepath.Join(c.volumes().nsDir(rec.ns), rec.name))
}

// PruneVolumes removes every volume no container mounts.
func (c *ContainerdProvider) PruneVolumes(ctx context.Context) (types.VolumesPruneReport, error) {
	report := types.VolumesPruneReport{}
	nss, err := c.volumeNamespaces(ctx)
	if err != nil {
		return report, err
	}
	used, err := c.mountedSources(ctx)
	if err != nil {
		return report, err
	}
	for _, ns := range nss {
		for _, rec := range c.volumes().list(ns) {
			if len(used[ns+"|"+filepath.Clean(rec.mountpoint)]) > 0 {
				continue
			}
			size := dirSize(rec.mountpoint)
			if err := os.RemoveAll(filepath.Join(c.volumes().nsDir(ns), rec.name)); err != nil {
				return report, err
			}
			report.VolumesDeleted = append(report.VolumesDeleted, rec.name)
			report.SpaceReclaimed += uint64(size)
		}
	}
	return report, nil
}
