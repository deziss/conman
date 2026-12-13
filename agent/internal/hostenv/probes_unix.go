//go:build !windows

package hostenv

import (
	"os"
	"regexp"
	"strconv"
)

// nsInodeRe extracts the inode from a "pid:[123456]" namespace link target.
var nsInodeRe = regexp.MustCompile(`\[(\d+)\]`)

// pidNSInode reads the inode of this process's PID namespace. On Linux the host
// namespace is 0xEFFFFFFC; anything else means a container (or at least a
// private PID namespace, which is the same thing for our purposes).
func pidNSInode() (uint64, bool) {
	target, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return 0, false
	}
	m := nsInodeRe.FindStringSubmatch(target)
	if m == nil {
		return 0, false
	}
	ino, err := strconv.ParseUint(m[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return ino, true
}

// serviceExists has no meaning on unix for this decision; systemd unit probing
// is done by the installer, which needs elevation anyway.
func serviceExists(string) bool { return false }

// Elevated is root-or-not. sudo -n is tried separately by the installer when
// this is false.
func Elevated() bool { return os.Geteuid() == 0 }
