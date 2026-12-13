package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Record is the marker file recording the engine conman installed. It exists
// because installing a binary is not enough to use it: the
// containerd-shim-runc-v2 shim execs the binary named "runc" unless a
// BinaryName option says otherwise, so a silently-installed crun would sit on
// disk unused while every container failed with "exec: runc: not found". The
// record is what lets task creation pass the right path.
type Record struct {
	// Name is "crun" or "runc".
	Name string `json:"name"`
	// Version is the pinned release that was installed.
	Version string `json:"version"`
	// Path is the absolute binary path.
	Path string `json:"path"`
	// SystemdCgroup records the cgroup driver chosen at install time, so the
	// engine and containerd agree across restarts instead of being guessed.
	SystemdCgroup bool `json:"systemd_cgroup,omitempty"`
}

// WriteRecord persists the installed engine.
func WriteRecord(path string, r Record) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	buf, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	// 0644: the file is read by the agent possibly running as an unprivileged
	// user while the install ran as root.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(buf, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadRecord loads the installed-engine marker. A corrupt or partial file is
// reported as absent rather than fatal: the fallback (let containerd pick its
// default) is exactly the pre-feature behaviour, and an agent that refuses to
// start because a JSON file got truncated would be far worse than one that
// uses the host's default engine.
func ReadRecord(path string) (Record, bool) {
	if path == "" {
		return Record{}, false
	}
	buf, err := os.ReadFile(path)
	if err != nil {
		return Record{}, false
	}
	var r Record
	if err := json.Unmarshal(buf, &r); err != nil {
		return Record{}, false
	}
	if r.Name == "" || r.Path == "" {
		return Record{}, false
	}
	return r, true
}

// BinaryForTasks decides which OCI engine binary the shim should exec.
//
// ok is false when the agent should name no engine at all. That is the correct
// answer in three cases: Windows (the runhcs shim has no engine binary to point
// at), a host where containerd resolved its own default engine successfully, and
// a host whose conman-installed engine has since been deleted. In the last case
// naming the missing path would produce an error that points at conman rather
// than at the removed file, and falling back to the host default is exactly the
// pre-feature behaviour.
func BinaryForTasks(recordPath string) (binary string, systemdCgroup bool, ok bool) {
	r, found := ReadRecord(recordPath)
	if !found {
		return "", false, false
	}
	if fi, err := os.Stat(r.Path); err != nil || fi.IsDir() {
		return "", false, false
	}
	return r.Path, r.SystemdCgroup, true
}

// NormalizeBinPath makes an installed path safe to compare and to print.
func NormalizeBinPath(p string) string {
	return strings.TrimSpace(p)
}
