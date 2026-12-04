package stack

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Limits for untrusted trees (uploaded archives, user-named directories).
//
// They are deliberately small. A stack definition is a handful of YAML files
// and a .env; anything approaching these numbers is either a mistake (the user
// zipped their whole home directory) or an attack (a zip bomb), and in both
// cases refusing up front is cheaper than discovering it mid-extraction.
const (
	// MaxArchiveEntries caps the number of files in one uploaded archive.
	MaxArchiveEntries = 2000
	// MaxArchiveFileBytes caps a single extracted file.
	MaxArchiveFileBytes = 8 << 20 // 8 MiB
	// MaxArchiveTotalBytes caps the total extracted size.
	MaxArchiveTotalBytes = 64 << 20 // 64 MiB
	// MaxArchiveRatio rejects an archive whose declared uncompressed size is
	// more than this many times its compressed size, which is what a zip bomb
	// looks like before you have spent any disk on it.
	MaxArchiveRatio = 200
)

// composeFilePriority is the order `docker compose` resolves definitions when
// none is named. Import picks the first match so the stack ConMan deploys is
// the stack `docker compose up` would have run. The committed tree always names
// its base file docker-compose.yml, which is the convention Storage, the
// reconciler and the stack scanner already assume.
var composeFilePriority = []string{
	"compose.yaml",
	"compose.yml",
	"docker-compose.yaml",
	"docker-compose.yml",
}

// IsComposeFileName reports whether name (a base name) is a compose definition.
func IsComposeFileName(name string) bool {
	switch strings.ToLower(name) {
	case "compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml":
		return true
	}
	return false
}

// junkDirNames are directory segments never carried into a stack. They are
// large, machine-specific, or both, and none can be part of a compose
// definition. ".git" is excluded on purpose: a stack directory is a definition,
// not a checkout, and keeping VCS history inside the managed tree is how it
// ends up in every backup.
//
// Entries mapped to false are names that LOOK like build droppings but are
// genuine build inputs for some stacks (a Go vendor tree, a dist/ context
// referenced by a build), so they are kept. Guessing wrong here silently breaks
// a deploy, which is worse than carrying a few extra bytes.
var junkDirNames = map[string]bool{
	".git":          true,
	"node_modules":  true,
	"__pycache__":   true,
	".venv":         true,
	"venv":          true,
	".idea":         true,
	".vscode":       true,
	".next":         true,
	".terraform":    true,
	".pytest_cache": true,
	".mypy_cache":   true,
	".ruff_cache":   true,
	"dist":          false,
	"vendor":        false,
}

// junkFileNames are individual files that must never enter a stack tree.
var junkFileNames = map[string]bool{
	".DS_Store":   true,
	"Thumbs.db":   true,
	"desktop.ini": true,
}

// IsJunkPath reports whether rel (slash-separated, relative) lives under a
// junk directory or is itself a junk file.
func IsJunkPath(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if junkDirNames[seg] {
			return true
		}
	}
	return junkFileNames[filepath.Base(rel)]
}

// internalFileNames are files the agent itself writes into a stack directory to
// track its own state. They mean nothing (or the wrong thing) outside this host:
// the spec carries a config hash of the current files, and the import sidecar
// names the commit *this* agent imported from.
var internalFileNames = map[string]bool{
	".conman.spec.json":   true,
	".conman.import.json": true,
}

// IsInternalStackFile reports whether rel is agent bookkeeping rather than part of
// the stack definition, and so must not leave the host in an export.
//
// The .bak rule is the security-relevant one: CreateStackBackup snapshots the live
// .env as .env.bak before a deploy, so an export that filters ".env" but not
// ".env.bak" publishes the secret it was written to protect. ".conman.spec.json"
// and ".conman.import.json" get the same treatment because a host-specific hash
// and a stale provenance record are worse than nothing on another machine.
func IsInternalStackFile(rel string) bool {
	base := filepath.Base(filepath.ToSlash(rel))
	if internalFileNames[base] || internalFileNames[strings.TrimSuffix(base, ".bak")] {
		return true
	}
	return strings.HasSuffix(base, ".bak") || strings.HasSuffix(base, ".tmp")
}

