package stack

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Extra stack files.
//
// A Compose project is rarely just docker-compose.yml + .env: it bind mounts
// nginx.conf, a certificate bundle, a SQL seed. Before this, those files could
// only arrive through import, so a stack created in the UI silently deployed
// without the files its own volumes referenced.
//
// Writing client-supplied paths as root inside a stack directory is a
// path-traversal and symlink hazard, and a half-applied set is a correctness
// hazard: if `docker compose` then fails, the files must not stay behind. So
// every write goes through a transaction that knows how to undo what it did.

// StackFileEntry is one file or directory the client asks the agent to place in
// a stack directory. At most one of Content, ContentB64 or Dir may be set.
type StackFileEntry struct {
	Path       string `json:"path"`
	Content    string `json:"content,omitempty"`
	ContentB64 string `json:"content_b64,omitempty"`
	Dir        bool   `json:"dir,omitempty"`
	// Mode is an optional octal permission string ("0644"). Empty means the
	// default for the kind: 0644 files, 0755 directories.
	Mode string `json:"mode,omitempty"`
}

// MaxExtraFileBytes / MaxExtraTotalBytes / MaxExtraFileCount reuse the archive
// ceilings: a stack definition is a handful of text files, and anything
// approaching these numbers is a mistake or an attack, not a config file.
const (
	MaxExtraFileBytes  = MaxArchiveFileBytes
	MaxExtraTotalBytes = MaxArchiveTotalBytes
	MaxExtraFileCount  = MaxArchiveEntries
)

// reservedTopLevelPaths are files the stack engine owns. Each either has its own
// field in the request (compose, .env) or is agent bookkeeping, so letting a
// generic write land on one would silently fight with the writer that owns it.
// Nested copies are legitimate data - nginx/conf.d/docker-compose.yml is just a
// file - hence the exact match on the whole relative path rather than the base.
var reservedTopLevelPaths = map[string]bool{
	"docker-compose.yml":  true,
	"docker-compose.yaml": true,
	"compose.yml":         true,
	"compose.yaml":        true,
	".env":                true,
	".conman.spec.json":   true,
	".conman.import.json": true,
	".registry.json":      true,
}

// ParseExtraMode parses an optional octal permission string. Only the low nine
// bits are honoured: setuid/setgid/sticky on a file written from a web request
// has no legitimate use and is a privilege-escalation surface.
func ParseExtraMode(mode string, isDir bool) (os.FileMode, error) {
	m := strings.TrimSpace(mode)
	if m == "" {
		if isDir {
			return 0o755, nil
		}
		return 0o644, nil
	}
	if !strings.HasPrefix(m, "0") {
		m = "0" + m
	}
	if len(m) > 4 {
		return 0, fmt.Errorf("invalid mode %q: expected octal like 0644", mode)
	}
	v, err := strconv.ParseUint(m, 8, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid mode %q: expected octal like 0644", mode)
	}
	if v > 0o777 {
		return 0, fmt.Errorf("mode %q may not set setuid, setgid or sticky bits", mode)
	}
	return os.FileMode(v), nil
}

// validateExtraPath checks a client-supplied path for use inside a stack
// directory and returns its cleaned slash form.
func validateExtraPath(raw string, isDir bool) (string, error) {
	rel, err := SafeRelativePath(raw)
	if err != nil {
		return "", err
	}
	if reservedTopLevelPaths[rel] {
		return "", fmt.Errorf("%s is managed by the stack engine and cannot be set as an extra file", rel)
	}
	if IsJunkPath(rel) {
		return "", fmt.Errorf("%s is excluded from stack definitions", rel)
	}
	if IsInternalStackFile(rel) {
		return "", fmt.Errorf("%s is agent bookkeeping and cannot be set as an extra file", rel)
	}
	if isDir && IsComposeFileName(filepath.Base(filepath.ToSlash(rel))) {
		// A directory named like a manifest invites the resolver to treat it as
		// one, which fails at deploy time with an error that never mentions
		// directories.
		return "", fmt.Errorf("%s looks like a compose file name, which cannot be a directory", rel)
	}
	return rel, nil
}

