package stack

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ImportMetaFileName is the per-stack sidecar recording how a stack was
// imported. It is deliberately separate from StackSpec: the spec is owned by
// the config editor and rewritten whenever the definition is edited, whereas
// provenance must survive those edits - "where did this come from, and which
// commit" is exactly the question you ask after somebody changed the file.
const ImportMetaFileName = ".conman.import.json"

// ImportMeta is the provenance record written beside an imported stack.
type ImportMeta struct {
	// ExtraComposeFiles are additional -f files in merge order, relative to the
	// stack directory. The reconciler passes them after the base definition,
	// because Compose merges left-to-right (later files win) while resolving
	// relative paths (build contexts, env_file) against the first -f.
	ExtraComposeFiles []string `json:"extra_compose_files,omitempty"`
	SourceKind        string   `json:"source_kind,omitempty"`
	SourceRef         string   `json:"source_ref,omitempty"`
	SourceCommit      string   `json:"source_commit,omitempty"`
	// BaseFileName is the name the base definition had in the source, kept so an
	// export can offer to restore the original naming.
	BaseFileName string `json:"base_file_name,omitempty"`
	ImportedAt   string `json:"imported_at,omitempty"`
}

// CommitImport installs a previewed import as a managed stack.
//
// The base definition is always written as docker-compose.yml, the layout every
// other part of the agent (config editor, reconcile, export) already expects, so
// an imported stack is indistinguishable from a created one.
//
// The copied tree is re-rooted at the base definition's own directory, because
// Docker resolves relative paths (build contexts, volumes, env_file) against the
// base file rather than the project directory. Anything above that directory - a
// monorepo reaching ../shared - cannot be represented in a self-contained stack,
// so it is reported instead of silently relocated.
func (s *Storage) CommitImport(preview *ImportPreview, stagingDir string, opts ImportOptions) (*ImportResult, error) {
	if preview == nil {
		return nil, fmt.Errorf("import preview is required")
	}
	name := preview.SuggestedName
	if opts.Name != "" {
		name = opts.Name
	}
	if !ValidStackName(name) {
		return nil, fmt.Errorf("invalid stack name %q: only [A-Za-z0-9._-] allowed", name)
	}
	if preview.BaseFile == "" {
		return nil, fmt.Errorf("import preview has no base compose file")
	}

	// The staging tree is a temp directory we created, so Abs/Clean is enough;
	// ResolveContained's traversal check is meaningless for an empty rel.
	staging, err := filepath.Abs(stagingDir)
	if err != nil {
		return nil, err
	}
	staging = filepath.Clean(staging)
	// preview.Files paths are already relative to RootPrefix; the staging tree
	// still carries the prefix.
	staged := func(rel string) string {
		return filepath.Join(staging, filepath.FromSlash(joinPrefix(preview.RootPrefix, rel)))
	}

	composeRaw, err := os.ReadFile(staged(preview.BaseFile))
	if err != nil {
		return nil, fmt.Errorf("failed to read base compose file: %w", err)
	}
	if err := ValidateComposeYAML(string(composeRaw)); err != nil {
		return nil, fmt.Errorf("%s: %w", preview.BaseFile, err)
	}

	dest := s.GetStackDir(name)
	if _, err := os.Stat(dest); err == nil && !opts.Replace {
		return nil, fmt.Errorf("stack %q already exists at %s - choose a different name or enable replace", name, dest)
	}

	envContent := ""
	if opts.IncludeEnv && preview.EnvFile != "" {
		if b, err := os.ReadFile(staged(preview.EnvFile)); err == nil {
			envContent = string(b)
		}
	}

	// Directory of the base file, in source-relative slash form. Empty when the
	// base file sits at the root, which is the common case.
	rootAt := filepath.ToSlash(filepath.Dir(preview.BaseFile))
	if rootAt == "." {
		rootAt = ""
	} else {
		rootAt = strings.TrimSuffix(rootAt, "/") + "/"
	}

	// Canonical destinations are written by WriteStackFiles below; the copy loop
	// must not also carry their source copies through, or the stack directory
	// ends up with two compose definitions and `docker compose` picks whichever
	// entry point it resolved first rather than the one the user chose.
	occupied := map[string]bool{"docker-compose.yml": true}
	if envContent != "" {
		occupied[".env"] = true
	}
	if preview.EnvExampleFile != "" {
		occupied[preview.EnvExampleFile] = true
	}

	var files, outside []string
	type copyJob struct{ src, rel string }
	var jobs []copyJob

	for _, f := range preview.Files {
		rel := f.Path
		if rel == "" || IsJunkPath(rel) {
			continue
		}
		if filepath.Base(rel) == ".env" && !opts.IncludeEnv {
			// The environment was declined; do not smuggle it in under another
			// name such as prod.env, which compose would happily merge.
			continue
		}
		if rootAt != "" && !strings.HasPrefix(rel, rootAt) {
			outside = append(outside, rel)
			continue
		}
		rel = strings.TrimPrefix(rel, rootAt)
		if rel == "" {
			continue
		}
		safe, err := SafeRelativePath(rel)
		if err != nil {
			return nil, err
		}
		if occupied[safe] {
			continue
		}
		occupied[safe] = true
		jobs = append(jobs, copyJob{src: f.Path, rel: safe})
		files = append(files, safe)
	}

	// A replacement keeps the old tree aside until the new one is fully in
	// place, so a mid-way failure leaves the working stack where it was instead
	// of a half-written directory that composes into something unintended.
	existing := filepath.Clean(dest) + ".replacing"
	_ = os.RemoveAll(existing)
	movedAside := false
	if _, err := os.Stat(dest); err == nil {
		if err := os.Rename(dest, existing); err != nil {
			return nil, fmt.Errorf("failed to stage replacement for %q: %w", name, err)
		}
		movedAside = true
	}

	rollback := func() {
		_ = os.RemoveAll(dest)
		if movedAside {
			_ = os.Rename(existing, dest)
		}
	}

	// Canonical files go through WriteStackFiles so the stack gets a real
	// StackSpec from the same code path a normal create uses; the HTTP layer
	// registers the name in the registry, exactly as handleCreateStack does.
	spec, err := s.WriteStackFiles(name, string(composeRaw), envContent, "imported")
	if err != nil {
		rollback()
		return nil, err
	}
	spec.Origin = "imported"

	for _, j := range jobs {
		target, err := ResolveContained(dest, j.rel)
		if err != nil {
			rollback()
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			rollback()
			return nil, err
		}
		if err := copyFileWithPerm(staged(j.src), target, 0644); err != nil {
			rollback()
			return nil, fmt.Errorf("failed to copy %s into the stack: %w", j.rel, err)
		}
	}

	if preview.EnvExampleFile != "" {
		if b, err := os.ReadFile(staged(preview.EnvExampleFile)); err == nil {
			if err := os.WriteFile(filepath.Join(dest, ".env.example"), b, 0644); err != nil {
				rollback()
				return nil, err
			}
		}
	}

	meta := ImportMeta{
		ExtraComposeFiles: reroot(extraFor(preview, opts), rootAt),
		SourceKind:        preview.SourceKind,
		SourceRef:         preview.Ref,
		SourceCommit:      preview.Commit,
		BaseFileName:      filepath.Base(preview.BaseFile),
	}
	if err := WriteImportMeta(dest, meta); err != nil {
		rollback()
		return nil, err
	}
	_ = os.RemoveAll(existing)

	return &ImportResult{
		Name:              name,
		Directory:         dest,
		ComposeFile:       filepath.Join(dest, "docker-compose.yml"),
		EnvIncluded:       envContent != "",
		Files:             files,
		OutsideSourceRoot: outside,
		Preview:           *preview,
		Spec:              spec,
	}, nil
}

