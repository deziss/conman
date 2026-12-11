package stack

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"conman-agent/internal/runtime"

	"gopkg.in/yaml.v3"
)

// ReconcileRequest defines parameters for updating and converging a stack
type ReconcileRequest struct {
	Name           string `json:"name"`
	ComposeContent string `json:"compose_content"`
	EnvContent     string `json:"env_content"`
	TargetService  string `json:"target_service,omitempty"`
	ReloadMode     string `json:"reload_mode,omitempty"`
	// ExtraFiles are support files the compose project bind-mounts or copies
	// (nginx.conf, certificates, SQL seeds). They are written transactionally:
	// if "docker compose up" fails, every write, directory and removal made here
	// is undone along with the compose/env rollback below.
	ExtraFiles []StackFileEntry `json:"extra_files,omitempty"`
	// RemoveFiles are stack-relative paths to delete before the deploy.
	RemoveFiles []string `json:"remove_files,omitempty"`
}

// ReconcileResult returns details of the convergence run
type ReconcileResult struct {
	Success    bool       `json:"success"`
	Status     string     `json:"status"`
	Output     string     `json:"output"`
	ConfigHash string     `json:"config_hash"`
	Spec       *StackSpec `json:"spec,omitempty"`
	Timestamp  time.Time  `json:"timestamp"`
	// ComposeFiles lists the manifests the deploy was given, in merge order, so
	// an override that was dropped (deleted, or rejected by the containment
	// check) is visible in the response instead of silently missing.
	ComposeFiles []string `json:"compose_files,omitempty"`
	// Warnings carries the reasons overrides were dropped.
	Warnings []string `json:"warnings,omitempty"`
}

// NewStorageWithBaseDir is an alias constructor for tests and specific directories
func NewStorageWithBaseDir(baseDir string) *Storage {
	return NewStorage(baseDir)
}

// serviceNameRe matches valid docker compose service names. TargetService is
// passed to "docker compose up" as a positional argv element, so anything
// outside this charset (in particular a leading '-', which would be parsed as
// an option) is rejected.
var serviceNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// ValidServiceName reports whether name is safe to pass as a compose service
// argument.
func ValidServiceName(name string) bool {
	return serviceNameRe.MatchString(name)
}

// ValidateComposeYAML validates that content is valid YAML containing a non-empty services section
func ValidateComposeYAML(content string) error {
	var raw map[string]interface{}
	if err := yaml.Unmarshal([]byte(content), &raw); err != nil {
		return fmt.Errorf("yaml syntax error: %w", err)
	}
	if raw == nil {
		return fmt.Errorf("empty compose definition")
	}

	services, ok := raw["services"]
	if !ok || services == nil {
		return fmt.Errorf("compose definition must include a 'services' block")
	}

	servicesMap, isMap := services.(map[string]interface{})
	if !isMap || len(servicesMap) == 0 {
		return fmt.Errorf("'services' block must contain at least one service definition")
	}

	return nil
}

// ParseEnvContent parses an environment file content into a key-value map
func ParseEnvContent(content string) map[string]string {
	result := make(map[string]string)
	lines := strings.Split(content, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		key := strings.TrimSpace(parts[0])
		val := ""
		if len(parts) == 2 {
			val = parts[1]
		}
		result[key] = val
	}
	return result
}

// CreateStackBackup copies active docker-compose.yml and .env to .bak files
func CreateStackBackup(stackDir string) error {
	composePath := filepath.Join(stackDir, "docker-compose.yml")
	envPath := filepath.Join(stackDir, ".env")
	specPath := filepath.Join(stackDir, ".conman.spec.json")

	// Clear stale backups before taking a new snapshot.
	_ = os.Remove(composePath + ".bak")
	_ = os.Remove(envPath + ".bak")
	_ = os.Remove(specPath + ".bak")

	if _, err := os.Stat(composePath); err == nil {
		if err := copyFile(composePath, composePath+".bak"); err != nil {
			return fmt.Errorf("failed to backup compose file: %w", err)
		}
	}
	if _, err := os.Stat(envPath); err == nil {
		if err := copyFile(envPath, envPath+".bak"); err != nil {
			return fmt.Errorf("failed to backup env file: %w", err)
		}
	}
	if _, err := os.Stat(specPath); err == nil {
		if err := copyFile(specPath, specPath+".bak"); err != nil {
			return fmt.Errorf("failed to backup spec metadata: %w", err)
		}
	}
	return nil
}