// extraWrite is a validated single-file write.
type extraWrite struct {
	rel   string
	body  []byte
	mode  os.FileMode
	isDir bool
}

// validateExtraFiles normalises and checks a whole request before anything
// touches the filesystem, so a bad entry near the end cannot leave a partially
// applied tree.
func validateExtraFiles(adds []StackFileEntry, removes []string) ([]extraWrite, []string, error) {
	if len(adds)+len(removes) > MaxExtraFileCount {
		return nil, nil, fmt.Errorf("too many extra files: %d exceeds the limit of %d", len(adds)+len(removes), MaxExtraFileCount)
	}

	writes := make([]extraWrite, 0, len(adds))
	seenAdd := map[string]bool{}
	seenRemove := map[string]bool{}
	var rmPaths []string
	total := 0

	for _, e := range adds {
		rel, err := validateExtraPath(e.Path, e.Dir)
		if err != nil {
			return nil, nil, err
		}
		if seenAdd[rel] {
			return nil, nil, fmt.Errorf("%s is listed twice", rel)
		}
		seenAdd[rel] = true

		provided := 0
		if e.Content != "" {
			provided++
		}
		if e.ContentB64 != "" {
			provided++
		}
		if e.Dir {
			provided++
		}
		if provided > 1 {
			return nil, nil, fmt.Errorf("%s sets more than one of content, content_b64 and dir", rel)
		}

		mode, err := ParseExtraMode(e.Mode, e.Dir)
		if err != nil {
			return nil, nil, err
		}

		var body []byte
		switch {
		case e.Dir:
		case e.ContentB64 != "":
			decoded, err := base64.StdEncoding.DecodeString(e.ContentB64)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: content_b64 is not valid base64: %w", rel, err)
			}
			body = decoded
		default:
			body = []byte(e.Content)
		}

		if !e.Dir {
			if len(body) > MaxExtraFileBytes {
				return nil, nil, fmt.Errorf("%s is %d bytes, over the %d byte limit", rel, len(body), MaxExtraFileBytes)
			}
			total += len(body)
		}
		writes = append(writes, extraWrite{rel: rel, body: body, mode: mode, isDir: e.Dir})
	}

	if total > MaxExtraTotalBytes {
		return nil, nil, fmt.Errorf("extra files total %d bytes, over the %d byte limit", total, MaxExtraTotalBytes)
	}

	for _, raw := range removes {
		// Validate as a file first, then as a directory: a removed directory may
		// legitimately be named something the file rule rejects ("compose.yaml"
		// as a directory name), and refusing either would block a valid request.
		rel, err := validateExtraPath(raw, false)
		if err != nil {
			rel, err = validateExtraPath(raw, true)
			if err != nil {
				return nil, nil, err
			}
		}
		if seenRemove[rel] {
			continue
		}
		seenRemove[rel] = true
		rmPaths = append(rmPaths, rel)
	}

	// Removals run before writes, so a request may swap a directory for a file at
	// the same path. But writing *inside* something this same request deletes has
	// no coherent outcome, so refuse rather than silently pick one.
	for _, rm := range rmPaths {
		for _, w := range writes {
			if strings.HasPrefix(w.rel, rm+"/") {
				return nil, nil, fmt.Errorf("%s is written inside %s, which the same request removes", w.rel, rm)
			}
		}
	}
	// Deepest first, so a parent removal never has to swallow a child that is
	// also listed and the rename-back order stays sane.
	sort.Slice(rmPaths, func(i, j int) bool {
		di, dj := strings.Count(rmPaths[i], "/"), strings.Count(rmPaths[j], "/")
		if di != dj {
			return di > dj
		}
		return rmPaths[i] > rmPaths[j]
	})

	return writes, rmPaths, nil
}

