package runtime

import (
	"context"
	"runtime"
	"testing"

	"conman-agent/pkg/protocol"
)

// The capability map must stay complete, and the two OS-specific pairs must
// agree with what the OS-specific implementations actually do. A Windows agent
// that advertises plain native stats makes the UI chart a permanently zero
// reading as if it were a healthy one.
func TestContainerdCapabilitiesOSSpecificPairs(t *testing.T) {
	c := &ContainerdProvider{}
	caps := c.Capabilities(context.Background())

	for _, k := range allCapabilityKeys {
		if _, ok := caps[k]; !ok {
			t.Errorf("capability %q missing from the map", k)
		}
	}

	stats, top := caps[protocol.CapContainerStats], caps[protocol.CapContainerTop]
	files := caps[protocol.CapContainerFilesRead]

	// Both figures come from the same per-OS pair the stats readers supply, so
	// the map cannot drift away from the implementation.
	wantStats, wantTop := statsCapabilities()
	if stats != wantStats {
		t.Errorf("container.stats = %+v, want %+v", stats, wantStats)
	}
	if top != wantTop {
		t.Errorf("container.top = %+v, want %+v", top, wantTop)
	}

	if runtime.GOOS == "windows" {
		if files.Supported {
			t.Error("container.files.read must be unsupported on Windows (no /proc root)")
		}
		if files.Reason == "" {
			t.Error("unsupported files capability needs a reason")
		}
		if !stats.Supported || stats.Reason == "" {
			t.Errorf("container.stats on Windows = %+v, want supported with a reason", stats)
		}
		if !top.Supported || top.Reason == "" {
			t.Errorf("container.top on Windows = %+v, want supported with a reason", top)
		}
		return
	}

	if !files.Supported {
		t.Errorf("container.files.read = %+v, want supported on %s", files, runtime.GOOS)
	}
	if stats.Reason != "" || top.Reason != "" {
		t.Errorf("stats/top on %s should be unqualified: %+v %+v", runtime.GOOS, stats, top)
	}
}
