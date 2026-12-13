//go:build !windows

package logparse

import "os"

// openTailable opens a log file for following. On POSIX systems an open file
// does not block its directory entry from being renamed, so the standard open
// is enough: the rotator can move the file aside while the reader keeps
// draining it.
func openTailable(path string) (*os.File, error) {
	return os.Open(path)
}