// ExtraTxn is an in-flight set of extra-file changes plus the journal that
// undoes them.
//
// Getting any single undo wrong leaves configuration behind that was never
// successfully deployed, which is worse than the failure that caused it:
//
//	file did not exist   -> undo deletes it
//	file overwritten     -> undo restores the previous bytes and mode
//	file/dir removed     -> undo renames it back
//	symlink removed      -> undo re-creates the link
//	directory created    -> undo removes it
//
// Removals are staged by rename rather than deleted, so restoring is one rename
// instead of a best-effort copy that cannot reproduce modes or empty
// subdirectories. Staging sits *beside* the stack directory: anything inside it
// is visible to Compose, the file browser and an export, and an in-flight
// transaction must leak into none of them.
type ExtraTxn struct {
	stackDir   string
	stagingDir string

	createdFiles []string
	createdDirs  []string
	// createdParents are the highest ancestors MkdirAll had to create on the way
	// to a target. A rolled-back write must not leave empty directories behind:
	// an empty directory is a real change to the tree, and Compose will happily
	// bind-mount one over whatever the image provided.
	createdParents []string
	// createdRoot marks a stack directory this transaction had to create because
	// the deploy was for a stack that did not exist yet. Rolling back must take it
	// away again (only while empty), or a failed create leaves a stack directory
	// with nothing in it that the UI then lists as an empty stack.
	createdRoot bool
	restores    []restoreItem
	changed     []string
	done        bool
}

type restoreItem struct {
	target string
	// staged is the renamed original; empty for links, whose target text lives in
	// stagedText instead.
	staged     string
	stagedText string
	isLink     bool
	mode       os.FileMode
}

// stagedPath returns a unique staging path for rel. Flattening the separators
// keeps staging one directory deep, which makes cleanup trivial and avoids
// recreating the tree being protected.
func (t *ExtraTxn) stagedPath(rel string) string {
	return filepath.Join(t.stagingDir, strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(rel))
}

// BeginExtraFiles validates then applies extra-file changes to a stack
// directory. The caller must Commit on success or Rollback on failure; nothing
// is permanently deleted until Commit. It returns (nil, nil) when there is
// nothing to do, so callers can skip the bookkeeping entirely.
func BeginExtraFiles(stackDir string, adds []StackFileEntry, removes []string) (*ExtraTxn, error) {
	if len(adds) == 0 && len(removes) == 0 {
		return nil, nil
	}
	writes, rmPaths, err := validateExtraFiles(adds, removes)
	if err != nil {
		return nil, err
	}

	txn := &ExtraTxn{stackDir: stackDir}

	// A deploy of a stack that does not exist yet stages files before
	// WriteStackFiles has created the directory, so the root is created here and
	// removed again if the transaction is rolled back. Refusing a non-directory
	// root is not optional: "not a directory" would otherwise surface as a
	// confusing mkdir error for the first file.
	switch fi, err := os.Lstat(stackDir); {
	case err == nil && !fi.IsDir():
		return nil, fmt.Errorf("stack path %s is not a directory", stackDir)
	case err == nil && fi.Mode()&os.ModeSymlink != 0:
		return nil, fmt.Errorf("stack path %s is a symbolic link and cannot be written through", stackDir)
	case err != nil && !os.IsNotExist(err):
		return nil, fmt.Errorf("failed to inspect stack directory: %w", err)
	case os.IsNotExist(err):
		if err := os.Mkdir(stackDir, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create stack directory: %w", err)
		}
		txn.createdRoot = true
	}

	staging, err := os.MkdirTemp(filepath.Dir(stackDir), ".conman-txn-")
	if err != nil {
		txn.Rollback()
		return nil, fmt.Errorf("failed to prepare stack transaction: %w", err)
	}
	txn.stagingDir = staging

	for _, rel := range rmPaths {
		if err := txn.remove(rel); err != nil {
			txn.Rollback()
			return nil, err
		}
	}
	for _, w := range writes {
		if err := txn.write(w); err != nil {
			txn.Rollback()
			return nil, err
		}
	}
	return txn, nil
}

