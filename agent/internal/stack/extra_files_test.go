package stack

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// helper: a stack directory containing only the engine-owned files.
func newStackDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func mustBegin(t *testing.T, dir string, adds []StackFileEntry, removes []string) *ExtraTxn {
	t.Helper()
	txn, err := BeginExtraFiles(dir, adds, removes)
	if err != nil {
		t.Fatalf("BeginExtraFiles: %v", err)
	}
	return txn
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err == nil {
		return true
	}
	if os.IsNotExist(err) {
		return false
	}
	t.Fatalf("lstat %s: %v", path, err)
	return false
}

// assertPerm checks the permission bits the agent asked for.
//
// Windows has no group/other bits and no umask: an os.Chmod(0640) round-trips as
// 0666, because the only thing NTFS can express through Go's Chmod is
// read-only-vs-writable. Asserting POSIX modes there would test the operating
// system rather than this code, so the check is skipped - the *ordering* of the
// chmod against the rename is what matters cross-platform, and the other
// assertions in each test cover that.
func assertPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skipf("permission bits are not representable on %s", runtime.GOOS)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Errorf("%s mode = %v, want %v", path, got, want)
	}
}

// The whole feature is "write paths the client chose", so containment is the
// property that matters most: every one of these must fail without creating
// anything outside the stack directory.
func TestBeginExtraFilesRejectsEscapes(t *testing.T) {
	outside := t.TempDir()
	dir := newStackDir(t)

	cases := []struct {
		name string
		path string
	}{
		{"parent traversal", "../outside.conf"},
		{"nested parent traversal", "nginx/../../outside.conf"},
		{"leading dotdot then name", ".." + string(filepath.Separator) + "outside.conf"},
		{"absolute unix", "/etc/passwd"},
		{"absolute windows", filepath.FromSlash("C:\\Windows\\win.ini")},
		{"backslash traversal", "..\\outside.conf"},
		{"NUL byte", "nginx\x00.conf"},
		{"empty", ""},
		{"dot only", "."},
		{"only separators", "///"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BeginExtraFiles(dir, []StackFileEntry{{Path: tc.path, Content: "x"}}, nil)
			if err == nil {
				t.Fatalf("path %q was accepted", tc.path)
			}
			// The refusal must not leave the staging directory behind either.
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".conman-txn-") {
					t.Errorf("staging directory %q leaked after rejection", e.Name())
				}
			}
		})
	}

	// And nothing was written next to the stack directory.
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("unwanted files created outside the stack: %v", entries)
	}
}

// Paths with their own API field or agent meaning must not be writable through
// the generic file list, or two writers race for one file.
func TestBeginExtraFilesRejectsEngineOwnedPaths(t *testing.T) {
	dir := newStackDir(t)
	for _, p := range []string{
		"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml",
		".env", ".conman.spec.json", ".conman.import.json", ".registry.json",
		"config.bak", "compose.yml.tmp",
	} {
		_, err := BeginExtraFiles(dir, []StackFileEntry{{Path: p, Content: "x"}}, nil)
		if err == nil {
			t.Errorf("%s accepted as an extra file", p)
		}
	}

	// A nested copy of the same base name is ordinary data.
	if txn := mustBegin(t, dir, []StackFileEntry{{Path: "nginx/conf.d/docker-compose.yml", Content: "x"}}, nil); txn == nil {
		t.Fatal("nested compose-named file was refused")
	} else {
		txn.Commit()
	}
}

func TestBeginExtraFilesRejectsJunkPaths(t *testing.T) {
	dir := newStackDir(t)
	for _, p := range []string{"node_modules/x.js", ".git/config", "app/__pycache__/a.pyc", ".DS_Store"} {
		if _, err := BeginExtraFiles(dir, []StackFileEntry{{Path: p, Content: "x"}}, nil); err == nil {
			t.Errorf("%s accepted", p)
		}
	}
}

