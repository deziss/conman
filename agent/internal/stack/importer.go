package stack

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// ImportFile is one file of an imported tree, as reported back to the UI.
type ImportFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// ImportPreview is what an import *would* do. The UI shows this before
// anything lands in managed storage, because unlike Portainer and Dockge we
// separate "look at it" from "deploy it" - a compose file from the internet is
// about to run containers on this host.
type ImportPreview struct {
	SourceKind  string `json:"source_kind"` // archive | directory | git
	SuggestedName string `json:"suggested_name"`

	// RootPrefix is the single wrapper directory stripped from the tree, e.g.
	// "conman-main" from a GitHub source archive.
	RootPrefix string `json:"root_prefix,omitempty"`

	// ComposeCandidates are compose files found in the tree, in `docker
	// compose`'s own priority order.
	ComposeCandidates []string `json:"compose_candidates"`
	// BaseFile is the file that will be used as the stack's compose
	// definition. Empty means the import failed to find one.
	BaseFile string `json:"base_file,omitempty"`

	EnvFile        string `json:"env_file,omitempty"`
	EnvExampleFile string `json:"env_example_file,omitempty"`

	Files      []ImportFile `json:"files"`
	TotalBytes int64        `json:"total_bytes"`
	Services   []string     `json:"services,omitempty"`
	Warnings   []string     `json:"warnings"`
	Refused    []string     `json:"refused,omitempty"`

	// Ref holds the commit for a git import so a later redeploy can diff.
	Ref    string `json:"ref,omitempty"`
	Commit string `json:"commit,omitempty"`
}

// ImportOptions controls a single import request.
type ImportOptions struct {
	Name string
	// ComposeFile picks the base file when several are present. Empty means
	// "use the highest-priority candidate".
	ComposeFile string
	// ExtraComposeFiles are additional definitions applied with -f after the
	// base, matching `docker compose -f base -f extra` semantics.
	ExtraComposeFiles []string
	// IncludeEnv decides whether an .env in the source is adopted. Default
	// (false) keeps secrets out of the stack record unless asked - Portainer's
	// "detaching does not download .env" honesty.
	IncludeEnv bool
	// DryRun inspects and validates without writing to managed storage.
	DryRun bool
	// Replace allows overwriting an existing managed stack of the same name.
	Replace bool
	// Reference is a branch/tag for git imports.
	Reference string
}

// ImportResult is returned after a committed import.
type ImportResult struct {
	Name        string `json:"name"`
	Directory   string `json:"directory"`
	ComposeFile string `json:"compose_file"`
	EnvIncluded bool   `json:"env_included"`
	// Files are the accompanying files carried into the stack, relative to the
	// stack directory (build contexts, extra definitions, config mounts).
	Files []string `json:"files,omitempty"`
	// OutsideSourceRoot lists source files above the base definition's
	// directory that could not be carried into a self-contained stack. Callers
	// must surface these: a missing build context is a broken deploy discovered
	// at the worst possible moment.
	OutsideSourceRoot []string       `json:"outside_source_root,omitempty"`
	Preview           ImportPreview  `json:"preview"`
	Spec              *StackSpec     `json:"spec,omitempty"`
}

// staging is an extracted, validated tree living in a temporary directory.
type staging struct {
	dir   string
	files []ImportFile
	total int64
}

func (st *staging) cleanup() {
	if st != nil && st.dir != "" {
		_ = os.RemoveAll(st.dir)
	}
}

