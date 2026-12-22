package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"conman-agent/pkg/protocol"
)

// buildctl's sizes come from github.com/tonistiigi/units, which is decimal: the
// live daemon printed "Total: 5.78GB" for records summing to 5,784,381,918
// bytes. If a formatter change ever makes this wrong, these cases fail first.
func TestParseBuildctlSize(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"0B", 0},
		{"4.13kB", 4130},
		{"855.77MB", 855770000},
		{"5.78GB", 5780000000},
		{"1.5 TB", 1500000000000},
		{"10MB", 10000000},
		{" 5.78GB ", 5780000000},
		{"5.78 gb", 5780000000},
		{"1KiB", 1024},
		{"1GiB", 1073741824},
	}
	for _, c := range cases {
		got, err := parseBuildctlSize(c.in)
		if err != nil {
			t.Errorf("parseBuildctlSize(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("parseBuildctlSize(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestParseBuildctlSizeRejectsGarbage(t *testing.T) {
	for _, in := range []string{"", "abc", "12XB", "GB", "1.2.3GB"} {
		if _, err := parseBuildctlSize(in); err == nil {
			t.Errorf("parseBuildctlSize(%q) should fail", in)
		}
	}
}

// The real summary block, copied from a live `buildctl prune`: a tabwriter
// header row, one deleted record, then the Total line.
func TestParseBuildctlTotal(t *testing.T) {
	out := "ID\tRECLAIMABLE\tSIZE\t\tLAST ACCESSED\n" +
		"s21nyakjx002i1yj7qo5akz1m\ttrue\t4.13kB\t\t2026-12-22T16:28:20Z\n" +
		"Total:\t5.78GB\n"
	got, err := parseBuildctlTotal(out)
	if err != nil {
		t.Fatalf("parseBuildctlTotal: %v", err)
	}
	if got != 5780000000 {
		t.Errorf("Total = %d, want 5780000000", got)
	}
}

// `buildctl prune` with nothing to delete prints only the zero total.
func TestParseBuildctlTotalZero(t *testing.T) {
	got, err := parseBuildctlTotal("Total:\t0B\n")
	if err != nil {
		t.Fatalf("parseBuildctlTotal: %v", err)
	}
	if got != 0 {
		t.Errorf("Total = %d, want 0", got)
	}
}

func TestParseBuildctlTotalMissing(t *testing.T) {
	if _, err := parseBuildctlTotal("error: failed to call prune"); err == nil {
		t.Error("missing Total line should be an error")
	}
}

func TestBuildctlTableIDs(t *testing.T) {
	out := "ID\tRECLAIMABLE\tSIZE\t\tLAST ACCESSED\n" +
		"s21nyakjx002i1yj7qo5akz1m\ttrue\t4.13kB\t\t2026-12-22T16:28:20Z\n" +
		"kcv8y3qk9m0aaaaaaaaaaaaaaaa\tfalse\t855.77MB\t\t2026-12-20T09:00:00Z\n" +
		"Total:\t5.78GB\n"
	got := buildctlTableIDs(out)
	want := []string{"s21nyakjx002i1yj7qo5akz1m", "kcv8y3qk9m0aaaaaaaaaaaaaaaa"}
	if len(got) != len(want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ids[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestBuildctlTableIDsEmptyOutput(t *testing.T) {
	if ids := buildctlTableIDs("Total:\t0B\n"); len(ids) != 0 {
		t.Errorf("ids = %v, want none", ids)
	}
}

// Current buildctl emits one JSON array for `du --format '{{json .}}'`; older
// releases emitted one object per line. Both decode.
func TestParseBuildctlUsageArray(t *testing.T) {
	out := `[{"id":"aaa","mutable":false,"inUse":true,"size":4128,` +
		`"createdAt":"2026-12-22T16:26:01.027464974Z","lastUsedAt":"2026-12-22T16:28:20.510677925Z",` +
		`"usageCount":1,"parents":["bbb"],"description":"FROM docker.io/library/alpine","recordType":"regular","shared":false},` +
		`{"id":"ccc","size":100,"recordType":"source.local"}]`
	recs, err := parseBuildctlUsage([]byte(out))
	if err != nil {
		t.Fatalf("parseBuildctlUsage: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("records = %d, want 2", len(recs))
	}
	if recs[0].ID != "aaa" || !recs[0].InUse || recs[0].Size != 4128 || recs[0].RecordType != "regular" {
		t.Errorf("rec[0] = %+v", recs[0])
	}
	if len(recs[0].Parents) != 1 || recs[0].Parents[0] != "bbb" {
		t.Errorf("rec[0].Parents = %v", recs[0].Parents)
	}
	if recs[1].ID != "ccc" || recs[1].RecordType != "source.local" {
		t.Errorf("rec[1] = %+v", recs[1])
	}
}

func TestParseBuildctlUsageJSONL(t *testing.T) {
	out := "{\"id\":\"aaa\",\"size\":1}\n{\"id\":\"bbb\",\"size\":2}\n"
	recs, err := parseBuildctlUsage([]byte(out))
	if err != nil {
		t.Fatalf("parseBuildctlUsage: %v", err)
	}
	if len(recs) != 2 || recs[0].ID != "aaa" || recs[1].ID != "bbb" {
		t.Fatalf("records = %+v", recs)
	}
}

func TestParseBuildctlUsageEmptyAndGarbage(t *testing.T) {
	if recs, err := parseBuildctlUsage([]byte("  \n")); err != nil || recs != nil {
		t.Errorf("empty output = %v, %v; want nil, nil", recs, err)
	}
	if _, err := parseBuildctlUsage([]byte("error: failed to call diskusage")); err == nil {
		t.Error("garbage output should be an error")
	}
}

// du and prune are run with stderr merged into stdout, so a daemon warning can
// precede the records.
func TestParseBuildctlUsageSkipsLogPrefix(t *testing.T) {
	out := "warning: deprecated worker\n[{\"id\":\"aaa\",\"size\":1}]\n"
	recs, err := parseBuildctlUsage([]byte(out))
	if err != nil {
		t.Fatalf("parseBuildctlUsage: %v", err)
	}
	if len(recs) != 1 || recs[0].ID != "aaa" {
		t.Fatalf("records = %+v", recs)
	}
}

// Mutable and in-use records are reported, and LastUsedAt stays a pointer so
// "never used" is distinguishable from the epoch, matching the SDK shape the
// disk-usage mapper dereferences.
func TestToBuildCache(t *testing.T) {
	recs := []buildctlUsage{
		{ID: "aaa", Size: 10, RecordType: "regular", InUse: true, Shared: true, UsageCount: 3,
			CreatedAt: "2026-12-22T16:26:01.027464974Z", LastUsedAt: "2026-12-22T16:28:20.510677925Z"},
		{ID: "bbb", Size: 20, RecordType: "source.local", Mutable: true},
	}
	got := toBuildCache(recs)
	if len(got) != 2 {
		t.Fatalf("records = %d, want 2", len(got))
	}
	if got[0].LastUsedAt == nil || !got[0].InUse || !got[0].Shared || got[0].UsageCount != 3 {
		t.Errorf("rec[0] = %+v", got[0])
	}
	if got[0].Type != "regular" || got[0].Description != "" {
		t.Errorf("rec[0] type/description = %q/%q", got[0].Type, got[0].Description)
	}
	if got[1].LastUsedAt != nil {
		t.Errorf("rec[1].LastUsedAt = %v, want nil", got[1].LastUsedAt)
	}
	if got[0].CreatedAt.IsZero() {
		t.Error("rec[0].CreatedAt should be parsed")
	}
}

// isolateBuildctl points PATH and BUILDKIT_SOCKET at a controlled directory so
// availability does not depend on the developer's machine.
func isolateBuildctl(t *testing.T, withBinary, withSocket bool) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if withBinary {
		name := buildctlBinary
		if goruntime.GOOS == "windows" {
			name += ".bat"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("@echo off\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if withSocket {
		sock := filepath.Join(dir, "buildkitd.sock")
		if err := os.WriteFile(sock, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BUILDKIT_SOCKET", sock)
	} else {
		t.Setenv("BUILDKIT_SOCKET", filepath.Join(dir, "missing", "buildkitd.sock"))
	}
	return dir
}

func TestBuildkitAvailableMissingBinary(t *testing.T) {
	isolateBuildctl(t, false, true)
	_, _, err := buildkitAvailable()
	if !errors.Is(err, ErrNotSupported) {
		t.Fatalf("err = %v, want ErrNotSupported", err)
	}
	if !strings.Contains(err.Error(), buildctlBinary) {
		t.Errorf("reason should name the missing binary: %v", err)
	}
}

// A missing socket is the normal state for an agent container that has buildctl
// in its image but no buildkitd.sock mounted, so the message has to say what to
// mount.
func TestBuildkitAvailableMissingSocket(t *testing.T) {
	isolateBuildctl(t, true, false)
	_, _, err := buildkitAvailable()
	if !errors.Is(err, ErrNotSupported) {
		t.Fatalf("err = %v, want ErrNotSupported", err)
	}
	if !strings.Contains(err.Error(), "BUILDKIT_SOCKET") {
		t.Errorf("reason should name the override: %v", err)
	}
}

func TestBuildkitAvailableBothPresent(t *testing.T) {
	dir := isolateBuildctl(t, true, true)
	bin, socket, err := buildkitAvailable()
	if err != nil {
		t.Fatalf("buildkitAvailable: %v", err)
	}
	if bin == "" {
		t.Error("empty binary path")
	}
	if socket != filepath.Join(dir, "buildkitd.sock") {
		t.Errorf("socket = %q", socket)
	}
}

func TestBuildkitSocketPathDefault(t *testing.T) {
	t.Setenv("BUILDKIT_SOCKET", "")
	if got := buildkitSocketPath(); got != defaultBuildkitSocket {
		t.Errorf("default socket = %q, want %q", got, defaultBuildkitSocket)
	}
	t.Setenv("BUILDKIT_SOCKET", "/custom/buildkitd.sock")
	if got := buildkitSocketPath(); got != "/custom/buildkitd.sock" {
		t.Errorf("overridden socket = %q", got)
	}
}

// The capability must track availability: it is what disables the UI button,
// and a wrongly-supported capability turns the button into a guaranteed error.
func TestContainerdBuildCacheCapability(t *testing.T) {
	t.Run("unsupported without buildctl", func(t *testing.T) {
		isolateBuildctl(t, false, true)
		c := &ContainerdProvider{}
		cap := c.Capabilities(context.Background())[protocol.CapBuildCachePrune]
		if cap.Supported {
			t.Fatal("buildcache.prune must be unsupported without buildctl")
		}
		if cap.Reason == "" {
			t.Error("unsupported capability needs a reason")
		}
	})

	// The supported branch needs a buildctl that is also runnable, which no
	// portable fake is; asserting via the probe keeps the two in step.
	t.Run("probe agrees with capability", func(t *testing.T) {
		isolateBuildctl(t, false, false)
		c := &ContainerdProvider{}
		cap := c.Capabilities(context.Background())[protocol.CapBuildCachePrune]
		if cap.Supported {
			t.Fatal("buildcache.prune must be unsupported when both are missing")
		}
		if _, _, err := buildkitAvailable(); err == nil {
			t.Fatal("probe should fail when both are missing")
		}
	})
}

// Missing buildctl must degrade to ErrNotSupported, not a runtime error, so the
// poller stays quiet and the UI explains itself instead of showing failures.
func TestContainerdPruneBuildCacheNotSupported(t *testing.T) {
	isolateBuildctl(t, false, true)
	c := &ContainerdProvider{}
	_, err := c.PruneBuildCache(context.Background())
	if !errors.Is(err, ErrNotSupported) {
		t.Fatalf("err = %v, want ErrNotSupported", err)
	}
}

// An unavailable build cache must not take the whole df down with it, and must
// not log or error - the poller runs every few minutes.
func TestContainerdBuildCacheRecordsDegradeToNil(t *testing.T) {
	isolateBuildctl(t, false, false)
	c := &ContainerdProvider{}
	if recs := c.buildCacheRecords(context.Background()); recs != nil {
		t.Errorf("records = %v, want nil", recs)
	}
}
