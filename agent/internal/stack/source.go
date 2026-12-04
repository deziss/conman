package stack

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Source is an extracted, validated source tree awaiting preview or commit.
// It is the exported handle over the internal staging directory so the HTTP
// layer never has to know where temporary files live.
type Source struct {
	st      *staging
	refused []string
}

// Dir is the absolute path of the staged tree.
func (s *Source) Dir() string { return s.st.dir }

// Refused lists entries that were skipped because they could not be read.
func (s *Source) Refused() []string { return s.refused }

// TotalBytes is the size of the staged tree.
func (s *Source) TotalBytes() int64 { return s.st.total }

// Paths lists the staged files relative to Dir.
func (s *Source) Paths() []string {
	out := make([]string, 0, len(s.st.files))
	for _, f := range s.st.files {
		out = append(out, f.Path)
	}
	return out
}

// Cleanup removes the staged tree. Committing does not call it - the staging
// store owns the lifetime so a preview can be reviewed first.
func (s *Source) Cleanup() { s.st.cleanup() }

// StageZip spools and extracts an uploaded archive.
func (s *Storage) StageZip(r io.Reader, sizeHint int64) (*Source, error) {
	st, err := stageFromZip(r, sizeHint)
	if err != nil {
		return nil, err
	}
	return &Source{st: st}, nil
}

// StageDirectory copies an on-host directory into staging. roots is the
// allow-list the directory must fall inside; an empty roots means the caller has
// already established the path is trustworthy (a tree the agent itself created,
// such as a fresh clone).
func (s *Storage) StageDirectory(dir string, roots []string, opts ImportOptions) (*Source, error) {
	root, err := matchRoot(dir, roots)
	if err != nil {
		return nil, err
	}
	st, refused, err := stageFromDir(dir, root)
	if err != nil {
		return nil, err
	}
	return &Source{st: st, refused: refused}, nil
}

// LoadStaged re-opens a directory that was staged by an earlier request. The
// staging store hands back only paths it created itself, so no allow-list
// applies. The tree is enumerated in place rather than copied: it is already
// isolated and validated, and duplicating a 64 MiB build context for the length
// of one HTTP request buys nothing.
func (s *Storage) LoadStaged(dir string) (*Source, error) {
	st, refused, err := stageInPlace(dir)
	if err != nil {
		return nil, err
	}
	return &Source{st: st, refused: refused}, nil
}

// stageInPlace builds the file list for an existing tree without copying it.
func stageInPlace(dir string) (*staging, []string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, err
	}
	if real, rerr := filepath.EvalSymlinks(abs); rerr == nil {
		abs = real
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("%s is not a directory", dir)
	}

	st := &staging{dir: abs}
	var refused []string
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
		if fi.IsDir() {
			if IsJunkPath(relSlash) {
				return filepath.SkipDir
			}
			return nil
		}
		if IsJunkPath(relSlash) || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return nil
		}
		if _, err := SafeRelativePath(relSlash); err != nil {
			refused = append(refused, fmt.Sprintf("%s: %v", relSlash, err))
			return nil
		}
		if st.total+fi.Size() > MaxArchiveTotalBytes {
			return fmt.Errorf("directory exceeds the %d byte import limit", MaxArchiveTotalBytes)
		}
		st.total += fi.Size()
		st.files = append(st.files, ImportFile{Path: relSlash, Size: fi.Size()})
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if len(st.files) == 0 {
		return nil, nil, fmt.Errorf("%s contains no importable files", dir)
	}
	return st, refused, nil
}

// Preview validates a staged source and describes what importing it would do.
// Nothing is written to managed storage by this call.
func (s *Storage) Preview(kind string, src *Source, opts ImportOptions, ref, commit string, refused []string) (ImportPreview, error) {
	if src == nil {
		return ImportPreview{}, fmt.Errorf("no staged source")
	}
	if len(refused) == 0 {
		refused = src.refused
	}
	return buildPreview(kind, src.st, opts, ref, commit, refused)
}

// matchRoot picks which allow-list entry (if any) a requested directory must sit
// inside. With no roots configured there is nothing to check against.
func matchRoot(dir string, roots []string) (string, error) {
	if len(roots) == 0 {
		return "", nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if real, rerr := filepath.EvalSymlinks(abs); rerr == nil {
		abs = real
	}
	for _, root := range roots {
		if _, err := EnsureContained(root, abs); err == nil {
			return root, nil
		}
	}
	return "", fmt.Errorf("directory %s is outside the allowed import roots (set CONMAN_IMPORT_ROOTS to permit it)", dir)
}