// containedTarget resolves rel to a path guaranteed to sit inside the stack
// directory, creating parent directories as needed.
//
// The *parent* is resolved rather than the target: the target may not exist yet,
// and an existing symlinked parent is precisely the escape an agent running as
// root has to refuse.
//
// It only creates a parent after confirming the path is free to be created. A
// file or a dangling link sitting where a parent directory would go must be
// reported as the conflict it is, not silently replaced - otherwise a request
// naming "passwd/x" against a stack that has a "passwd" file would delete that
// file on its way to a validation error.
func (t *ExtraTxn) containedTarget(rel string) (string, error) {
	full, err := ResolveContained(t.stackDir, rel)
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(full)

	// Walk from the stack root down, refusing a non-directory before creating
	// anything.
	relParent, err := filepath.Rel(t.stackDir, parent)
	if err != nil {
		return "", err
	}
	current := t.stackDir
	for _, seg := range strings.Split(filepath.ToSlash(relParent), "/") {
		if seg == "." || seg == "" {
			continue
		}
		current = filepath.Join(current, seg)
		fi, statErr := os.Lstat(current)
		if statErr == nil {
			if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("%s exists and is not a directory, so %s cannot be created inside it", filepath.ToSlash(current), rel)
			}
			continue
		}
		if !os.IsNotExist(statErr) {
			return "", fmt.Errorf("failed to inspect %s: %w", current, statErr)
		}
		if err := os.Mkdir(current, 0o755); err != nil {
			return "", fmt.Errorf("failed to create %s: %w", current, err)
		}
		t.createdParents = append(t.createdParents, current)
	}

	realParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("failed to resolve %s: %w", parent, err)
		}
		realParent = parent
	}
	if !filepath.IsAbs(realParent) {
		if realParent, err = filepath.Abs(realParent); err != nil {
			return "", err
		}
	}
	// The stack root is re-resolved too, so the root itself cannot be the link.
	rootReal, err := filepath.EvalSymlinks(t.stackDir)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", err
		}
		rootReal = filepath.Clean(t.stackDir)
	}
	// realParent is inside rootReal, but full was built against the *unresolved*
	// root, so rebase it onto the resolved one before the final check.
	if realParent != parent {
		suffix, err := filepath.Rel(parent, full)
		if err != nil {
			return "", err
		}
		full = filepath.Join(realParent, suffix)
	}
	if _, err := EnsureContained(rootReal, realParent); err != nil {
		return "", fmt.Errorf("refusing to write through a link that leaves the stack directory: %w", err)
	}
	return EnsureContained(realParent, full)
}

func (t *ExtraTxn) write(w extraWrite) error {
	full, err := t.containedTarget(w.rel)
	if err != nil {
		return err
	}
	t.changed = append(t.changed, w.rel)

	existing, statErr := os.Lstat(full)
	if w.isDir {
		if statErr == nil {
			if !existing.IsDir() {
				return fmt.Errorf("%s exists as a file and cannot become a directory", w.rel)
			}
			if err := os.Chmod(full, w.mode); err != nil {
				return fmt.Errorf("failed to set mode on %s: %w", w.rel, err)
			}
			return nil
		}
		if !os.IsNotExist(statErr) {
			return fmt.Errorf("failed to inspect %s: %w", w.rel, statErr)
		}
		if err := os.MkdirAll(full, w.mode); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", w.rel, err)
		}
		// MkdirAll applies the process umask, so set the requested mode outright.
		if err := os.Chmod(full, w.mode); err != nil {
			return fmt.Errorf("failed to set mode on %s: %w", w.rel, err)
		}
		t.createdDirs = append(t.createdDirs, full)
		return nil
	}

	switch {
	case statErr == nil:
		if existing.IsDir() && existing.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("%s exists as a directory and cannot be replaced by a file", w.rel)
		}
		if existing.Mode()&os.ModeSymlink != 0 {
			// Replacing a link with a regular file: journal the link, then unlink,
			// so the new file is not written *through* it.
			link, err := os.Readlink(full)
			if err != nil {
				return fmt.Errorf("failed to read link %s: %w", w.rel, err)
			}
			if err := os.Remove(full); err != nil {
				return fmt.Errorf("failed to replace link %s: %w", w.rel, err)
			}
			t.restores = append(t.restores, restoreItem{target: full, stagedText: link, isLink: true})
		} else {
			staged, err := t.copyOut(w.rel, full)
			if err != nil {
				return err
			}
			t.restores = append(t.restores, restoreItem{target: full, staged: staged, mode: existing.Mode().Perm()})
		}
	case !os.IsNotExist(statErr):
		return fmt.Errorf("failed to inspect %s: %w", w.rel, statErr)
	default:
		t.createdFiles = append(t.createdFiles, full)
	}

	return installFile(full, w.body, w.mode, w.rel)
}

