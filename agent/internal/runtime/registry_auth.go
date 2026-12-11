package runtime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"conman-agent/pkg/protocol"

	"github.com/containerd/containerd/v2/core/remotes"
	"github.com/containerd/containerd/v2/core/remotes/docker"
)

// defaultDockerConfigPath is read when DOCKER_CONFIG is unset.
const defaultDockerConfigPath = "/root/.docker/config.json"

// registryCreds are the credentials one registry host accepts.
type registryCreds struct {
	user, pass, token string
}

// dockerConfigFile returns the path of the docker client config that holds
// registry credentials: $DOCKER_CONFIG/config.json, else /root/.docker/config.json.
func dockerConfigFile() string {
	if dir := os.Getenv("DOCKER_CONFIG"); dir != "" {
		return filepath.Join(dir, "config.json")
	}
	return defaultDockerConfigPath
}

// dockerHubHosts are the names Docker Hub answers to in config.json and in
// image references. They all map to one credential entry.
var dockerHubHosts = map[string]bool{
	"docker.io": true, "index.docker.io": true, "registry-1.docker.io": true,
}

// normalizeRegistryHost reduces a config.json key ("https://index.docker.io/v1/")
// or an image host to the bare registry host used for lookups.
func normalizeRegistryHost(key string) string {
	k := strings.TrimPrefix(strings.TrimPrefix(key, "https://"), "http://")
	host := k
	if i := strings.Index(k, "/"); i >= 0 {
		host = k[:i]
	}
	if dockerHubHosts[host] {
		return "docker.io"
	}
	return host
}

// loadRegistryCreds reads the "auths" section of a docker config.json. A
// missing file is not an error: anonymous pulls still work. credHelpers and
// credsStore are not consulted; only inline credentials are supported.
func loadRegistryCreds(path string) (map[string]registryCreds, error) {
	out := map[string]registryCreds{}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read docker config %s: %w", path, err)
	}
	var cfg struct {
		Auths map[string]struct {
			Auth          string `json:"auth"`
			Username      string `json:"username"`
			Password      string `json:"password"`
			IdentityToken string `json:"identitytoken"`
		} `json:"auths"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse docker config %s: %w", path, err)
	}
	for key, a := range cfg.Auths {
		c := registryCreds{user: a.Username, pass: a.Password, token: a.IdentityToken}
		if a.Auth != "" {
			if dec, err := base64.StdEncoding.DecodeString(a.Auth); err == nil {
				if u, p, ok := strings.Cut(string(dec), ":"); ok {
					c.user, c.pass = u, p
				}
			}
		}
		if c.user == "" && c.pass == "" && c.token == "" {
			continue
		}
		out[normalizeRegistryHost(key)] = c
	}
	return out, nil
}

// newRegistryResolver returns a containerd resolver that authenticates with
// the credentials in the docker config. It is used by pulls and by the
// update check, so both see the same registry access as `docker pull`.
func newRegistryResolver() (remotes.Resolver, error) {
	creds, err := loadRegistryCreds(dockerConfigFile())
	if err != nil {
		return nil, err
	}
	auth := docker.NewDockerAuthorizer(docker.WithAuthCreds(func(host string) (string, string, error) {
		c, ok := creds[normalizeRegistryHost(host)]
		if !ok {
			return "", "", nil
		}
		if c.token != "" {
			return "", c.token, nil
		}
		return c.user, c.pass, nil
	}))
	return docker.NewResolver(docker.ResolverOptions{
		Hosts: docker.ConfigureDefaultRegistries(docker.WithAuthorizer(auth)),
	}), nil
}

// refWithTag appends tag to imageStr unless the reference already names a tag
// or digest. An empty tag means "as written", which the Docker CLI treats as
// latest.
func refWithTag(imageStr, tag string) string {
	if tag == "" {
		return imageStr
	}
	last := imageStr
	if i := strings.LastIndex(imageStr, "/"); i >= 0 {
		last = imageStr[i+1:]
	}
	if strings.Contains(last, ":") || strings.Contains(imageStr, "@") {
		return imageStr
	}
	return imageStr + ":" + tag
}

// ImageUpdateFromDigests is the update decision shared by every provider. The
// remote digest is the manifest digest the registry serves for the tag; the
// image is current when one of its local repo digests already names it.
func ImageUpdateFromDigests(repository, tag string, localRepoDigests []string, remoteDigest string) *protocol.ImageUpdate {
	update := &protocol.ImageUpdate{Repository: repository, Tag: tag, NewDigest: remoteDigest}
	if remoteDigest == "" {
		return update
	}
	update.HasUpdate = true
	for _, local := range localRepoDigests {
		if strings.Contains(local, remoteDigest) {
			update.HasUpdate = false
			break
		}
	}
	return update
}

// CheckRegistryUpdate compares a local image's repo digests with the digest the
// registry currently serves for imageStr:tag. Podman and containerd use it;
// Docker keeps its own registry path.
func CheckRegistryUpdate(ctx context.Context, localRepoDigests []string, imageStr, tag string) (*protocol.ImageUpdate, error) {
	resolver, err := newRegistryResolver()
	if err != nil {
		return nil, err
	}
	return checkUpdateWith(ctx, resolver, localRepoDigests, imageStr, tag)
}

// checkUpdateWith is CheckRegistryUpdate with the resolver supplied, so tests can
// answer for the registry.
func checkUpdateWith(ctx context.Context, resolver remotes.Resolver, localRepoDigests []string, imageStr, tag string) (*protocol.ImageUpdate, error) {
	remote, err := resolveRegistryDigest(ctx, resolver, refWithTag(imageStr, tag))
	if err != nil {
		return nil, err
	}
	return ImageUpdateFromDigests(imageStr, tag, localRepoDigests, remote), nil
}

// resolveRegistryDigest asks the registry for the manifest digest of ref.
func resolveRegistryDigest(ctx context.Context, resolver remotes.Resolver, ref string) (string, error) {
	_, desc, err := resolver.Resolve(ctx, ref)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", ref, err)
	}
	return desc.Digest.String(), nil
}

// RegistryDigestFor returns the digest the registry serves for ref, using the
// docker config credentials.
func RegistryDigestFor(ctx context.Context, ref string) (string, error) {
	resolver, err := newRegistryResolver()
	if err != nil {
		return "", err
	}
	return resolveRegistryDigest(ctx, resolver, ref)
}
