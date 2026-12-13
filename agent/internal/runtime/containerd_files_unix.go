//go:build !windows

package runtime

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
	"time"

	"conman-agent/pkg/protocol"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/errdefs"
	"github.com/cyphar/filepath-securejoin"
	"golang.org/x/sys/unix"
)

// reasonStoppedFiles explains why file access is refused for a container with
// no running task. A snapshot mount would need CAP_SYS_ADMIN, which the agent
// does not assume, so the operator gets the reason instead.
const reasonStoppedFiles = "container is not running: file access reads /proc/<pid>/root and needs a running task"

// fileAccessCapabilities is the files.read/files.write pair for this build. It
// is reported by the provider so the UI gates on what this host can really do.
func fileAccessCapabilities() (protocol.Capability, protocol.Capability) {
	return yes("native"), yes("native")
}

// containerRoot opens the root filesystem of a running container through
// /proc/<pid>/root. The returned handle is what securejoin resolves paths
// against, so symlinks inside the container can never reach the host.
func (c *ContainerdProvider) containerRoot(ctx context.Context, id string) (*os.File, error) {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return nil, err
	}
	task, err := ctr.Task(nctx, nil)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return nil, fmt.Errorf("%w: %s", ErrNotSupported, reasonStoppedFiles)
		}
		return nil, err
	}
	status, err := task.Status(nctx)
	if err != nil {
		return nil, err
	}
	if status.Status != containerd.Running {
		return nil, fmt.Errorf("%w: %s", ErrNotSupported, reasonStoppedFiles)
	}
	root, err := os.Open(fmt.Sprintf("/proc/%d/root", task.Pid()))
	if err != nil {
		return nil, fmt.Errorf("open container root: %w (the agent needs CAP_SYS_PTRACE and pid: host)", err)
	}
	return root, nil
}

// fallbackToExec reports whether a /proc root open failed for a reason the exec
// fallback can work around (no ptrace access) rather than a real error.
func fallbackToExec(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)
}

// cleanContainerPath turns a user path into a root-relative path that
// securejoin accepts. Absolute and relative paths both mean "inside the root".
func cleanContainerPath(p string) string {
	if p == "" {
		return "/"
	}
	return path.Clean("/" + p)
}

func (c *ContainerdProvider) ListContainerFiles(ctx context.Context, id string, p string) ([]FileEntry, error) {
	root, err := c.containerRoot(ctx, id)
	if err != nil {
		if fallbackToExec(err) {
			return c.execList(ctx, id, p)
		}
		return nil, err
	}
	defer root.Close()

	handle, err := securejoin.OpenatInRoot(root, cleanContainerPath(p))
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	// OpenatInRoot returns an O_PATH handle, which cannot be listed; reopen it.
	dir, err := securejoin.Reopen(handle, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, FileEntry{
			Name:    e.Name(),
			Size:    info.Size(),
			Mode:    info.Mode().String(),
			ModTime: info.ModTime().UTC().Format("2006-01-02T15:04:05Z07:00"),
			IsDir:   info.IsDir(),
		})
	}
	return out, nil
}

// execList is the fallback listing: `ls -la` inside the container, parsed by
// the same parser the Docker exec path uses.
func (c *ContainerdProvider) execList(ctx context.Context, id, p string) ([]FileEntry, error) {
	res, err := c.ExecOnce(ctx, id, []string{"ls", "-la", cleanContainerPath(p)})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("ls failed in container (exit %d): %s", res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	return parseLsOutput(string(res.Stdout)), nil
}

// DownloadContainerFile streams a tar of the file or directory at p.
// Symlinks are archived as links and never followed.
func (c *ContainerdProvider) DownloadContainerFile(ctx context.Context, id string, p string) (io.ReadCloser, error) {
	root, err := c.containerRoot(ctx, id)
	if err != nil {
		if fallbackToExec(err) {
			return c.execTar(ctx, id, p)
		}
		return nil, err
	}
	handle, err := securejoin.OpenatInRoot(root, cleanContainerPath(p))
	if err != nil {
		root.Close()
		return nil, err
	}
	target, err := securejoin.Reopen(handle, unix.O_RDONLY|unix.O_CLOEXEC)
	handle.Close()
	if err != nil {
		root.Close()
		return nil, err
	}
	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		name := path.Base(cleanContainerPath(p))
		err := tarEntry(tw, target, name)
		if cerr := tw.Close(); err == nil {
			err = cerr
		}
		target.Close()
		root.Close()
		pw.CloseWithError(err)
	}()
	return pr, nil
}