// copyOut journals the current bytes of an existing file before it is replaced.
func (t *ExtraTxn) copyOut(rel, full string) (string, error) {
	staged := t.stagedPath(rel)
	src, err := os.Open(full)
	if err != nil {
		return "", fmt.Errorf("failed to read %s: %w", rel, err)
	}
	defer src.Close()
	dst, err := os.OpenFile(staged, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", fmt.Errorf("failed to stage %s: %w", rel, err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return "", fmt.Errorf("failed to stage %s: %w", rel, err)
	}
	if err := dst.Close(); err != nil {
		return "", fmt.Errorf("failed to stage %s: %w", rel, err)
	}
	return staged, nil
}

// installFile writes through a temporary name in the destination directory so a
// reader never observes a half-written config file.
func installFile(full string, body []byte, mode os.FileMode, rel string) error {
	tmp, err := os.CreateTemp(filepath.Dir(full), ".conman-new-*")
	if err != nil {
		return fmt.Errorf("failed to open %s: %w", rel, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("failed to write %s: %w", rel, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("failed to write %s: %w", rel, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("failed to write %s: %w", rel, err)
	}
	// CreateTemp is 0600 and O_CREATE honours the umask, so set the requested mode
	// explicitly before the rename makes the path visible.
	if err := os.Chmod(tmpName, mode); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("failed to set mode on %s: %w", rel, err)
	}
	if err := os.Rename(tmpName, full); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("failed to install %s: %w", rel, err)
	}
	return nil
}

// remove stages a path out of the stack directory instead of deleting it.
func (t *ExtraTxn) remove(rel string) error {
	full, err := ResolveContained(t.stackDir, rel)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(full)
	if err != nil {
		if os.IsNotExist(err) {
			// Not an error: the client is converging state and may legitimately not
			// know whether the path was already gone.
			return nil
		}
		return fmt.Errorf("failed to inspect %s: %w", rel, err)
	}
	t.changed = append(t.changed, rel)

	if fi.Mode()&os.ModeSymlink != 0 {
		// Unlinking removes only the name, so journal the link's target text rather
		// than renaming whatever the link happens to point at.
		link, err := os.Readlink(full)
		if err != nil {
			return fmt.Errorf("failed to read link %s: %w", rel, err)
		}
		if err := os.Remove(full); err != nil {
			return fmt.Errorf("failed to remove %s: %w", rel, err)
		}
		t.restores = append(t.restores, restoreItem{target: full, stagedText: link, isLink: true})
		return nil
	}

	staged := t.stagedPath(rel)
	if err := os.Rename(full, staged); err != nil {
		return fmt.Errorf("failed to remove %s: %w", rel, err)
	}
	t.restores = append(t.restores, restoreItem{target: full, staged: staged, mode: fi.Mode().Perm()})
	return nil
}

// Changed lists the relative paths this transaction touched.
func (t *ExtraTxn) Changed() []string {
	if t == nil {
		return nil
	}
	return t.changed
}

// Commit makes the changes permanent by discarding the rollback journal.
func (t *ExtraTxn) Commit() error {
	if t == nil || t.done {
		return nil
	}
	t.done = true
	return os.RemoveAll(t.stagingDir)
}

// Rollback restores the stack directory to its state before BeginExtraFiles.
//
// It walks the journal in reverse so the last thing applied is the first undone,
// and collects errors instead of returning on the first one: stopping halfway
// would leave a tree nobody asked for, when the caller already has a deploy
// failure to report.
func (t *ExtraTxn) Rollback() error {
	if t == nil || t.done {
		return nil
	}
	t.done = true

	var firstErr error
	fail := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}

	for _, f := range t.createdFiles {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			fail(fmt.Errorf("rollback: failed to remove %s: %w", f, err))
		}
	}
	// Newest first, so a nested tree unwinds without leaving empty parents.
	for i := len(t.createdDirs) - 1; i >= 0; i-- {
		if err := os.RemoveAll(t.createdDirs[i]); err != nil {
			fail(fmt.Errorf("rollback: failed to remove directory %s: %w", t.createdDirs[i], err))
		}
	}
	// Directories that only existed to host a rolled-back write go last, and only
	// while empty: something may legitimately have been written into them.
	for i := len(t.createdParents) - 1; i >= 0; i-- {
		p := t.createdParents[i]
		if entries, err := os.ReadDir(p); err == nil && len(entries) == 0 {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				fail(fmt.Errorf("rollback: failed to remove directory %s: %w", p, err))
			}
		}
	}
	for i := len(t.restores) - 1; i >= 0; i-- {
		r := t.restores[i]
		if err := os.MkdirAll(filepath.Dir(r.target), 0o755); err != nil {
			fail(fmt.Errorf("rollback: failed to recreate %s: %w", filepath.Dir(r.target), err))
			continue
		}
		// Clear whatever the failed attempt left at the target first.
		if fi, err := os.Lstat(r.target); err == nil {
			if fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
				_ = os.RemoveAll(r.target)
			} else if err := os.Remove(r.target); err != nil {
				fail(fmt.Errorf("rollback: failed to clear %s: %w", r.target, err))
				continue
			}
		}
		if r.isLink {
			if err := os.Symlink(r.stagedText, r.target); err != nil {
				fail(fmt.Errorf("rollback: failed to restore link %s: %w", r.target, err))
			}
			continue
		}
		if err := os.Rename(r.staged, r.target); err != nil {
			fail(fmt.Errorf("rollback: failed to restore %s: %w", r.target, err))
			continue
		}
		if r.mode != 0 {
			if err := os.Chmod(r.target, r.mode); err != nil {
				fail(fmt.Errorf("rollback: failed to restore mode on %s: %w", r.target, err))
			}
		}
	}

	if err := os.RemoveAll(t.stagingDir); err != nil {
		fail(fmt.Errorf("rollback: failed to clean the transaction directory: %w", err))
	}
	// Last, so everything above had a directory to restore into, and only while
	// empty: a stack directory that holds something was not created by us.
	if t.createdRoot {
		if entries, err := os.ReadDir(t.stackDir); err == nil && len(entries) == 0 {
			if err := os.Remove(t.stackDir); err != nil && !os.IsNotExist(err) {
				fail(fmt.Errorf("rollback: failed to remove stack directory %s: %w", t.stackDir, err))
			}
		}
	}
	return firstErr
}

