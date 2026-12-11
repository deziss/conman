package runtime

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ScaleOverrideFileName is the compose override conman writes to persist a
// service's replica count. It lives in the stack directory and is included in
// every compose invocation for the stack, so `up -d --remove-orphans` keeps the
// count the operator chose instead of reverting to the manifest's value.
//
// It is real compose input: an operator may export it with the stack, and it is
// not treated as agent bookkeeping.
const ScaleOverrideFileName = "conman.scale.override.yml"

// MaxScaleReplicas bounds the replica count a single request may set.
const MaxScaleReplicas = 100

// ErrScaleInvalid is wrapped by every rejection of a scale request. HTTP
// handlers map it to 400 Bad Request.
var ErrScaleInvalid = errors.New("invalid scale request")

const scaleOverrideHeader = "# Managed by conman (scale). Replica counts set from the Stacks page.\n"

// ValidateScaleTarget reports whether a service can be run as several replicas
// from the base compose manifest. Services that pin a container name, or that
// publish a fixed host port, cannot have two copies on one host.
func ValidateScaleTarget(baseCompose []byte, service string) error {
	var doc struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(baseCompose, &doc); err != nil {
		return fmt.Errorf("%w: parse compose file: %v", ErrScaleInvalid, err)
	}
	svc, ok := doc.Services[service]
	if !ok {
		return fmt.Errorf("%w: service %q is not defined in the compose file", ErrScaleInvalid, service)
	}
	if _, pinned := svc["container_name"]; pinned {
		return fmt.Errorf("%w: service %q sets container_name, so it cannot run more than one replica", ErrScaleInvalid, service)
	}
	ports, _ := svc["ports"].([]any)
	for _, p := range ports {
		if fixed, desc := publishesFixedHostPort(p); fixed {
			return fmt.Errorf("%w: service %q publishes a fixed host port (%s); remove the host port to scale it", ErrScaleInvalid, service, desc)
		}
	}
	return nil
}

// publishesFixedHostPort inspects one `ports:` entry in short ("host:container",
// "ip:host:container") or long (map with published) syntax. An entry with no
// host port, or an empty one, asks for a random port and is safe.
func publishesFixedHostPort(entry any) (bool, string) {
	switch v := entry.(type) {
	case string:
		parts := splitColons(v)
		if len(parts) >= 2 && parts[len(parts)-2] != "" {
			return true, v
		}
	case int:
		return false, ""
	case map[string]any:
		if pub, ok := v["published"]; ok && pub != nil && fmt.Sprint(pub) != "" {
			return true, fmt.Sprintf("published=%v", pub)
		}
	}
	return false, ""
}

func splitColons(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ':' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// WriteScaleOverride records replicas for service in the stack's override file,
// keeping the entries of other services. It returns a function that restores
// the previous file (or removes it) so a failed compose run leaves the stack as
// it was. The write is atomic: a temp file in the same directory, then rename.
func WriteScaleOverride(dir, service string, replicas int) (func() error, error) {
	if replicas < 0 || replicas > MaxScaleReplicas {
		return nil, fmt.Errorf("%w: replicas must be between 0 and %d", ErrScaleInvalid, MaxScaleReplicas)
	}
	path := filepath.Join(dir, ScaleOverrideFileName)
	prev, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	restore := func() error {
		if prev == nil {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
			return nil
		}
		return writeFileAtomic(dir, path, prev)
	}

	doc := map[string]any{}
	if prev != nil {
		if err := yaml.Unmarshal(prev, &doc); err != nil {
			return nil, fmt.Errorf("existing %s is not valid YAML: %w", ScaleOverrideFileName, err)
		}
		if doc == nil {
			doc = map[string]any{}
		}
	}
	services, _ := doc["services"].(map[string]any)
	if services == nil {
		services = map[string]any{}
	}
	svc, _ := services[service].(map[string]any)
	if svc == nil {
		svc = map[string]any{}
	}
	deploy, _ := svc["deploy"].(map[string]any)
	if deploy == nil {
		deploy = map[string]any{}
	}
	deploy["replicas"] = replicas
	svc["deploy"] = deploy
	services[service] = svc
	doc["services"] = services

	body, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(dir, path, append([]byte(scaleOverrideHeader), body...)); err != nil {
		return nil, err
	}
	return restore, nil
}

// writeFileAtomic replaces path with data through a temp file in dir.
func writeFileAtomic(dir, path string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".conman.scale-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
