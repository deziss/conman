package service

import (
	"conman-backend/internal/models"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// stackNameRe allowlists stack names used as filesystem directory components.
// Deploy/Down join this directly into a path via filepath.Join — without this
// check a name like "../../etc/cron.d" would let a stack write and execute
// a compose file anywhere on disk the server process can reach.
var stackNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// ValidateStackName reports whether name is safe to use as a stack directory
// component. Exported so handlers can validate before the model even hits the DB.
func ValidateStackName(name string) error {
	if !stackNameRe.MatchString(name) {
		return fmt.Errorf("invalid stack name %q: must match ^[a-z0-9][a-z0-9_-]{0,62}$", name)
	}
	return nil
}

type ComposeService struct {
	DataDir string
}

func NewComposeService() *ComposeService {
	// Determine data directory for stacks
	// Assuming config.AppConfig.DatabaseURL is something like "data/app.db", we use "data/stacks"
	// Or just use "data/stacks" relative to CWD.
	dataDir := "data/stacks"
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		fmt.Printf("Failed to create stacks dir: %v\n", err)
	}
	return &ComposeService{DataDir: dataDir}
}

func (s *ComposeService) Deploy(stack *models.Stack) error {
	if err := ValidateStackName(stack.Name); err != nil {
		return err
	}
	stackDir := filepath.Join(s.DataDir, stack.Name)
	if err := os.MkdirAll(stackDir, 0755); err != nil {
		return fmt.Errorf("failed to create stack dir: %w", err)
	}

	// Write compose file
	composePath := filepath.Join(stackDir, "docker-compose.yml")
	if err := os.WriteFile(composePath, []byte(stack.ComposeContent), 0644); err != nil {
		return fmt.Errorf("failed to write compose file: %w", err)
	}

	// Write .env file
	envPath := filepath.Join(stackDir, ".env")
	if err := os.WriteFile(envPath, []byte(stack.EnvContent), 0644); err != nil {
		return fmt.Errorf("failed to write env file: %w", err)
	}

	// Execute docker compose up
	// We use "docker compose" (V2)
	cmd := exec.Command("docker", "compose", "-f", composePath, "--env-file", envPath, "up", "-d", "--remove-orphans")
	cmd.Dir = stackDir
	// Capture output
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("compose up failed: %s: %w", string(output), err)
	}

	return nil
}

func (s *ComposeService) Down(stack *models.Stack) error {
	if err := ValidateStackName(stack.Name); err != nil {
		return err
	}
	stackDir := filepath.Join(s.DataDir, stack.Name)
	composePath := filepath.Join(stackDir, "docker-compose.yml")
	envPath := filepath.Join(stackDir, ".env")

	cmd := exec.Command("docker", "compose", "-f", composePath, "--env-file", envPath, "down")
	cmd.Dir = stackDir
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("compose down failed: %s: %w", string(output), err)
	}
	return nil
}

func (s *ComposeService) GetStatus(stack *models.Stack) (string, error) {
	if err := ValidateStackName(stack.Name); err != nil {
		return "error", err
	}
	stackDir := filepath.Join(s.DataDir, stack.Name)
	composePath := filepath.Join(stackDir, "docker-compose.yml")

	// Check if running
	// docker compose ps --format json
	cmd := exec.Command("docker", "compose", "-f", composePath, "ps", "--format", "json")
	cmd.Dir = stackDir
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "error", fmt.Errorf("compose ps failed: %s: %w", string(output), err)
	}

	containers, err := parseComposeContainerOutput(output)
	if err != nil {
		return "error", err
	}
	return ClassifyComposeStatus(containers), nil
}

type ContainerInfo struct {
	Name       string `json:"Name"`
	State      string `json:"State"`
	Service    string `json:"Service"`
	Publishers []struct {
		URL           string `json:"URL"`
		TargetPort    int    `json:"TargetPort"`
		PublishedPort int    `json:"PublishedPort"`
		Protocol      string `json:"Protocol"`
	} `json:"Publishers"`
}

// parseComposeContainerOutput accepts both a JSON array and Docker Compose
// newline-delimited JSON objects.
func parseComposeContainerOutput(output []byte) ([]ContainerInfo, error) {
	trimmed := strings.TrimSpace(string(output))
	if trimmed == "" || trimmed == "[]" {
		return []ContainerInfo{}, nil
	}

	var containers []ContainerInfo
	if err := json.Unmarshal([]byte(trimmed), &containers); err == nil {
		return containers, nil
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	containers = nil
	for {
		var container ContainerInfo
		err := dec.Decode(&container)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to parse compose ps output: %w", err)
		}
		containers = append(containers, container)
	}
	return containers, nil
}

// ClassifyComposeStatus reports active when every container is running,
// partial when only some are running, and exited/stopped when none are running.
func ClassifyComposeStatus(containers []ContainerInfo) string {
	if len(containers) == 0 {
		return "stopped"
	}

	running := 0
	for _, container := range containers {
		if strings.EqualFold(strings.TrimSpace(container.State), "running") {
			running++
		}
	}
	if running == len(containers) {
		return "active"
	}
	if running > 0 {
		return "partial"
	}
	return "exited"
}

func (s *ComposeService) GetContainers(stack *models.Stack) ([]ContainerInfo, error) {
	if err := ValidateStackName(stack.Name); err != nil {
		return nil, err
	}
	stackDir := filepath.Join(s.DataDir, stack.Name)
	composePath := filepath.Join(stackDir, "docker-compose.yml")

	cmd := exec.Command("docker", "compose", "-f", composePath, "ps", "--format", "json")
	cmd.Dir = stackDir
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("compose ps failed: %s: %w", string(output), err)
	}

	return parseComposeContainerOutput(output)
}