func TestWriteFileCreatesAndCommits(t *testing.T) {
	dir := newStackDir(t)
	txn := mustBegin(t, dir, []StackFileEntry{{Path: "nginx/nginx.conf", Content: "worker_processes 1;"}}, nil)
	if txn == nil {
		t.Fatal("nil txn")
	}
	got := filepath.Join(dir, "nginx", "nginx.conf")
	if readFile(t, got) != "worker_processes 1;" {
		t.Fatal("content not written")
	}
	assertPerm(t, got, 0o644)
	if err := txn.Commit(); err != nil {
		t.Fatal(err)
	}
	if !exists(t, got) {
		t.Error("file disappeared after commit")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".conman-txn-") || strings.Contains(e.Name(), ".conman-new") {
			t.Errorf("transaction residue %q left after commit", e.Name())
		}
	}
}

// The load-bearing case: a file that did not exist must not survive a rollback,
// or a failed deploy leaves configuration the user never deployed.
func TestRollbackRemovesNewFile(t *testing.T) {
	dir := newStackDir(t)
	txn := mustBegin(t, dir, []StackFileEntry{{Path: "conf/app.conf", Content: "x"}}, nil)
	if !exists(t, filepath.Join(dir, "conf", "app.conf")) {
		t.Fatal("precondition: file should be written before rollback")
	}
	if err := txn.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if exists(t, filepath.Join(dir, "conf", "app.conf")) {
		t.Error("new file survived rollback")
	}
	if exists(t, filepath.Join(dir, "conf")) {
		t.Error("directory created for a rolled-back file survived")
	}
	// The engine's own file is untouched.
	if readFile(t, filepath.Join(dir, "docker-compose.yml")) != "services: {}\n" {
		t.Error("compose file was disturbed")
	}
}

func TestRollbackRestoresOverwrittenFile(t *testing.T) {
	dir := newStackDir(t)
	target := filepath.Join(dir, "nginx.conf")
	if err := os.WriteFile(target, []byte("ORIGINAL"), 0o640); err != nil {
		t.Fatal(err)
	}

	txn := mustBegin(t, dir, []StackFileEntry{{Path: "nginx.conf", Content: "REPLACED", Mode: "0644"}}, nil)
	if readFile(t, target) != "REPLACED" {
		t.Fatal("overwrite did not happen")
	}
	if err := txn.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if got := readFile(t, target); got != "ORIGINAL" {
		t.Errorf("content after rollback = %q, want ORIGINAL", got)
	}
	assertPerm(t, target, 0o640)
}