// projectNameRe is Docker's own project-name rule, which is stricter than the
// stack-directory rule: lowercase alphanumerics, dash and underscore, starting
// with a letter or digit. A project name that violates it makes
// `docker compose` fail at deploy time with a message that looks nothing like
// what the user typed, so reject or normalise at import instead.
var projectNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// MaxProjectNameLength is the practical ceiling for a compose project name.
// Longer names are truncated by NormalizeProjectName rather than failing.
const MaxProjectNameLength = 63

// NormalizeProjectName coerces an arbitrary label (an archive name, a directory
// name, a repository name) into a valid compose project name. It lowercases,
// maps illegal characters to '-', collapses repeats, and trims to a legal
// length. It returns "" when nothing usable survives, so callers must check
// rather than deploy an empty project name.
func NormalizeProjectName(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(raw) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
			prevDash = r == '-'
		default:
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-_")
	if len(out) > MaxProjectNameLength {
		out = strings.Trim(out[:MaxProjectNameLength], "-_")
	}
	for len(out) > 0 && !((out[0] >= 'a' && out[0] <= 'z') || (out[0] >= '0' && out[0] <= '9')) {
		out = out[1:]
	}
	return out
}

// ValidProjectName reports whether name is usable as a compose project name.
func ValidProjectName(name string) bool {
	return len(name) <= MaxProjectNameLength && projectNameRe.MatchString(name)
}

// SafeRelativePath validates an attacker-supplied relative path (an archive
// entry, or a client-provided file list) and returns the cleaned slash form.
// It rejects anything that could escape the destination: absolute paths, drive
// letters, UNC, ".." segments, empty segments, embedded NULs, and backslashes
// used to smuggle a separator past a naive check.
func SafeRelativePath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("empty path")
	}
	// A backslash is a separator on Windows and a literal on Unix. Treating it
	// as a separator everywhere is the only reading that cannot be tricked by a
	// path crafted for the other platform.
	normalized := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		return "", fmt.Errorf("absolute path not allowed: %q", raw)
	}
	if len(normalized) >= 2 && normalized[1] == ':' {
		return "", fmt.Errorf("drive-qualified path not allowed: %q", raw)
	}
	if cleaned := filepath.ToSlash(filepath.Clean(normalized)); cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path escapes destination: %q", raw)
	}

	parts := strings.Split(normalized, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		switch p {
		case "", ".":
			continue
		case "..":
			return "", fmt.Errorf("parent traversal not allowed: %q", raw)
		}
		if strings.ContainsRune(p, 0) {
			return "", fmt.Errorf("path contains NUL: %q", raw)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return "", fmt.Errorf("path has no usable segments: %q", raw)
	}
	return strings.Join(out, "/"), nil
}

// EnsureContained returns abs verified to sit inside root. Both must be
// absolute and this performs no filesystem access, so it is the cheap gate run
// before any syscall.
func EnsureContained(root, abs string) (string, error) {
	if !filepath.IsAbs(abs) || !filepath.IsAbs(root) {
		return "", fmt.Errorf("containment check needs absolute paths")
	}
	rootClean := filepath.Clean(root)
	absClean := filepath.Clean(abs)
	if absClean != rootClean && !strings.HasPrefix(absClean, rootClean+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes %q", absClean, rootClean)
	}
	return absClean, nil
}

// ResolveContained resolves root's real path, appends the validated rel, and
// re-checks containment against the resolved root. Resolving root first is what
// stops root itself being a symlink to somewhere sensitive.
func ResolveContained(root, rel string) (string, error) {
	safe, err := SafeRelativePath(rel)
	if err != nil {
		return "", err
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		// root legitimately does not exist yet on first use.
		if !os.IsNotExist(err) {
			return "", err
		}
		rootReal = filepath.Clean(root)
	} else if !filepath.IsAbs(rootReal) {
		if rootReal, err = filepath.Abs(rootReal); err != nil {
			return "", err
		}
	}
	target := filepath.Join(rootReal, filepath.FromSlash(safe))
	return EnsureContained(rootReal, target)
}
