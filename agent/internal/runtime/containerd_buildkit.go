package runtime

// Build cache on containerd lives in BuildKit, not in containerd itself: the
// cache records are held by the buildkitd worker in the containerd "buildkit"
// namespace. There is no containerd API for them, but buildkitd always serves
// its own gRPC socket, and `buildctl` speaks it. So the agent shells out to
// buildctl exactly like it shells out to nerdctl and trivy: the binary is a
// host (or image) dependency, and the capability reports unsupported when it
// is not there.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
)

const (
	// buildctlBinary is the BuildKit client. It is statically linked upstream,
	// so the agent image ships it (see agent/Dockerfile).
	buildctlBinary = "buildctl"

	// defaultBuildkitSocket is buildkitd's default listen address.
	defaultBuildkitSocket = "/run/buildkit/buildkitd.sock"

	// buildctlJSONFormat asks buildctl for machine readable records. It must be
	// passed as --format, never -f: on both `du` and `prune` the short flag is
	// --filter.
	buildctlJSONFormat = "{{json .}}"

	// buildctlDUTimeout bounds a cache listing. It only reads metadata.
	buildctlDUTimeout = 30 * time.Second

	// buildctlPruneTimeout bounds a prune, which can delete many gigabytes of
	// snapshots and legitimately takes a while on a busy host.
	buildctlPruneTimeout = 5 * time.Minute
)

// buildctlOnHost reports whether the BuildKit client is installed, and where.
func buildctlOnHost() (string, bool) {
	p, err := exec.LookPath(buildctlBinary)
	return p, err == nil
}

// buildkitSocketPath is the buildkitd socket the agent talks to. It is
// overridable because buildkitd may listen elsewhere, and because the agent
// container needs the host socket bind-mounted at the same path.
func buildkitSocketPath() string {
	return envOr("BUILDKIT_SOCKET", defaultBuildkitSocket)
}

// reasons shown when build-cache support is unavailable on this host. They are
// host facts: what is missing, not what is unbuilt.
const (
	reasonCtrdNoBuildctl = "build cache needs the buildctl binary on the agent host (not found on PATH)"
	reasonCtrdNoBuildkit = "build cache needs the BuildKit daemon socket, which is not present in the agent; mount the host buildkitd.sock into the agent container (path overridable with BUILDKIT_SOCKET)"
)

// buildkitProbe reports where buildctl and its socket are, or the reason the
// build cache cannot be reached. The reason is surfaced to operators as the
// capability reason and as the error text behind the UI action.
func buildkitProbe() (bin, socket, reason string) {
	bin, ok := buildctlOnHost()
	if !ok {
		return "", "", reasonCtrdNoBuildctl
	}
	socket = buildkitSocketPath()
	if _, statErr := os.Stat(socket); statErr != nil {
		return "", socket, fmt.Sprintf("%s (%s)", reasonCtrdNoBuildkit, socket)
	}
	return bin, socket, ""
}

// buildkitUnavailableReason is the capability reason for an unreachable cache.
func buildkitUnavailableReason() string {
	_, _, reason := buildkitProbe()
	return reason
}

// buildkitAvailable returns the buildctl binary and socket to use, or an
// ErrNotSupported describing what is missing.
func buildkitAvailable() (bin, socket string, err error) {
	bin, socket, reason := buildkitProbe()
	if reason != "" {
		return "", "", fmt.Errorf("%w: %s", ErrNotSupported, reason)
	}
	return bin, socket, nil
}

// buildctlCLI runs buildctl against one buildkitd socket.
type buildctlCLI struct {
	bin    string
	socket string
}

func newBuildctlCLI(bin, socket string) buildctlCLI {
	return buildctlCLI{bin: bin, socket: socket}
}

// argv prepends the global flag that selects the daemon.
func (b buildctlCLI) argv(args ...string) []string {
	return append([]string{"--addr", "unix://" + b.socket}, args...)
}

func (b buildctlCLI) run(ctx context.Context, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, buildctlDUTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, b.bin, b.argv(args...)...)
	return cmd.CombinedOutput()
}

// buildctlUsage is one cache record as buildctl's `{{json .}}` template emits
// it. The field set is buildkit's client.UsageInfo; note there is no
// "reclaimable" key in the template output, only in the text table.
type buildctlUsage struct {
	ID          string   `json:"id"`
	Mutable     bool     `json:"mutable"`
	InUse       bool     `json:"inUse"`
	Size        int64    `json:"size"`
	CreatedAt   string   `json:"createdAt"`
	LastUsedAt  string   `json:"lastUsedAt"`
	UsageCount  int      `json:"usageCount"`
	Parents     []string `json:"parents"`
	Description string   `json:"description"`
	RecordType  string   `json:"recordType"`
	Shared      bool     `json:"shared"`
}

