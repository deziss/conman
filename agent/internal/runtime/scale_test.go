package runtime

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const scaleComposeOK = `services:
  web:
    image: nginx
    ports:
      - "80"
      - "127.0.0.1::443"
  worker:
    image: busybox
    container_name: ""
`

func TestValidateScaleTargetAcceptsRandomPorts(t *testing.T) {
	if err := ValidateScaleTarget([]byte(scaleComposeOK), "web"); err != nil {
		t.Fatalf("web should scale: %v", err)
	}
}

func TestValidateScaleTargetRejections(t *testing.T) {
	cases := map[string]struct {
		yaml    string
		service string
		want    string
	}{
		"container_name": {`services:
  db:
    image: pg
    container_name: fixed-db
`, "db", "container_name"},
		"fixed short port": {`services:
  web:
    image: nginx
    ports: ["8080:80"]
`, "web", "fixed host port"},
		"fixed ip short port": {`services:
  web:
    image: nginx
    ports: ["127.0.0.1:8443:443"]
`, "web", "fixed host port"},
		"fixed long port": {`services:
  web:
    image: nginx
    ports:
      - target: 80
        published: 8080
`, "web", "fixed host port"},
		"unknown service": {scaleComposeOK, "nope", "not defined"},
	}
	for name, c := range cases {
		err := ValidateScaleTarget([]byte(c.yaml), c.service)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if !errors.Is(err, ErrScaleInvalid) {
			t.Errorf("%s: error %v does not wrap ErrScaleInvalid", name, err)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q lacks %q", name, err, c.want)
		}
	}
}

func TestWriteScaleOverridePersistsAndMerges(t *testing.T) {
	dir := t.TempDir()
	if _, err := WriteScaleOverride(dir, "web", 3); err != nil {
		t.Fatal(err)
	}
	restore, err := WriteScaleOverride(dir, "worker", 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = restore

	raw, err := os.ReadFile(filepath.Join(dir, ScaleOverrideFileName))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Services map[string]struct {
			Deploy struct {
				Replicas int `yaml:"replicas"`
			} `yaml:"deploy"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("override is not YAML: %v\n%s", err, raw)
	}
	if doc.Services["web"].Deploy.Replicas != 3 {
		t.Fatalf("web replicas lost after second write:\n%s", raw)
	}
	if doc.Services["worker"].Deploy.Replicas != 0 {
		t.Fatalf("worker replicas = %d, want 0", doc.Services["worker"].Deploy.Replicas)
	}
	if !strings.HasPrefix(string(raw), "# Managed by conman") {
		t.Fatal("override must carry the managed-by header")
	}
}

func TestWriteScaleOverrideRestoreRemovesOrRevertsFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ScaleOverrideFileName)

	restore, err := WriteScaleOverride(dir, "web", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("restore of a new override must delete it, stat err=%v", err)
	}

	if _, err := WriteScaleOverride(dir, "web", 2); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	restore, err = WriteScaleOverride(dir, "web", 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatalf("restore must revert to the previous content:\n%s\n---\n%s", before, after)
	}
}

func TestWriteScaleOverrideRejectsOutOfRange(t *testing.T) {
	dir := t.TempDir()
	if _, err := WriteScaleOverride(dir, "web", -1); !errors.Is(err, ErrScaleInvalid) {
		t.Fatalf("negative = %v", err)
	}
	if _, err := WriteScaleOverride(dir, "web", MaxScaleReplicas+1); !errors.Is(err, ErrScaleInvalid) {
		t.Fatalf("too large = %v", err)
	}
}

func TestScaleValidationRunsBeforeAnyCompose(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, composeBaseFileName), []byte(`services:
  web:
    image: nginx
    ports: ["8080:80"]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	// bin "docker" would be run if validation passed; the rejection must happen
	// first, so no override is written either.
	c := &dockerCompose{bin: "docker"}
	_, err := c.Scale(t.Context(), ComposeProject{Dir: dir}, "web", 2)
	if !errors.Is(err, ErrScaleInvalid) {
		t.Fatalf("Scale = %v, want ErrScaleInvalid", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, ScaleOverrideFileName)); !os.IsNotExist(statErr) {
		t.Fatal("a rejected scale must not leave an override file")
	}
}

func TestNerdctlComposeReportsMissingBinaryAsUnsupported(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c := NewNerdctlComposeRunner("/run/containerd/containerd.sock", "default")
	_, err := c.Ps(t.Context(), ComposeProject{Dir: t.TempDir()})
	if !errors.Is(err, ErrNotSupported) {
		t.Fatalf("missing nerdctl = %v, want ErrNotSupported", err)
	}
}
