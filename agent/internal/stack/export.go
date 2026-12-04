package stack

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// specFileName is the managed-stack manifest written by WriteStackFiles.
	specFileName = ".conman.spec.json"
)

// Environment export policies. The default is deliberately the most
// conservative: a stack export is something users email around, check into
// repositories and attach to tickets, and a .env riding along inside it turns
// every one of those into a secret leak.
const (
	// EnvExportExclude drops .env entirely and ships a names-only example file.
	EnvExportExclude = "exclude"
	// EnvExportNames writes .env.example with the keys and empty values.
	EnvExportNames = "names"
	// EnvExportInclude copies .env verbatim. Callers should require an explicit,
	// separately-confirmed opt-in for this.
	EnvExportInclude = "include"
)

// ExportOptions controls one archive export.
type ExportOptions struct {
	// EnvPolicy is one of the EnvExport* values; empty means EnvExportExclude.
	EnvPolicy string
}

// EnvKeysForExport returns the variable names defined by an environment file,
// sorted, so an export can describe what a stack needs without revealing values.
func EnvKeysForExport(envContent string) []string {
	keys := make([]string, 0)
	for k := range ParseEnvContent(envContent) {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// RenderEnvExample turns env content into a names-only file. Comments from the
// original are dropped because a comment line can itself carry a value
// ("# staging password is hunter2"), which is exactly the leak this mode exists
// to prevent.
func RenderEnvExample(envContent string) string {
	var b strings.Builder
	b.WriteString("# Environment required by this stack. Values are intentionally\n")
	b.WriteString("# empty - fill them in, or set them in ConMan's stack editor.\n")
	for _, k := range EnvKeysForExport(envContent) {
		b.WriteString(k)
		b.WriteString("=\n")
	}
	return b.String()
}

// exportedFileNames lists what an archive should contain, applying the env
// policy. Paths are relative and slash-separated.
func exportedFileNames(dir string, opts ExportOptions) ([]string, []string, error) {
	policy := opts.EnvPolicy
	if policy == "" {
		policy = EnvExportExclude
	}
	switch policy {
	case EnvExportExclude, EnvExportNames, EnvExportInclude:
	default:
		return nil, nil, fmt.Errorf("unknown environment export policy %q", policy)
	}

	var names []string
	err := filepath.Walk(dir, func(path string, fi os.FileInfo, werr error) error {
		if werr != nil {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if fi.IsDir() {
			if IsJunkPath(relSlash) || strings.HasSuffix(relSlash, ".replacing") {
				return filepath.SkipDir
			}
			return nil
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		base := filepath.Base(relSlash)
		if IsInternalStackFile(relSlash) || IsJunkPath(relSlash) {
			return nil
		}
		switch {
		case base == ".env":
			if policy != EnvExportInclude {
				return nil
			}
		case base == ".env.example":
			// Regenerated below when the policy asks for names; keep the source
			// copy otherwise.
			if policy == EnvExportNames || policy == EnvExportExclude {
				return nil
			}
		case base == specFileName:
			// Internal bookkeeping: it carries a config hash of the current
			// files, which is meaningless (and misleading) on another host.
			return nil
		}
		names = append(names, relSlash)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(names)

	var envKeys []string
	if policy != EnvExportInclude {
		if raw, err := os.ReadFile(filepath.Join(dir, ".env")); err == nil {
			envKeys = EnvKeysForExport(string(raw))
		}
	}
	return names, envKeys, nil
}

// WriteExportArchive streams a stack directory as a zip.
//
// It streams rather than buffering so a large build context does not double into
// memory, and it never includes .env unless explicitly asked.
func WriteExportArchive(w io.Writer, dir string, opts ExportOptions) error {
	names, envKeys, err := exportedFileNames(dir, opts)
	if err != nil {
		return err
	}
	policy := opts.EnvPolicy
	if policy == "" {
		policy = EnvExportExclude
	}

	zw := zip.NewWriter(w)
	defer zw.Close()

	for _, rel := range names {
		src, err := ResolveContained(dir, rel)
		if err != nil {
			return err
		}
		info, err := os.Stat(src)
		if err != nil {
			return err
		}
		f, err := zw.Create(rel)
		if err != nil {
			return err
		}
		fh, err := os.Open(src)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(f, fh)
		fh.Close()
		if copyErr != nil {
			return fmt.Errorf("failed to add %s: %w", rel, copyErr)
		}
		_ = info
	}

	if policy != EnvExportInclude {
		var content string
		if len(envKeys) > 0 {
			var b strings.Builder
			b.WriteString("# Environment required by this stack. Values are intentionally\n")
			b.WriteString("# empty - fill them in before deploying.\n")
			for _, k := range envKeys {
				b.WriteString(k)
				b.WriteString("=\n")
			}
			content = b.String()
		} else if raw, err := os.ReadFile(filepath.Join(dir, ".env.example")); err == nil {
			content = string(raw)
		}
		if content != "" {
			f, err := zw.Create(".env.example")
			if err != nil {
				return err
			}
			if _, err := f.Write([]byte(content)); err != nil {
				return err
			}
		}
	}
	return nil
}

// ExportSummary describes what an export would contain, so the UI can warn
// before producing an archive that carries secrets.
type ExportSummary struct {
	Files       []string `json:"files"`
	TotalBytes  int64    `json:"total_bytes"`
	EnvIncluded bool     `json:"env_included"`
	// EnvKeys are the variable names present in the stack's environment. They
	// are shown so an operator can see what an "include" export would leak.
	EnvKeys []string `json:"env_keys,omitempty"`
}

// SummarizeExport reports the contents of a prospective export.
func SummarizeExport(dir string, opts ExportOptions) (*ExportSummary, error) {
	names, envKeys, err := exportedFileNames(dir, opts)
	if err != nil {
		return nil, err
	}
	sum := &ExportSummary{
		Files:       names,
		EnvIncluded: opts.EnvPolicy == EnvExportInclude,
		EnvKeys:     envKeys,
	}
	if sum.EnvKeys == nil {
		if raw, err := os.ReadFile(filepath.Join(dir, ".env")); err == nil {
			sum.EnvKeys = EnvKeysForExport(string(raw))
		}
	}
	for _, rel := range names {
		if fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
			sum.TotalBytes += fi.Size()
		}
	}
	return sum, nil
}
