package stack

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"conman-agent/internal/runtime"
)

// baseComposeFileName is the canonical base manifest every stack directory
// holds. Storage writes it, the config editor edits it, and the import path
// renames whatever the source called the base file to it, so it - not the
// sidecar - decides which definition is first.
const baseComposeFileName = "docker-compose.yml"

// ComposeFileSet is the resolved `-f` file set of a stack directory.
//
// Docker Compose merges the manifests it is given left-to-right, so order is
// semantic: the base definition first, then each override, in the order the
// import recorded them. The order therefore comes from ImportMeta rather than a
// directory scan - os.ReadDir's ordering is unspecified and would make the same
// stack deploy differently on two runs.
type ComposeFileSet struct {
	// Files are absolute paths in merge order. The base definition is always
	// first, and is included even when missing, because that is what every
	// caller did before overrides existed and compose's own error for a missing
	// base is the useful one.
	Files []string
	// Warnings describe recorded overrides that were dropped. They are never
	// fatal: the sidecar is disk state written earlier by another run, and a
	// stack whose override was deleted must still deploy, not become stuck.
	Warnings []string
}

// Args renders the file set as compose global options ("-f a -f b"). A caller
// that previously named no definition at all gets a command that names the base
// file explicitly, which is the same file compose was already resolving by
// working directory - the argv grows, the deploy does not change.
func (s ComposeFileSet) Args() []string {
	var args []string
	for _, f := range s.Files {
		args = append(args, "-f", f)
	}
	return args
}

// ArgsWithOverrides is Args, but empty for a stack with no overrides.
//
// Callers that name no definition and let Compose resolve the base manifest from
// the working directory ("docker compose up -d" with cmd.Dir set) must keep
// doing exactly that for a single-file stack - the overwhelmingly common case -
// so they get no extra argv at all. Once a stack does have overrides they need
// the whole merge set, base first: passing only the override would promote it to
// being the base definition.
func (s ComposeFileSet) ArgsWithOverrides() []string {
	if len(s.Files) <= 1 {
		return nil
	}
	return s.Args()
}

// ResolveComposeFiles returns the manifest set a stack directory should be
// deployed with, in merge order.
//
// The overrides come from the import sidecar, which is untrusted input by the
// same rule the importer applies to archive entries: it sits on disk, it can be
// edited or restored from a backup, and nothing guarantees a human did either.
// Every recorded path therefore passes SafeRelativePath (absolute paths, drive
// letters, and ".." segments are refused) and ResolveContained (which also
// refuses a root that is a symlink to somewhere else) before it can become an
// argv element. Anything rejected is dropped with a warning rather than
// failing the operation, so a stale or hostile entry cannot wedge a stack.
// ResolveComposeFiles returns the manifest set for a stack directory: the base
// file, the imported overrides, then conman's scale override when one exists.
// The scale override is last, so a replica count wins over the manifest.
func ResolveComposeFiles(stackDir string) ComposeFileSet {
	set := resolveImportedFiles(stackDir)
	override := filepath.Join(stackDir, runtime.ScaleOverrideFileName)
	if info, err := os.Stat(override); err == nil && !info.IsDir() {
		set.Files = append(set.Files, override)
	}
	return set
}

func resolveImportedFiles(stackDir string) ComposeFileSet {
	set := ComposeFileSet{Files: []string{filepath.Join(stackDir, baseComposeFileName)}}
	meta := ReadImportMeta(stackDir)
	if meta == nil || len(meta.ExtraComposeFiles) == 0 {
		return set
	}

	seen := map[string]bool{baseComposeFileName: true}
	for _, raw := range meta.ExtraComposeFiles {
		safe, err := SafeRelativePath(raw)
		if err != nil {
			set.Warnings = append(set.Warnings, fmt.Sprintf("ignoring compose override %q: %v", raw, err))
			continue
		}
		if seen[strings.ToLower(safe)] {
			set.Warnings = append(set.Warnings, fmt.Sprintf("ignoring duplicate compose override %q", raw))
			continue
		}

		contained, err := ResolveContained(stackDir, safe)
		if err != nil {
			set.Warnings = append(set.Warnings, fmt.Sprintf("ignoring compose override %q: %v", raw, err))
			continue
		}
		info, err := os.Stat(contained)
		if err != nil {
			set.Warnings = append(set.Warnings, fmt.Sprintf("ignoring compose override %q: not present on disk", safe))
			continue
		}
		if info.IsDir() {
			set.Warnings = append(set.Warnings, fmt.Sprintf("ignoring compose override %q: not a file", safe))
			continue
		}

		seen[strings.ToLower(safe)] = true
		set.Files = append(set.Files, contained)
	}
	return set
}

// LogComposeFileWarnings reports dropped overrides. Skipping them silently would
// reproduce the bug this exists to fix: the deploy would quietly differ from the
// files the user is looking at.
func LogComposeFileWarnings(name string, set ComposeFileSet) {
	for _, w := range set.Warnings {
		log.Printf("stack %q: %s", name, w)
	}
}
