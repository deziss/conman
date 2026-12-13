//go:build windows

package hostenv

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// pidNSInode has no Windows equivalent; the caller treats "not available" as
// "no evidence", which is what keeps the Windows verdict environmental.
func pidNSInode() (uint64, bool) { return 0, false }

// serviceExists reports whether the service control manager knows the named
// service. Opening a service for a status query does not require elevation.
func serviceExists(name string) bool {
	m, err := mgr.Connect()
	if err != nil {
		return false
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return false
	}
	defer s.Close()
	_, err = s.Query()
	return err == nil
}

// Elevated reports whether the current process token is elevated, which on
// Windows is what "running as administrator" actually means (an administrator
// in a medium-IL token cannot register a service).
func Elevated() bool {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return false
	}
	defer tok.Close()
	return tok.IsElevated()
}