// parseBuildctlUsage decodes buildctl template output. Current buildctl writes
// one JSON array holding every record; older builds wrote one object per line,
// so a stream decoder is used as a fallback.
func parseBuildctlUsage(out []byte) ([]buildctlUsage, error) {
	// buildctl writes its logs to stderr, and callers capture the streams
	// together, so skip anything ahead of the first record.
	if start := bytes.IndexAny(out, "[{"); start >= 0 {
		out = bytes.TrimSpace(out[start:])
	}
	if len(out) == 0 {
		return nil, nil
	}
	if out[0] == '[' {
		var recs []buildctlUsage
		if err := json.Unmarshal(out, &recs); err != nil {
			return nil, fmt.Errorf("decode buildctl records: %w", err)
		}
		return recs, nil
	}
	var recs []buildctlUsage
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var r buildctlUsage
		if err := dec.Decode(&r); err != nil {
			return nil, fmt.Errorf("decode buildctl records: %w", err)
		}
		recs = append(recs, r)
	}
	return recs, nil
}

func parseBuildctlTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.IsZero() {
		return time.Time{}, false
	}
	return t, true
}

// toBuildCache maps buildctl records onto the Docker SDK shape the disk-usage
// report is built from. Mutable records are internal buildkit scratch and have
// no Docker equivalent, but they occupy the same cache storage, so they are
// reported like any other record.
func toBuildCache(recs []buildctlUsage) []*types.BuildCache {
	out := make([]*types.BuildCache, 0, len(recs))
	for _, r := range recs {
		bc := &types.BuildCache{
			ID:          r.ID,
			Parents:     r.Parents,
			Type:        r.RecordType,
			Description: r.Description,
			InUse:       r.InUse,
			Shared:      r.Shared,
			Size:        r.Size,
			UsageCount:  r.UsageCount,
		}
		if t, ok := parseBuildctlTime(r.CreatedAt); ok {
			bc.CreatedAt = t
		}
		if t, ok := parseBuildctlTime(r.LastUsedAt); ok {
			lu := t
			bc.LastUsedAt = &lu
		}
		out = append(out, bc)
	}
	return out
}

// buildCacheUsage lists the buildkit cache records. It returns ErrNotSupported
// when buildctl or its socket is missing, and a plain error when the daemon
// refuses the call; callers in the disk-usage poller treat both as "no build
// cache data this poll" rather than failing the whole df.
func (b buildctlCLI) buildCacheUsage(ctx context.Context) ([]*types.BuildCache, error) {
	out, err := b.run(ctx, "du", "--format="+buildctlJSONFormat)
	if err != nil {
		return nil, fmt.Errorf("buildctl du: %w: %s", err, strings.TrimSpace(string(out)))
	}
	recs, err := parseBuildctlUsage(out)
	if err != nil {
		return nil, err
	}
	return toBuildCache(recs), nil
}

// buildCacheRecords is the build-cache part of containerd's disk usage, on a
// best-effort basis: no buildctl, no socket or a daemon error all yield nil,
// which leaves the rest of the df report intact and logs nothing.
func (c *ContainerdProvider) buildCacheRecords(ctx context.Context) []*types.BuildCache {
	bin, socket, err := buildkitAvailable()
	if err != nil {
		return nil
	}
	cli := newBuildctlCLI(bin, socket)
	recs, err := cli.buildCacheUsage(ctx)
	if err != nil {
		return nil
	}
	return recs
}