// stageFromZip spools and extracts an archive into a temporary directory.
//
// Every rejection here exists because the input is untrusted: entries are
// validated before extraction, symlink and special-file modes are refused
// outright rather than sanitised, and size limits are enforced against both the
// declared header sizes and the bytes actually read, so a lying header cannot
// buy extra disk.
func stageFromZip(r io.Reader, sizeHint int64) (*staging, error) {
	tmp, err := os.CreateTemp("", "conman-import-*.zip")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())

	written, err := io.Copy(tmp, io.LimitReader(r, MaxArchiveTotalBytes+1))
	if err != nil {
		tmp.Close()
		return nil, fmt.Errorf("failed to read archive: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if written > MaxArchiveTotalBytes {
		return nil, fmt.Errorf("archive exceeds the %d byte limit", MaxArchiveTotalBytes)
	}

	zr, err := zip.OpenReader(tmp.Name())
	if err != nil {
		return nil, fmt.Errorf("not a readable zip archive: %w", err)
	}
	defer zr.Close()

	if len(zr.File) > MaxArchiveEntries {
		return nil, fmt.Errorf("archive contains %d entries, limit is %d", len(zr.File), MaxArchiveEntries)
	}
	if sizeHint <= 0 {
		sizeHint = written
	}
	var declared int64
	for _, f := range zr.File {
		declared += int64(f.UncompressedSize64)
	}
	if declared > MaxArchiveTotalBytes {
		return nil, fmt.Errorf("archive declares %d bytes when extracted, limit is %d", declared, MaxArchiveTotalBytes)
	}
	if sizeHint > 0 && declared > sizeHint*MaxArchiveRatio {
		return nil, fmt.Errorf("archive ratio %d:1 exceeds the %d:1 limit (likely a zip bomb)", declared/sizeHint, MaxArchiveRatio)
	}

	dir, err := os.MkdirTemp("", "conman-stack-stage-*")
	if err != nil {
		return nil, err
	}
	st := &staging{dir: dir}

	var total int64
	for _, f := range zr.File {
		rel, err := SafeRelativePath(f.Name)
		if err != nil {
			st.cleanup()
			return nil, fmt.Errorf("unsafe entry %q: %w", f.Name, err)
		}
		if f.FileInfo().IsDir() {
			if IsJunkPath(rel) {
				continue
			}
			if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(rel)), 0755); err != nil {
				st.cleanup()
				return nil, err
			}
			continue
		}
		if IsJunkPath(rel) {
			continue
		}
		// Refuse anything that is not a plain file. A symlink entry would let
		// the archive point a subsequent write outside the tree, and device or
		// FIFO modes would hang the extract.
		mode := f.Mode()
		if !mode.IsRegular() {
			st.cleanup()
			return nil, fmt.Errorf("archive entry %q is not a regular file (mode %v); symlinks and special files are not supported", f.Name, mode.Type())
		}
		if int64(f.UncompressedSize64) > MaxArchiveFileBytes {
			st.cleanup()
			return nil, fmt.Errorf("entry %q is %d bytes, per-file limit is %d", rel, f.UncompressedSize64, MaxArchiveFileBytes)
		}
		if total+int64(f.UncompressedSize64) > MaxArchiveTotalBytes {
			st.cleanup()
			return nil, fmt.Errorf("archive expands beyond the %d byte limit", MaxArchiveTotalBytes)
		}

		target, err := ResolveContained(dir, rel)
		if err != nil {
			st.cleanup()
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			st.cleanup()
			return nil, err
		}
		n, err := extractZipEntry(f, target)
		if err != nil {
			st.cleanup()
			return nil, fmt.Errorf("failed to extract %q: %w", rel, err)
		}
		total += n
		st.files = append(st.files, ImportFile{Path: rel, Size: n})
	}
	st.total = total
	if len(st.files) == 0 {
		st.cleanup()
		return nil, fmt.Errorf("archive contains no usable files")
	}
	sort.Slice(st.files, func(i, j int) bool { return st.files[i].Path < st.files[j].Path })
	return st, nil
}

func extractZipEntry(f *zip.File, target string) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return 0, err
	}
	// The limit is applied again on the real byte count: a crafted header can
	// under-report its size, and io.Copy would happily fill the disk.
	n, err := io.Copy(out, io.LimitReader(rc, MaxArchiveFileBytes+1))
	if err != nil {
		out.Close()
		return n, err
	}
	if n > MaxArchiveFileBytes {
		out.Close()
		return n, fmt.Errorf("entry exceeds the %d byte per-file limit while extracting", MaxArchiveFileBytes)
	}
	return n, out.Close()
}

