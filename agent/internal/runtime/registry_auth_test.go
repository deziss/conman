package runtime

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/containerd/containerd/v2/core/remotes"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// fakeResolver answers Resolve from a fixed table, as a registry would.
type fakeResolver struct {
	remotes.Resolver
	digests map[string]string
	calls   []string
}

func (f *fakeResolver) Resolve(ctx context.Context, ref string) (string, ocispec.Descriptor, error) {
	f.calls = append(f.calls, ref)
	d, ok := f.digests[ref]
	if !ok {
		return "", ocispec.Descriptor{}, errors.New("manifest unknown")
	}
	return ref, ocispec.Descriptor{Digest: digest.Digest(d)}, nil
}

const digestA = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
const digestB = "sha256:2222222222222222222222222222222222222222222222222222222222222222"

func TestLoadRegistryCredsDecodesAndNormalizesHubKeys(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	auth := base64.StdEncoding.EncodeToString([]byte("alice:s3cret"))
	body := `{"auths":{
		"https://index.docker.io/v1/":{"auth":"` + auth + `"},
		"ghcr.io":{"username":"bob","password":"tok"},
		"empty.example":{}
	}}`
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	creds, err := loadRegistryCreds(cfg)
	if err != nil {
		t.Fatal(err)
	}
	hub := creds["docker.io"]
	if hub.user != "alice" || hub.pass != "s3cret" {
		t.Fatalf("hub creds = %+v", hub)
	}
	if ghcr := creds["ghcr.io"]; ghcr.user != "bob" || ghcr.pass != "tok" {
		t.Fatalf("ghcr creds = %+v", ghcr)
	}
	if _, ok := creds["empty.example"]; ok {
		t.Fatal("entry without credentials must be skipped")
	}
}

func TestLoadRegistryCredsMissingFileIsAnonymous(t *testing.T) {
	creds, err := loadRegistryCreds(filepath.Join(t.TempDir(), "absent.json"))
	if err != nil || len(creds) != 0 {
		t.Fatalf("missing config = %v, %v; want empty and nil", creds, err)
	}
}

func TestDockerConfigFileHonoursDockerConfigEnv(t *testing.T) {
	// DOCKER_CONFIG comes from the environment, so the result uses the host
	// separator; the contract is "<$DOCKER_CONFIG>/config.json".
	t.Setenv("DOCKER_CONFIG", "/custom/docker")
	if got, want := dockerConfigFile(), filepath.Join("/custom/docker", "config.json"); got != want {
		t.Fatalf("dockerConfigFile = %s, want %s", got, want)
	}
	t.Setenv("DOCKER_CONFIG", "")
	if got := dockerConfigFile(); got != defaultDockerConfigPath {
		t.Fatalf("default = %s", got)
	}
}

func TestRefWithTag(t *testing.T) {
	cases := map[[2]string]string{
		{"nginx", "1.25"}:                    "nginx:1.25",
		{"nginx:1.24", "1.25"}:               "nginx:1.24",
		{"localhost:5000/app", "v2"}:         "localhost:5000/app:v2",
		{"localhost:5000/app:v1", "v2"}:      "localhost:5000/app:v1",
		{"ghcr.io/x/y@" + digestA, "latest"}: "ghcr.io/x/y@" + digestA,
		{"nginx", ""}:                        "nginx",
	}
	for in, want := range cases {
		if got := refWithTag(in[0], in[1]); got != want {
			t.Errorf("refWithTag(%q,%q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

func TestImageUpdateFromDigests(t *testing.T) {
	current := ImageUpdateFromDigests("nginx", "latest", []string{"nginx@" + digestA}, digestA)
	if current.HasUpdate {
		t.Fatal("matching local digest must report no update")
	}
	stale := ImageUpdateFromDigests("nginx", "latest", []string{"nginx@" + digestA}, digestB)
	if !stale.HasUpdate || stale.NewDigest != digestB {
		t.Fatalf("stale image = %+v, want update to %s", stale, digestB)
	}
	// A locally built image has no repo digest; the registry has one, so it differs.
	local := ImageUpdateFromDigests("app", "dev", nil, digestA)
	if !local.HasUpdate {
		t.Fatal("no local repo digest must count as an update")
	}
}

func TestCheckUpdateWithFakeResolver(t *testing.T) {
	fr := &fakeResolver{digests: map[string]string{
		"nginx:latest": digestB,
		"nginx:1.25":   digestA,
	}}
	ctx := context.Background()

	up, err := checkUpdateWith(ctx, fr, []string{"nginx@" + digestA}, "nginx", "latest")
	if err != nil {
		t.Fatal(err)
	}
	if !up.HasUpdate || up.NewDigest != digestB {
		t.Fatalf("latest update = %+v", up)
	}
	if fr.calls[0] != "nginx:latest" {
		t.Fatalf("resolver asked for %q, want nginx:latest", fr.calls[0])
	}

	same, err := checkUpdateWith(ctx, fr, []string{"nginx@" + digestA}, "nginx", "1.25")
	if err != nil {
		t.Fatal(err)
	}
	if same.HasUpdate {
		t.Fatal("pinned tag already at local digest must not report an update")
	}

	if _, err := checkUpdateWith(ctx, fr, nil, "missing/image", "x"); err == nil {
		t.Fatal("registry error must surface, not report an empty update")
	}
}

func TestPodmanAndDockerUseSharedUpdateDecision(t *testing.T) {
	// Both providers call ImageUpdateFromDigests through checkUpdateWith; the
	// decision for the same inputs must be identical regardless of provider.
	fr := &fakeResolver{digests: map[string]string{"alpine:3": digestB}}
	got, err := checkUpdateWith(context.Background(), fr, []string{"alpine@" + digestA}, "alpine", "3")
	if err != nil {
		t.Fatal(err)
	}
	want := ImageUpdateFromDigests("alpine", "3", []string{"alpine@" + digestA}, digestB)
	if got.HasUpdate != want.HasUpdate || got.NewDigest != want.NewDigest {
		t.Fatalf("shared decision differs: %+v vs %+v", got, want)
	}
}
