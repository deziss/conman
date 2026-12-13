//go:build windows

package runtime

import (
	"runtime"

	"conman-agent/pkg/protocol"
)

// reasonWindowsStats explains that the per-container numbers which come from
// /proc or the Linux cgroup shim do not exist on Windows. Memory and PID counts
// still arrive from the task's own metrics, so stats stays supported with this
// reason attached rather than being withdrawn outright.
const reasonWindowsStats = "on Windows containerd, CPU percentage and network counters are unavailable (no /proc and no cgroup metrics from the runhcs shim); memory and process counts are still reported"

// reasonWindowsTop explains that ContainerTop lists the PIDs the shim reported
// but cannot supply a command line for any of them.
const reasonWindowsTop = "on Windows containerd, top lists PIDs but the command column is empty (no /proc/<pid>/cmdline)"

// statsCapabilities is the container.stats/container.top pair for this build.
// Both remain supported because each still returns real data; the reason keeps
// the UI from presenting an all-zero chart as a healthy reading.
func statsCapabilities() (stats, top protocol.Capability) {
	return protocol.Capability{Supported: true, Via: "native", Reason: reasonWindowsStats},
		protocol.Capability{Supported: true, Via: "native", Reason: reasonWindowsTop}
}

// On Windows there is no /proc or /sys. containerd's Linux task metrics are not
// produced by the runhcs shim either, so the container-side numbers arrive
// already zeroed by sampleTask; what these readers supply is only the host
// denominator used to turn a CPU delta into a percentage.
//
// Returning 0 for the host total makes cpuPercent report 0 rather than a number
// derived from a source that does not exist here. Reporting a plausible-looking
// figure from an unrelated counter would be worse than reporting none: the value
// is charted over time and compared against other hosts.

// hostCPUSample has no /proc/stat on Windows.
func hostCPUSample() (uint64, uint32) { return 0, uint32(runtime.NumCPU()) }

func numOnlineCPUs() int { return runtime.NumCPU() }

// netSample would need the container's HNS endpoint statistics, which are not
// reachable from the task PID. Container networking stats are therefore absent
// on Windows, and the capability map says so where it matters.
func netSample(uint32) map[string]netCounters { return nil }

// procCmdline has no /proc/<pid>/cmdline. ContainerTop still lists the PIDs the
// shim reported, just without a command line.
func procCmdline(uint32) string { return "" }