func extraFor(preview *ImportPreview, opts ImportOptions) []string {
	return resolveExtraFiles(preview.Files, preview.BaseFile, opts.ExtraComposeFiles)
}

// reroot maps source-relative extra-file paths into stack-relative ones,
// dropping any that fall outside the base definition's directory.
func reroot(paths []string, rootAt string) []string {
	var out []string
	for _, p := range paths {
		if rootAt != "" {
			if !strings.HasPrefix(p, rootAt) {
				continue
			}
			p = strings.TrimPrefix(p, rootAt)
		}
		if p == "" {
			continue
		}
		if safe, err := SafeRelativePath(p); err == nil {
			out = append(out, safe)
		}
	}
	return out
}

// WriteImportMeta records provenance for a stack directory.
func WriteImportMeta(stackDir string, meta ImportMeta) error {
	contained, err := EnsureContained(stackDir, filepath.Join(stackDir, ImportMetaFileName))
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(contained, append(data, '\n'), 0644)
}

// ReadImportMeta returns the provenance record for a stack, or nil when the
// stack was created normally. A malformed sidecar is reported as absent: it is
// informational and must not break the stack page.
func ReadImportMeta(dir string) *ImportMeta {
	b, err := os.ReadFile(filepath.Join(dir, ImportMetaFileName))
	if err != nil {
		return nil
	}
	var meta ImportMeta
	if err := json.Unmarshal(b, &meta); err != nil {
		return nil
	}
	return &meta
}
