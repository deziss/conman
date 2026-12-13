//go:build !windows

package runtime

import (
	"syscall"
	"testing"
)

func TestParseSignal(t *testing.T) {
	cases := map[string]syscall.Signal{
		"": syscall.SIGKILL, "KILL": syscall.SIGKILL, "sigterm": syscall.SIGTERM,
		"HUP": syscall.SIGHUP, "9": syscall.Signal(9), "SIGUSR1": syscall.SIGUSR1,
	}
	for in, want := range cases {
		got, err := parseSignal(in)
		if err != nil || got != want {
			t.Errorf("parseSignal(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"NOPE", "0", "65"} {
		if _, err := parseSignal(bad); err == nil {
			t.Errorf("parseSignal(%q) accepted", bad)
		}
	}
}