// StackFileInventoryEntry is one line of a stack's file inventory.
type StackFileInventoryEntry struct {
	Path       string `json:"path"`
	Dir        bool   `json:"dir,omitempty"`
	Size       int64  `json:"size,omitempty"`
	Mode       string `json:"mode,omitempty"`
	ModifiedAt string `json:"modified_at,omitempty"`
}

// ListExtraFiles inventories the files and directories in a stack directory that
// are the user's to edit.
//
// It excludes what other API fields already carry (compose manifests, .env), what
// the agent owns (.conman.*, *.bak, *.tmp) and what must never be part of a
// definition (node_modules and friends), so the UI's list and the write path
// agree on what "an extra file" means. A truncated walk is reported as an error
// *alongside* the partial list, because a silently short inventory invites the
// user to "add" a file that already exists.
func ListExtraFiles(dir string) ([]StackFileInventoryEntry, error) {
	var out []StackFileInventoryEntry
	truncated := false

	walkErr := filepath.Walk(dir, func(path string, fi os.FileInfo, werr error) error {
		if werr != nil {
			// An unreadable corner is skipped rather than failing the whole
			// inventory: a stack with one odd directory is still worth showing.
			return nil
		}
		if path == dir {
			return nil
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			// Links are neither followed nor listed. Reporting the contents of /etc
			// because someone planted a link would leak it into the browser, and the
			// write path refuses to follow links either way.
			if fi.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, dir+string(filepath.Separator)))
		if IsJunkPath(rel) || IsInternalStackFile(rel) {
			if fi.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !fi.IsDir() && reservedTopLevelPaths[rel] {
			return nil
		}
		if len(out) >= MaxExtraFileCount {
			truncated = true
			return filepath.SkipAll
		}
		entry := StackFileInventoryEntry{
			Path:       rel,
			Dir:        fi.IsDir(),
			Mode:       fi.Mode().Perm().String(),
			ModifiedAt: fi.ModTime().UTC().Format("2006-01-02T15:04:05Z"),
		}
		if !fi.IsDir() {
			entry.Size = fi.Size()
		}
		out = append(out, entry)
		return nil
	})
	if walkErr != nil && walkErr != filepath.SkipAll {
		if os.IsNotExist(walkErr) {
			return nil, nil
		}
		return nil, walkErr
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir // directories first: they give the list structure
		}
		return out[i].Path < out[j].Path
	})
	if truncated {
		return out, fmt.Errorf("inventory truncated at %d entries", MaxExtraFileCount)
	}
	return out, nil
}

