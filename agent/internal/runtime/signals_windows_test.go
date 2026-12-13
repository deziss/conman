//go:build windows

package runtime

import (
	"syscall"
	"testing"
)

// Windows containers get the signals Go actually defines. Rejecting the rest is
// the point of the test: accepting them would let the UI offer actions that can
// never be delivered.
func TestParseSignal(t *testing.T) {
	cases := map[string]syscall.Signal{
		"": syscall.SIGKILL, "KILL": syscall.SIGKILL, "sigterm": syscall.SIGTERM,
		"HUP": syscall.SIGHUP, "9": syscall.Signal(9), "TERM": syscall.SIGTERM,
	}
	for in, want := range cases {
		got, err := parseSignal(in)
		if err != nil || got != want {
			t.Errorf("parseSignal(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	// POSIX-only names and out-of-range numbers are refused.
	for _, bad := range []string{"NOPE", "0", "65", "USR1", "USR2", "CHLD", "CONT", "STOP", "TSTP", "WINCH"} {
		if _, err := parseSignal(bad); err == nil {
			t.Errorf("parseSignal(%q) accepted", bad)
		}
	}
}