// RestoreStackBackup restores .bak files back to active compose and env files
func RestoreStackBackup(stackDir string) error {
	composePath := filepath.Join(stackDir, "docker-compose.yml")
	envPath := filepath.Join(stackDir, ".env")
	specPath := filepath.Join(stackDir, ".conman.spec.json")

	if _, err := os.Stat(composePath + ".bak"); err == nil {
		if err := copyFile(composePath+".bak", composePath); err != nil {
			return fmt.Errorf("failed to restore compose file: %w", err)
		}
	} else {
		_ = os.Remove(composePath)
	}
	if _, err := os.Stat(envPath + ".bak"); err == nil {
		if err := copyFile(envPath+".bak", envPath); err != nil {
			return fmt.Errorf("failed to restore env file: %w", err)
		}
	} else {
		_ = os.Remove(envPath)
	}
	if _, err := os.Stat(specPath + ".bak"); err == nil {
		if err := copyFile(specPath+".bak", specPath); err != nil {
			return fmt.Errorf("failed to restore spec metadata: %w", err)
		}
	} else {
		_ = os.Remove(specPath)
	}
	return nil
}

// RemoveStackBackup cleans up .bak files after successful convergence
func RemoveStackBackup(stackDir string) {
	composeBak := filepath.Join(stackDir, "docker-compose.yml.bak")
	envBak := filepath.Join(stackDir, ".env.bak")
	specBak := filepath.Join(stackDir, ".conman.spec.json.bak")
	os.Remove(composeBak)
	os.Remove(envBak)
	os.Remove(specBak)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

// ReconcileStack atomically converges a stack with the specified compose and env configs
func ReconcileStack(ctx context.Context, storage *Storage, req ReconcileRequest, compose runtime.ComposeRunner) (*ReconcileResult, error) {
	if compose == nil {
		compose = runtime.NewDockerComposeRunner()
	}
	if req.Name == "" {
		return nil, fmt.Errorf("stack name is required")
	}

	// Reject service names that could be parsed as options by docker compose
	// before touching disk: TargetService lands in exec argv verbatim.
	if req.TargetService != "" && !ValidServiceName(req.TargetService) {
		return nil, fmt.Errorf("invalid target service name %q: only [a-z0-9][a-z0-9_-] up to 63 chars are allowed", req.TargetService)
	}

	if err := ValidateComposeYAML(req.ComposeContent); err != nil {
		return nil, fmt.Errorf("invalid compose yaml: %w", err)
	}

	stackDir := storage.GetStackDir(req.Name)
	_ = CreateStackBackup(stackDir)

	// Stage support-file changes first so path validation rejects a bad request
	// before the compose/env rewrite begins. Removals and writes are journalled;
	// any failure below (including a failed "compose up") undoes them.
	extraTxn, err := BeginExtraFiles(stackDir, req.ExtraFiles, req.RemoveFiles)
	if err != nil {
		_ = RestoreStackBackup(stackDir)
		return nil, fmt.Errorf("invalid file changes: %w", err)
	}

	spec, err := storage.WriteStackFiles(req.Name, req.ComposeContent, req.EnvContent, "reconfigured")
	if err != nil {
		_ = extraTxn.Rollback()
		_ = RestoreStackBackup(stackDir)
		return nil, fmt.Errorf("failed to write stack configuration: %w", err)
	}

	// Prepare Docker Compose up -d command. The override files recorded at
	// import time have to be part of the same command: they are on disk in the
	// stack directory, and deploying without them silently drops the user's
	// override config.
	fileSet := ResolveComposeFiles(stackDir)
	LogComposeFileWarnings(req.Name, fileSet)
	envPath := filepath.Join(stackDir, ".env")

	global := fileSet.Args()
	if _, err := os.Stat(envPath); err == nil {
		global = append(global, "--env-file", envPath)
	}

	// TargetService was already validated (and would have been rolled back) above;
	// there is deliberately no second check here, because an early return from
	// this point onward would skip the extra-file and .bak rollbacks below and
	// leave a half-applied stack on disk.
	output, err := compose.Up(ctx,
		runtime.ComposeProject{Dir: stackDir, Global: global},
		runtime.ComposeUpOptions{RemoveOrphans: true, NoBuild: true, Service: req.TargetService},
	)
	if err != nil {
		// Convergence failed: Roll back files to prior state
		_ = extraTxn.Rollback()
		_ = RestoreStackBackup(stackDir)
		return &ReconcileResult{
			Success:      false,
			Status:       "rollback",
			Output:       string(output),
			ComposeFiles: fileSet.Files,
			Warnings:     fileSet.Warnings,
		}, fmt.Errorf("docker compose convergence failed (rolled back): %w\nOutput: %s", err, string(output))
	}

	// Convergence succeeded: Remove backups
	RemoveStackBackup(stackDir)
	if err := extraTxn.Commit(); err != nil {
		log.Printf("stack %q: deployed, but stale transaction staging could not be cleared: %v", req.Name, err)
	}

	return &ReconcileResult{
		Success:      true,
		Status:       "reconciled",
		Output:       string(output),
		ConfigHash:   spec.ConfigHash,
		Spec:         spec,
		Timestamp:    time.Now(),
		ComposeFiles: fileSet.Files,
		Warnings:     fileSet.Warnings,
	}, nil
}