// stageFromDir copies an existing on-host directory into a temporary staging
// tree. root is the allow-list the path must fall inside; an empty root means
// "no restriction", which callers must not use for unprivileged input.
func stageFromDir(src, root string) (*staging, []string, error) {
	var refused []string

	abs, err := filepath.Abs(src)
	if err != nil {
		return nil, nil, err
	}
	if real, rerr := filepath.EvalSymlinks(abs); rerr == nil {
		abs = real
	}
	if root != "" {
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			return nil, nil, err
		}
		if real, rerr := filepath.EvalSymlinks(rootAbs); rerr == nil {
			rootAbs = real
		}
		if _, err := EnsureContained(rootAbs, abs); err != nil {
			return nil, nil, fmt.Errorf("directory %s is outside the allowed import roots", src)
		}
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("%s is not a directory", src)
	}

	dir, err := os.MkdirTemp("", "conman-stack-stage-*")
	if err != nil {
		return nil, nil, err
	}
	st := &staging{dir: dir}

	err = filepath.Walk(abs, func(path string, fi os.FileInfo, werr error) error {
		if werr != nil {
			refused = append(refused, fmt.Sprintf("%s: %v", path, werr))
			return nil
		}
		rel, rerr := filepath.Rel(abs, path)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if IsJunkPath(relSlash) {
			if fi.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			// A symlink inside the tree could point outside both the source and
			// the destination. Portainer refuses symlinks outright for the same
			// reason; following them is how an import becomes a file exfil.
			refused = append(refused, fmt.Sprintf("%s: symlinks are not imported", relSlash))
			if fi.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if fi.IsDir() {
			return os.MkdirAll(filepath.Join(dir, filepath.FromSlash(relSlash)), 0755)
		}
		if !fi.Mode().IsRegular() {
			refused = append(refused, fmt.Sprintf("%s: not a regular file", relSlash))
			return nil
		}
		if fi.Size() > MaxArchiveFileBytes {
			refused = append(refused, fmt.Sprintf("%s: %d bytes exceeds per-file limit", relSlash, fi.Size()))
			return nil
		}
		if st.total+fi.Size() > MaxArchiveTotalBytes {
			return fmt.Errorf("directory exceeds the %d byte import limit", MaxArchiveTotalBytes)
		}
		target, err := ResolveContained(dir, relSlash)
		if err != nil {
			return err
		}
		if err := copyFileWithPerm(path, target, fi.Mode().Perm()); err != nil {
			return err
		}
		st.total += fi.Size()
		st.files = append(st.files, ImportFile{Path: relSlash, Size: fi.Size()})
		return nil
	})
	if err != nil {
		st.cleanup()
		return nil, nil, err
	}
	if len(st.files) == 0 {
		st.cleanup()
		return nil, nil, fmt.Errorf("directory %s contains no importable files", src)
	}
	sort.Slice(st.files, func(i, j int) bool { return st.files[i].Path < st.files[j].Path })
	return st, refused, nil
}