func TestRollbackRestoresRemovedFileAndDirectory(t *testing.T) {
	dir := newStackDir(t)
	file := filepath.Join(dir, "seed.sql")
	sub := filepath.Join(dir, "certs", "inner")
	if err := os.WriteFile(file, []byte("-- root"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	innerFile := filepath.Join(sub, "keep.txt")
	if err := os.WriteFile(innerFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	txn := mustBegin(t, dir, nil, []string{"seed.sql", "certs"})
	if exists(t, file) || exists(t, filepath.Join(dir, "certs")) {
		t.Fatal("precondition: removals did not happen")
	}
	if err := txn.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if readFile(t, file) != "-- root" {
		t.Error("removed file not restored")
	}
	assertPerm(t, file, 0o600)
	if readFile(t, innerFile) != "keep" {
		t.Error("removed directory subtree not restored")
	}
}

func TestCommitKeepsRemovalPermanent(t *testing.T) {
	dir := newStackDir(t)
	file := filepath.Join(dir, "stale.txt")
	if err := os.WriteFile(file, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	txn := mustBegin(t, dir, nil, []string{"stale.txt"})
	if err := txn.Commit(); err != nil {
		t.Fatal(err)
	}
	if exists(t, file) {
		t.Error("committed removal still present")
	}
	// Committing twice must not resurrect or error.
	if err := txn.Commit(); err != nil {
		t.Errorf("second Commit: %v", err)
	}
}

// Removing something that is not there is converging, not failing.
func TestRemoveMissingPathIsNotAnError(t *testing.T) {
	dir := newStackDir(t)
	txn := mustBegin(t, dir, nil, []string{"never-existed.conf"})
	if err := txn.Commit(); err != nil {
		t.Fatal(err)
	}
}

// A symlinked parent is the classic escape for a process writing as root.
func TestWriteRefusesSymlinkedParent(t *testing.T) {
	if _, err := os.Lstat("C:"); err != nil && os.PathSeparator != '/' {
		t.Skip("symlinks need privileges on this host")
	}
	dir := newStackDir(t)
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("DO NOT TOUCH"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("cannot create symlink here: %v", err)
	}

	_, err := BeginExtraFiles(dir, []StackFileEntry{{Path: "link/pwned.txt", Content: "x"}}, nil)
	if err == nil {
		t.Fatal("write through a symlinked parent was accepted")
	}
	if exists(t, filepath.Join(outside, "pwned.txt")) {
		t.Fatal("file was written outside the stack directory")
	}
	if readFile(t, victim) != "DO NOT TOUCH" {
		t.Error("unrelated file modified")
	}
}

// A stack directory that is itself a link must not become an escape hatch either.
func TestWriteConfinesSymlinkNamedFile(t *testing.T) {
	dir := newStackDir(t)
	outside := t.TempDir()
	target := filepath.Join(outside, "etc-passwd")
	if err := os.WriteFile(target, []byte("root:x:0:0"), 0o644); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(dir, "passwd")
	if err := os.Symlink(target, inside); err != nil {
		t.Skipf("cannot create symlink here: %v", err)
	}

	txn := mustBegin(t, dir, []StackFileEntry{{Path: "passwd", Content: "REPLACED"}}, nil)
	// The link must have been replaced, not written through.
	if readFile(t, target) != "root:x:0:0" {
		t.Error("wrote through the symlink to the external file")
	}
	if readFile(t, inside) != "REPLACED" {
		t.Error("link was not replaced by the new file")
	}
	if err := txn.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	// Rollback must restore the link itself, not create a regular file.
	fi, err := os.Lstat(inside)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("rollback turned the restored symlink into mode %v", fi.Mode())
	}
	if readFile(t, target) != "root:x:0:0" {
		t.Error("external file modified during rollback")
	}
}

func TestRemoveRefusesSymlinkEscapeButRestoresLink(t *testing.T) {
	dir := newStackDir(t)
	outside := t.TempDir()
	target := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(target, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(dir, "alias")
	if err := os.Symlink(target, inside); err != nil {
		t.Skipf("cannot create symlink here: %v", err)
	}

	txn := mustBegin(t, dir, nil, []string{"alias"})
	if exists(t, inside) {
		t.Fatal("link not removed")
	}
	if !exists(t, target) {
		t.Fatal("removing the link deleted its target")
	}
	if err := txn.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	fi, err := os.Lstat(inside)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Error("link not restored as a link")
	}
}

func TestDirectoryKindConflicts(t *testing.T) {
	dir := newStackDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := BeginExtraFiles(dir, []StackFileEntry{{Path: "f.txt", Dir: true}}, nil); err == nil {
		t.Error("file accepted as a directory")
	}
	if _, err := BeginExtraFiles(dir, []StackFileEntry{{Path: "d", Content: "x"}}, nil); err == nil {
		t.Error("directory accepted as a file")
	}
}

func TestDirEntryRollback(t *testing.T) {
	dir := newStackDir(t)
	txn := mustBegin(t, dir, []StackFileEntry{{Path: "data/uploads", Dir: true, Mode: "0750"}}, nil)
	newDir := filepath.Join(dir, "data", "uploads")
	// MkdirAll would have let the process umask win; the explicit Chmod must not.
	assertPerm(t, newDir, 0o750)
	if err := txn.Rollback(); err != nil {
		t.Fatal(err)
	}
	if exists(t, newDir) {
		t.Error("created directory survived rollback")
	}
	if exists(t, filepath.Join(dir, "data")) {
		t.Error("parent directory created for a rolled-back dir survived")
	}
}

func TestValidateRejectsMalformedRequests(t *testing.T) {
	dir := newStackDir(t)
	cases := []struct {
		name    string
		adds    []StackFileEntry
		removes []string
	}{
		{"content and dir", []StackFileEntry{{Path: "a.txt", Content: "x", Dir: true}}, nil},
		{"bad base64", []StackFileEntry{{Path: "a.bin", ContentB64: "!!!not base64!!!"}}, nil},
		{"listed twice", []StackFileEntry{{Path: "a.txt", Content: "1"}, {Path: "a.txt", Content: "2"}}, nil},
		{"duplicate after normalisation", []StackFileEntry{{Path: "a/./b.txt", Content: "1"}, {Path: "a/b.txt", Content: "2"}}, nil},
		{"write inside removed dir", []StackFileEntry{{Path: "d/x.txt", Content: "1"}}, []string{"d"}},
		{"bad mode", []StackFileEntry{{Path: "a.txt", Content: "x", Mode: "0999"}}, nil},
		{"setuid mode", []StackFileEntry{{Path: "a.txt", Content: "x", Mode: "4755"}}, nil},
		{"compose name as dir", []StackFileEntry{{Path: "compose.yml", Dir: true}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := BeginExtraFiles(dir, tc.adds, tc.removes); err == nil {
				t.Error("request accepted, want rejection")
			}
		})
	}
}

func TestReplaceDirectoryWithFileInOneRequest(t *testing.T) {
	dir := newStackDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "swap"), 0o755); err != nil {
		t.Fatal(err)
	}
	txn := mustBegin(t, dir,
		[]StackFileEntry{{Path: "swap", Content: "now a file"}},
		[]string{"swap"})
	// Removals run first, so the write wins and the tree is consistent.
	if readFile(t, filepath.Join(dir, "swap")) != "now a file" {
		t.Error("directory was not replaced by the file")
	}
	if err := txn.Rollback(); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "swap"))
	if err != nil {
		t.Fatal(err)
	}
	if !fi.IsDir() {
		t.Error("rollback did not restore the directory")
	}
}

