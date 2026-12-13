//go:build !windows

package runtime

import (
	"os"
	"strconv"
	"strings"

	"conman-agent/pkg/protocol"
)

// statsCapabilities is the container.stats/container.top pair for this build:
// every source both features read from exists on Linux.
func statsCapabilities() (stats, top protocol.Capability) {
	return yes("native"), yes("native")
}

// hostCPUSample reads the host CPU total and online CPU count. The total is the
// sum of every jiffy column of /proc/stat converted to nanoseconds, which is
// what makes cpuPercent a host-relative utilisation like Docker's.
func hostCPUSample() (uint64, uint32) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0
	}
	total, _ := parseProcStatTotal(string(raw))
	return total, uint32(numOnlineCPUs())
}

// numOnlineCPUs counts the CPUs in the sysfs online list, which is a
// comma-separated set of indices and ranges ("0-3,8").
func numOnlineCPUs() int {
	raw, err := os.ReadFile("/sys/devices/system/cpu/online")
	if err != nil {
		return 1
	}
	n := 0
	for _, part := range strings.Split(strings.TrimSpace(string(raw)), ",") {
		lo, hi, found := strings.Cut(part, "-")
		a, err1 := strconv.Atoi(lo)
		if err1 != nil {
			continue
		}
		b := a
		if found {
			b, _ = strconv.Atoi(hi)
		}
		n += b - a + 1
	}
	if n == 0 {
		return 1
	}
	return n
}

// netSample reads the network counters of the task's network namespace.
func netSample(pid uint32) map[string]netCounters {
	if pid == 0 {
		return nil
	}
	raw, err := os.ReadFile("/proc/" + strconv.FormatUint(uint64(pid), 10) + "/net/dev")
	if err != nil {
		return nil
	}
	return parseProcNetDev(string(raw))
}

// procCmdline reads /proc/<pid>/cmdline, returning "" when the process is gone.
func procCmdline(pid uint32) string {
	raw, err := os.ReadFile("/proc/" + strconv.FormatUint(uint64(pid), 10) + "/cmdline")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.ReplaceAll(strings.TrimRight(string(raw), "\x00"), "\x00", " "))
}
