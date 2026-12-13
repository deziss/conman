//go:build windows

package logparse

import (
	"os"

	"golang.org/x/sys/windows"
)

// openTailable opens a log file for following.
//
// Go's os.Open requests FILE_SHARE_READ|FILE_SHARE_WRITE but not
// FILE_SHARE_DELETE, and on Windows a file cannot be renamed while any handle
// lacks delete sharing. A follower using os.Open would therefore hold the
// runtime's active log file and make every rotation fail with EBUSY/ sharing
// violation, so the reader must share delete. With it, the rotator's rename
// succeeds and the retired handle keeps draining to EOF, which is exactly the
// rename-rotation contract the follower implements.
func openTailable(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(p,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}