func copyFileWithPerm(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm&0644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// commonRoot returns the single top-level directory shared by every file, which
// is how GitHub/Portainer "Download source" archives wrap their contents. It
// returns "" when the files sit at the root or span more than one top-level
// directory, because stripping would then be a guess.
func commonRoot(files []ImportFile) string {
	if len(files) == 0 {
		return ""
	}
	first := files[0].Path
	idx := strings.Index(first, "/")
	if idx <= 0 {
		return ""
	}
	prefix := first[:idx]
	for _, f := range files {
		if !strings.HasPrefix(f.Path, prefix+"/") {
			return ""
		}
	}
	return prefix
}

// stripPrefix rewrites the file list with prefix removed. The staging tree on
// disk is not modified; the offset is applied when reading.
// joinPrefix re-attaches a stripped root prefix to a relative path. Getting
// this wrong produces "my-stackdocker-compose.yml", which reads as a missing
// file rather than a missing separator.
func joinPrefix(prefix, rel string) string {
	if prefix == "" || rel == "" {
		return prefix + rel
	}
	return strings.TrimSuffix(prefix, "/") + "/" + rel
}

func stripPrefix(files []ImportFile, prefix string) []ImportFile {
	if prefix == "" {
		return files
	}
	out := make([]ImportFile, 0, len(files))
	for _, f := range files {
		out = append(out, ImportFile{Path: strings.TrimPrefix(f.Path, prefix+"/"), Size: f.Size})
	}
	return out
}

// composeCandidates returns the compose files present in the tree ordered by
// `docker compose`'s documented resolution priority. Files inside sub-
// directories are included (a monorepo service dir is a legitimate location)
// but ranked below root-level ones, since the root file is what a user means
// when they say "the compose file".
func composeCandidates(files []ImportFile) []string {
	var root, nested []string
	for _, f := range files {
		if !IsComposeFileName(filepath.Base(f.Path)) {
			continue
		}
		if strings.Contains(f.Path, "/") {
			nested = append(nested, f.Path)
		} else {
			root = append(root, f.Path)
		}
	}
	rank := func(p string) int {
		for i, n := range composeFilePriority {
			if strings.EqualFold(filepath.Base(p), n) {
				return i
			}
		}
		return len(composeFilePriority)
	}
	sort.SliceStable(root, func(i, j int) bool { return rank(root[i]) < rank(root[j]) })
	sort.SliceStable(nested, func(i, j int) bool {
		if rank(nested[i]) != rank(nested[j]) {
			return rank(nested[i]) < rank(nested[j])
		}
		return nested[i] < nested[j]
	})
	return append(root, nested...)
}

// buildPreview inspects a staged tree and produces the report the UI shows.
func buildPreview(kind string, st *staging, opts ImportOptions, ref, commit string, refused []string) (ImportPreview, error) {
	prefix := commonRoot(st.files)
	files := stripPrefix(st.files, prefix)

	p := ImportPreview{
		SourceKind:  kind,
		RootPrefix:  prefix,
		Files:       files,
		TotalBytes:  st.total,
		Warnings:    []string{},
		Refused:     refused,
		Ref:         ref,
		Commit:      commit,
	}

	cands := composeCandidates(files)
	p.ComposeCandidates = cands
	switch {
	case opts.ComposeFile != "":
		want := strings.ToLower(opts.ComposeFile)
		for _, c := range files {
			if strings.ToLower(c.Path) == want && IsComposeFileName(filepath.Base(c.Path)) {
				p.BaseFile = c.Path
				break
			}
		}
		if p.BaseFile == "" {
			return p, fmt.Errorf("requested compose file %q is not a compose definition in this source", opts.ComposeFile)
		}
	case len(cands) > 0:
		p.BaseFile = cands[0]
		if len(cands) > 1 {
			p.Warnings = append(p.Warnings, fmt.Sprintf(
				"%d compose definitions found; using %s. Pick another if this is not the one you meant.", len(cands), cands[0]))
		}
	default:
		return p, fmt.Errorf("no compose definition found (looked for %s)", strings.Join(composeFilePriority, ", "))
	}

	// Env handling. `.env.example` is always safe to keep - it has no values.
	for _, f := range files {
		base := filepath.Base(f.Path)
		if filepath.Dir(p.BaseFile) != filepath.Dir(f.Path) {
			continue
		}
		switch base {
		case ".env":
			p.EnvFile = f.Path
		case ".env.example", "env.example", ".env.sample":
			p.EnvExampleFile = f.Path
		}
	}
	if p.EnvFile != "" && !opts.IncludeEnv {
		p.Warnings = append(p.Warnings, fmt.Sprintf(
			"%s was found but not imported; re-run with environment import enabled if the stack needs it", p.EnvFile))
		p.EnvFile = ""
	}

	name := opts.Name
	if name == "" {
		if prefix != "" {
			name = prefix
		} else {
			name = strings.TrimSuffix(filepath.Base(p.BaseFile), filepath.Ext(p.BaseFile))
		}
	}
	if normalized := NormalizeProjectName(name); normalized != "" {
		if normalized != name {
			p.Warnings = append(p.Warnings, fmt.Sprintf("stack name normalised from %q to %q", name, normalized))
		}
		name = normalized
	} else {
		return p, fmt.Errorf("could not derive a valid stack name from %q", name)
	}
	if !ValidStackName(name) {
		return p, fmt.Errorf("stack name %q is not valid", name)
	}
	p.SuggestedName = name

	baseAbs := filepath.Join(st.dir, filepath.FromSlash(joinPrefix(prefix, p.BaseFile)))
	raw, err := os.ReadFile(baseAbs)
	if err != nil {
		return p, fmt.Errorf("failed to read %s: %w", p.BaseFile, err)
	}
	if err := ValidateComposeYAML(string(raw)); err != nil {
		return p, fmt.Errorf("%s: %w", p.BaseFile, err)
	}
	p.Services = ComposeServiceNames(string(raw))

	if extra := resolveExtraFiles(files, p.BaseFile, opts.ExtraComposeFiles); len(extra) > 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf(
			"additional compose files %s are applied with -f after %s; relative paths inside them resolve against the base file's directory",
			strings.Join(extra, ", "), p.BaseFile))
	}
	return p, nil
}

func resolveExtraFiles(files []ImportFile, base string, want []string) []string {
	if len(want) == 0 {
		return nil
	}
	have := make(map[string]bool, len(files))
	for _, f := range files {
		have[strings.ToLower(f.Path)] = true
	}
	var out []string
	for _, w := range want {
		if strings.EqualFold(w, base) {
			continue
		}
		if have[strings.ToLower(w)] {
			out = append(out, w)
		}
	}
	return out
}

// ComposeServiceNames extracts the service keys from a compose document.
// Returns nil for anything unparseable - callers have already validated.
func ComposeServiceNames(content string) []string {
	var raw map[string]interface{}
	if err := yaml.Unmarshal([]byte(content), &raw); err != nil {
		return nil
	}
	svc, ok := raw["services"].(map[string]interface{})
	if !ok {
		return nil
	}
	names := make([]string, 0, len(svc))
	for k := range svc {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}