// sizeUnitRE matches buildctl's human sizes: "0B", "4.13kB", "855.77MB",
// "5.78GB", "1.5 TB".
var sizeUnitRE = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([A-Za-z]{0,3})$`)

// parseBuildctlSize converts buildctl's human size to bytes.
//
// BuildKit formats sizes with github.com/tonistiigi/units, which is decimal
// (SI): kB/MB/GB/TB are 1000^n. That was verified against a live daemon by
// summing the exact byte sizes from `buildctl du --format '{{json .}}'`
// (5,784,381,918 B) and comparing with the printed "Total: 5.78GB". Binary
// suffixes (KiB, MiB, ...) are accepted defensively as 1024^n in case a future
// buildctl switches formatter.
func parseBuildctlSize(s string) (int64, error) {
	m := sizeUnitRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, fmt.Errorf("unrecognised size %q", s)
	}
	value, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, fmt.Errorf("unrecognised size %q: %w", s, err)
	}
	unit := strings.ToLower(m[2])
	mult := float64(1)
	switch unit {
	case "", "b":
		mult = 1
	case "kb", "mb", "gb", "tb", "pb":
		mult = pow(1000, siExponent(unit[0]))
	case "kib", "mib", "gib", "tib", "pib":
		mult = pow(1024, siExponent(unit[0]))
	default:
		return 0, fmt.Errorf("unknown size unit %q", m[2])
	}
	return int64(value * mult), nil
}

// siExponent is the power for a size prefix: k=1, m=2, g=3, t=4, p=5.
func siExponent(prefix byte) int {
	switch prefix {
	case 'k':
		return 1
	case 'm':
		return 2
	case 'g':
		return 3
	case 't':
		return 4
	case 'p':
		return 5
	default:
		return 0
	}
}

func pow(base float64, n int) float64 {
	m := float64(1)
	for i := 0; i < n; i++ {
		m *= base
	}
	return m
}

// parseBuildctlTotal reads the trailing "Total:\t5.78GB" summary line that
// buildctl prints after prune (and after du, where it follows "Reclaimable:").
// The last such line wins.
func parseBuildctlTotal(out string) (int64, error) {
	var last string
	found := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(strings.ReplaceAll(line, "\t", " "))
		if !strings.HasPrefix(line, "Total:") {
			continue
		}
		last = strings.TrimSpace(strings.TrimPrefix(line, "Total:"))
		found = true
	}
	if !found {
		return 0, fmt.Errorf("no Total line in buildctl output")
	}
	return parseBuildctlSize(last)
}

// buildctlTableIDs pulls the record IDs out of buildctl's text table: the first
// column of every data row. Header and the Reclaimable/Total summary rows are
// skipped. tabwriter pads columns to a width but keeps the separating tab, so
// splitting on tab and trimming is enough.
func buildctlTableIDs(out string) []string {
	var ids []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		first := strings.TrimSpace(strings.SplitN(line, "\t", 2)[0])
		if first == "" || first == "ID" || strings.HasSuffix(first, ":") {
			continue
		}
		ids = append(ids, first)
	}
	return ids
}

// PruneBuildCache clears the BuildKit build cache through buildctl.
//
// The flags deliberately mirror the Docker provider, which passes an empty
// BuildCachePruneOptions: buildctl is run with no keep/filter flags and
// without --all, so exactly the same set of records is dropped (unused and
// unreferenced records; records still in use by an active build survive).
// `buildctl prune` is non-interactive - it has no --force flag and never
// prompts - so it is safe without a TTY.
//
// Reclaimed bytes come from buildctl's own "Total:" summary, and the deleted
// IDs from the rows it printed; when the table yields nothing the IDs of the
// records that were not in use before the prune are reported instead, since
// those are precisely what a non --all prune removes.
func (c *ContainerdProvider) PruneBuildCache(ctx context.Context) (types.BuildCachePruneReport, error) {
	var rep types.BuildCachePruneReport
	bin, socket, err := buildkitAvailable()
	if err != nil {
		return rep, err
	}
	cli := newBuildctlCLI(bin, socket)

	// Best effort: an unavailable listing must not stop the prune itself.
	before, _ := cli.buildCacheUsage(ctx)
	var unused []string
	for _, r := range before {
		if !r.InUse {
			unused = append(unused, r.ID)
		}
	}

	pctx, cancel := context.WithTimeout(ctx, buildctlPruneTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, cli.bin, cli.argv("prune")...)
	// No stdin: buildctl must not sit on a terminal read if a future version
	// ever decides to confirm.
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.CombinedOutput()
	text := string(out)
	if err != nil {
		msg := strings.TrimSpace(text)
		if msg == "" {
			msg = err.Error()
		}
		return rep, fmt.Errorf("buildctl prune: %s", msg)
	}

	space, perr := parseBuildctlTotal(text)
	if perr != nil {
		// The prune succeeded but its summary could not be read; report the
		// deletions with an unknown reclaimed size rather than failing.
		space = 0
	}
	if space > 0 {
		rep.SpaceReclaimed = uint64(space)
	}
	if ids := buildctlTableIDs(text); len(ids) > 0 {
		rep.CachesDeleted = ids
	} else if rep.SpaceReclaimed > 0 {
		// Bytes went away but no rows could be read, so fall back to the
		// records that were not in use beforehand: those are precisely what a
		// prune without --all removes. When nothing was reclaimed the table is
		// legitimately empty and the list stays empty.
		rep.CachesDeleted = unused
	}
	return rep, nil
}