// execTar is the fallback download: `tar -c` inside the container.
func (c *ContainerdProvider) execTar(ctx context.Context, id, p string) (io.ReadCloser, error) {
	clean := cleanContainerPath(p)
	res, err := c.ExecOnce(ctx, id, []string{"tar", "-c", "-C", path.Dir(clean), path.Base(clean)})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("tar failed in container (exit %d): %s", res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	return io.NopCloser(strings.NewReader(string(res.Stdout))), nil
}

// tarEntry writes f (a file, directory or symlink opened inside the root) under
// name. Directories are walked through their handles, so a concurrent rename
// inside the container cannot redirect the read to another path.
func tarEntry(tw *tar.Writer, f *os.File, name string) error {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		if err := tw.WriteHeader(&tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: int64(st.Mode & 0o7777), ModTime: timeOf(st)}); err != nil {
			return err
		}
		entries, err := f.ReadDir(-1)
		if err != nil {
			return err
		}
		for _, e := range entries {
			child := e.Name()
			if err := tarChild(tw, f, child, name+"/"+child); err != nil {
				return err
			}
		}
		return nil
	case unix.S_IFREG:
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: int64(st.Mode & 0o7777), Size: st.Size, ModTime: timeOf(st)}); err != nil {
			return err
		}
		_, err := io.Copy(tw, f)
		return err
	default:
		return nil
	}
}

// tarChild archives one directory entry relative to its parent handle.
func tarChild(tw *tar.Writer, parent *os.File, child, name string) error {
	pfd := int(parent.Fd())
	var st unix.Stat_t
	if err := unix.Fstatat(pfd, child, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		buf := make([]byte, unix.PathMax)
		n, err := unix.Readlinkat(pfd, child, buf)
		if err != nil {
			return err
		}
		return tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: string(buf[:n]), Mode: 0o777, ModTime: timeOf(st)})
	case unix.S_IFDIR, unix.S_IFREG:
		fd, err := unix.Openat(pfd, child, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		f := os.NewFile(uintptr(fd), name)
		defer f.Close()
		return tarEntry(tw, f, name)
	default:
		return nil
	}
}

func timeOf(st unix.Stat_t) time.Time {
	return time.Unix(st.Mtim.Sec, st.Mtim.Nsec)
}

// allowOverwriteDirWithFile is accepted for the Docker contract; replacing a
// directory is refused either way, because a recursive delete is not offered.
// UploadToContainer extracts a tar stream under dstPath. Every entry is created
// relative to a directory handle inside the container root with O_NOFOLLOW, and
// entries that escape dstPath ("..", absolute names) are refused.
func (c *ContainerdProvider) UploadToContainer(ctx context.Context, id string, dstPath string, tarStream io.Reader, allowOverwriteDirWithFile bool) error {
	root, err := c.containerRoot(ctx, id)
	if err != nil {
		return err
	}
	defer root.Close()
	dst := cleanContainerPath(dstPath)
	dstDir, err := securejoin.OpenatInRoot(root, dst)
	if err != nil {
		return err
	}
	st, err := dstDir.Stat()
	dstDir.Close()
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("upload destination %s is not a directory", dst)
	}

	tr := tar.NewReader(tarStream)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, err := safeTarName(hdr.Name)
		if err != nil {
			return err
		}
		if err := extractEntry(root, path.Join(dst, rel), hdr, tr); err != nil {
			return fmt.Errorf("extract %s: %w", rel, err)
		}
	}
}

// safeTarName rejects archive names that are absolute or climb out of the
// destination. The result is cleaned and relative.
func safeTarName(name string) (string, error) {
	if strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return "", fmt.Errorf("refusing archive entry %q: absolute or non-portable path", name)
	}
	clean := path.Clean(name)
	if clean == "." {
		return "", nil
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("refusing archive entry %q: escapes the destination", name)
	}
	return clean, nil
}

func extractEntry(root *os.File, target string, hdr *tar.Header, body io.Reader) error {
	parent, err := securejoin.MkdirAllHandle(root, path.Dir(target), 0o755)
	if err != nil {
		return err
	}
	defer parent.Close()
	pfd := int(parent.Fd())
	leaf := path.Base(target)
	mode := uint32(hdr.Mode) & 0o7777

	switch hdr.Typeflag {
	case tar.TypeDir:
		if err := unix.Mkdirat(pfd, leaf, mode|0o700); err != nil && !errors.Is(err, unix.EEXIST) {
			return err
		}
		return nil
	case tar.TypeSymlink:
		_ = unix.Unlinkat(pfd, leaf, 0)
		return unix.Symlinkat(hdr.Linkname, pfd, leaf)
	case tar.TypeReg:
		var st unix.Stat_t
		if err := unix.Fstatat(pfd, leaf, &st, unix.AT_SYMLINK_NOFOLLOW); err == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR {
			return fmt.Errorf("refusing to replace directory %s with a file (remove it first)", leaf)
		}
		fd, err := unix.Openat(pfd, leaf, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
		if err != nil {
			return err
		}
		f := os.NewFile(uintptr(fd), leaf)
		defer f.Close()
		_, err = io.Copy(f, body)
		return err
	default:
		return fmt.Errorf("unsupported archive entry type %q for %s", hdr.Typeflag, hdr.Name)
	}
}
