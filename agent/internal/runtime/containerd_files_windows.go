//go:build windows

package runtime

import (
	"context"
	"fmt"
	"io"

	"conman-agent/pkg/protocol"
)

// reasonWindowsFiles explains why container file access is unavailable on
// Windows. The Unix implementation walks /proc/<pid>/root with *at syscalls and
// O_NOFOLLOW descriptors; Windows has neither /proc nor that class of open, so
// there is no safe equivalent and the capability is reported as unsupported
// rather than approximated by an exec shell-out.
const reasonWindowsFiles = "container file access is not available on Windows containerd (no /proc root and no O_NOFOLLOW directory handles)"

func (c *ContainerdProvider) filesUnsupported(op, id string) error {
	return fmt.Errorf("%w: %s for container %s", ErrNotSupported, op, reasonWindowsFiles)
}

// fileAccessCapabilities is the files.read/files.write pair for this build: the
// capability map must say no, so the UI disables the file browser instead of
// sending requests that always fail.
func fileAccessCapabilities() (protocol.Capability, protocol.Capability) {
	uns := no(reasonWindowsFiles)
	return uns, uns
}

func (c *ContainerdProvider) ListContainerFiles(ctx context.Context, id string, p string) ([]FileEntry, error) {
	return nil, c.filesUnsupported("list files", id)
}

func (c *ContainerdProvider) DownloadContainerFile(ctx context.Context, id string, p string) (io.ReadCloser, error) {
	return nil, c.filesUnsupported("download a file", id)
}

func (c *ContainerdProvider) UploadToContainer(ctx context.Context, id string, dstPath string, tarStream io.Reader, allowOverwriteDirWithFile bool) error {
	return c.filesUnsupported("upload to", id)
}