func TestParseExtraMode(t *testing.T) {
	cases := []struct {
		in      string
		isDir   bool
		want    os.FileMode
		wantErr bool
	}{
		{"", false, 0o644, false},
		{"", true, 0o755, false},
		{"644", false, 0o644, false},
		{"0755", true, 0o755, false},
		{"600", false, 0o600, false},
		{"0777", false, 0o777, false},
		{"4755", false, 0, true},
		{"2755", false, 0, true},
		{"1777", false, 0, true},
		{"0999", false, 0, true},
		{"888", false, 0, true},
		{"00644", false, 0, true},
		{"rwx", false, 0, true},
	}
	for _, tc := range cases {
		got, err := ParseExtraMode(tc.in, tc.isDir)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseExtraMode(%q, %v) err = %v, wantErr %v", tc.in, tc.isDir, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.want {
			t.Errorf("ParseExtraMode(%q, %v) = %v, want %v", tc.in, tc.isDir, got, tc.want)
		}
	}
}

// Size ceilings stop a zip-bomb-shaped request from being paid for twice.
func TestExtraFileLimits(t *testing.T) {
	dir := newStackDir(t)

	if _, err := BeginExtraFiles(dir, []StackFileEntry{{Path: "big.txt", Content: strings.Repeat("a", MaxExtraFileBytes+1)}}, nil); err == nil {
		t.Error("oversized single file accepted")
	}

	// Many small files whose total crosses the ceiling.
	n := MaxExtraTotalBytes/MaxExtraFileBytes + 1
	if n > 40 {
		// Build the same total with a smaller number of entries to keep the test
		// quick: the check is on the sum, not the count.
		n = 40
	}
	entries := make([]StackFileEntry, 0, n)
	body := strings.Repeat("a", MaxExtraTotalBytes/2)
	for i := 0; i < n; i++ {
		entries = append(entries, StackFileEntry{Path: filepath.ToSlash(filepath.Join("d", string(rune('a'+i))+".txt")), Content: body})
	}
	if _, err := BeginExtraFiles(dir, entries, nil); err == nil {
		t.Error("oversized total accepted")
	}

	tooMany := make([]StackFileEntry, MaxExtraFileCount+1)
	for i := range tooMany {
		tooMany[i] = StackFileEntry{Path: "f" + itoa(i) + ".txt", Content: "x"}
	}
	if _, err := BeginExtraFiles(dir, tooMany, nil); err == nil {
		t.Error("over-limit file count accepted")
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func TestBase64ContentAndBinaryDetection(t *testing.T) {
	dir := newStackDir(t)
	payload := []byte{0x00, 0x01, 0x02, 0xff}
	txn := mustBegin(t, dir, []StackFileEntry{{
		Path:       "asset.bin",
		ContentB64: base64.StdEncoding.EncodeToString(payload),
		Mode:       "0600",
	}}, nil)
	got, err := os.ReadFile(filepath.Join(dir, "asset.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Errorf("bytes = %v, want %v", got, payload)
	}
	txn.Commit()

	// Reading it back must be reported as binary rather than offered as text.
	content, binary, _, err := ReadStackFile(dir, "asset.bin")
	if err != nil {
		t.Fatal(err)
	}
	if !binary || content != "" {
		t.Errorf("binary = %v content = %q, want binary with empty content", binary, content)
	}
}

func TestReadStackFile(t *testing.T) {
	dir := newStackDir(t)
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("héllo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "d"), 0o755); err != nil {
		t.Fatal(err)
	}

	content, binary, size, err := ReadStackFile(dir, "note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if content != "héllo" || binary || size != int64(len("héllo")) {
		t.Errorf("got %q binary=%v size=%d", content, binary, size)
	}

	for _, p := range []string{"docker-compose.yml", "../escape", "d", "missing.txt", ".env"} {
		if _, _, _, err := ReadStackFile(dir, p); err == nil {
			t.Errorf("ReadStackFile(%q) succeeded, want refusal", p)
		}
	}

	// UTF-16 without a NUL in the first byte pair would slip past a NUL-only
	// check and be silently corrupted by a UTF-8 round trip.
	utf16 := filepath.Join(dir, "utf16.txt")
	if err := os.WriteFile(utf16, []byte{0x00, 0x68}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, binary, _, err := ReadStackFile(dir, "utf16.txt"); err != nil || !binary {
		t.Errorf("utf16 detection: binary=%v err=%v, want true/nil", binary, err)
	}
}

func TestListExtraFiles(t *testing.T) {
	dir := newStackDir(t)
	write := func(p, content string) {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("nginx/nginx.conf", "x")
	write("nginx/mime.types", "y")
	write("seed.sql", "z")
	write("node_modules/pkg/index.js", "junk")
	write(".venv/lib/mod.py", "junk")
	write("backup.bak", "bookkeeping")
	write(".conman.spec.json", "{}")
	write("docker-compose.override.yml", "override")
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}

	entries, err := ListExtraFiles(dir)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]bool{}
	for _, e := range entries {
		got[e.Path] = e.Dir
	}

	wantFiles := []string{"nginx/nginx.conf", "nginx/mime.types", "seed.sql", "docker-compose.override.yml"}
	for _, w := range wantFiles {
		if d, ok := got[w]; !ok || d {
			t.Errorf("%s missing from inventory (present=%v dir=%v)", w, ok, d)
		}
	}
	for _, bad := range []string{
		"docker-compose.yml", ".env", ".conman.spec.json", "backup.bak",
		"node_modules/pkg/index.js", ".venv/lib/mod.py", "node_modules", ".venv",
	} {
		if _, ok := got[bad]; ok {
			t.Errorf("%s should not be listed", bad)
		}
	}
	if d, ok := got["emptydir"]; !ok || !d {
		t.Error("emptydir should be listed as a directory")
	}
	if d, ok := got["nginx"]; !ok || !d {
		t.Error("nginx should be listed as a directory")
	}
	// Directories sort first so the tree reads top-down.
	if len(entries) > 1 && !entries[0].Dir {
		t.Errorf("first entry %q is not a directory", entries[0].Path)
	}
}

func TestListExtraFilesSkipsSymlinks(t *testing.T) {
	dir := newStackDir(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linkdir")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "linkfile")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	entries, err := ListExtraFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Path, "secret") || e.Path == "linkdir" || e.Path == "linkfile" {
			t.Errorf("inventory exposed %q", e.Path)
		}
	}
}

func TestListExtraFilesMissingDir(t *testing.T) {
	entries, err := ListExtraFiles(filepath.Join(t.TempDir(), "nope"))
	if err != nil {
		t.Fatalf("missing directory should be empty, not an error: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("got %d entries", len(entries))
	}
}

// Changed() feeds the deploy log; an empty list would make a no-op write look
// like it did something.
func TestChangedListsTouchedPaths(t *testing.T) {
	dir := newStackDir(t)
	if err := os.WriteFile(filepath.Join(dir, "gone.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	txn := mustBegin(t, dir,
		[]StackFileEntry{{Path: "a/b.txt", Content: "1"}, {Path: "c", Dir: true}},
		[]string{"gone.txt"})
	changed := map[string]bool{}
	for _, c := range txn.Changed() {
		changed[c] = true
	}
	for _, want := range []string{"a/b.txt", "c", "gone.txt"} {
		if !changed[want] {
			t.Errorf("Changed() missing %q: %v", want, txn.Changed())
		}
	}
	txn.Commit()
}

func TestNoopReturnsNilTxn(t *testing.T) {
	dir := newStackDir(t)
	txn, err := BeginExtraFiles(dir, nil, nil)
	if err != nil || txn != nil {
		t.Errorf("got (%v, %v), want (nil, nil)", txn, err)
	}
	// The nil txn must still tolerate the caller's defer.
	if err := txn.Commit(); err != nil {
		t.Errorf("nil Commit: %v", err)
	}
	if err := txn.Rollback(); err != nil {
		t.Errorf("nil Rollback: %v", err)
	}
	if txn.Changed() != nil {
		t.Error("nil Changed should be nil")
	}
}

// Rollback must be safe even when the failed write left something odd at the
// target - here, a directory where a removed file used to be.
func TestRollbackClearsUnexpectedTarget(t *testing.T) {
	dir := newStackDir(t)
	file := filepath.Join(dir, "cfg.conf")
	if err := os.WriteFile(file, []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatal(err)
	}
	txn := mustBegin(t, dir, nil, []string{"cfg.conf"})
	// Simulate a concurrent/failed step replacing the path.
	if err := os.MkdirAll(file, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(file, "stray"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := txn.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if readFile(t, file) != "ORIGINAL" {
		t.Error("file not restored over the stray directory")
	}
}

// An empty directory is a real change: Compose bind-mounts it over whatever the
// image provided. A rolled-back write must not leave the parents it created.
func TestRollbackRemovesImplicitParents(t *testing.T) {
	dir := newStackDir(t)
	txn := mustBegin(t, dir, []StackFileEntry{
		{Path: "deep/nested/conf/app.conf", Content: "x"},
		{Path: "keep/never-written", Content: "y"},
	}, nil)
	for _, d := range []string{"deep/nested/conf", "deep/nested", "deep", "keep/never-written"} {
		if !exists(t, filepath.Join(dir, filepath.FromSlash(d))) {
			t.Fatalf("precondition: %s should exist before rollback", d)
		}
	}
	if err := txn.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	for _, d := range []string{"deep", "keep"} {
		if exists(t, filepath.Join(dir, d)) {
			t.Errorf("parent directory %q survived rollback", d)
		}
	}
}

// Half of a multi-file write can fail. Anything the successful part created must
// still be undone, because the whole request is being abandoned.
func TestRollbackAfterMidWriteFailure(t *testing.T) {
	dir := newStackDir(t)
	// The second entry's parent is the first entry's file, which is refused at
	// write time rather than during validation.
	txn, err := BeginExtraFiles(dir, []StackFileEntry{
		{Path: "conf/first.txt", Content: "ok"},
		{Path: "conf/first.txt/second.txt", Content: "bad"},
	}, nil)
	if err == nil {
		if txn != nil {
			txn.Rollback()
		}
		t.Fatal("write through a file-shaped parent accepted")
	}
	if exists(t, filepath.Join(dir, "conf")) {
		t.Error("directory created by the successful entry survived the rollback")
	}
	if exists(t, filepath.Join(dir, "conf", "first.txt")) {
		t.Error("file created by the successful entry survived the rollback")
	}
}

// A pre-existing file must not be deleted to make room for a directory in a path
// the request is about to be rejected for anyway.
func TestWriteDoesNotDeleteBlockingFile(t *testing.T) {
	dir := newStackDir(t)
	if err := os.WriteFile(filepath.Join(dir, "passwd"), []byte("important"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := BeginExtraFiles(dir, []StackFileEntry{{Path: "passwd/x", Content: "x"}}, nil); err == nil {
		t.Fatal("write through a file-shaped parent accepted")
	}
	if readFile(t, filepath.Join(dir, "passwd")) != "important" {
		t.Error("existing file was deleted while rejecting the request")
	}
}