// ReadStackFile reads one file from a stack directory for the editor, refusing
// anything the inventory would not have listed and anything that is not text.
func ReadStackFile(dir, rel string) (content string, binary bool, size int64, err error) {
	clean, err := validateExtraPath(rel, false)
	if err != nil {
		return "", false, 0, err
	}
	full, err := ResolveContained(dir, clean)
	if err != nil {
		return "", false, 0, err
	}
	fi, err := os.Lstat(full)
	if err != nil {
		return "", false, 0, err
	}
	if fi.IsDir() {
		return "", false, 0, fmt.Errorf("%s is a directory", clean)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", false, 0, fmt.Errorf("%s is a symbolic link and cannot be edited here", clean)
	}
	if fi.Size() > MaxExtraFileBytes {
		return "", false, fi.Size(), fmt.Errorf("%s is %d bytes, over the %d byte limit", clean, fi.Size(), MaxExtraFileBytes)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", false, fi.Size(), err
	}
	if looksBinary(data) {
		return "", true, fi.Size(), nil
	}
	return string(data), false, fi.Size(), nil
}

// looksBinary reports whether data must not be offered as editable text.
//
// A NUL byte is the classic marker, but on its own it lets a UTF-16 asset
// through, and re-saving that as UTF-8 silently corrupts every non-ASCII byte -
// exactly the class of bug where a tool "helpfully" edits a file and breaks it
// invisibly. So valid UTF-8 is required as well.
// Both checks cover the whole buffer on purpose. The file has already been read
// into memory and utf8.Valid is itself a full scan, so bounding the NUL probe to
// a prefix would save nothing measurable while creating a real hole: a text file
// with a stray NUL past the window would be offered as editable text and come
// back mangled.
func looksBinary(data []byte) bool {
	return bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)
}
