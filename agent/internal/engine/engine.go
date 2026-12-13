// Package engine selects and provisions the OCI runtime engine that actually
// creates containers.
//
// The distinction that matters: containerd's release archive ships
// containerd-shim-runc-v2, which is a ttrpc listener that fork/execs an OCI
// engine binary. It does NOT ship that engine. Installing containerd from the
// tarball without an engine gives you a daemon that answers its socket and
// cannot start a single container — which is exactly what a containerd-only
// bootstrap used to produce. This package exists so the engine is a first-class,
// pinned, verified part of the install rather than an assumption.
//
// Two facts shape every choice here, both measured rather than recalled:
//
//   - Every OCI engine in existence is a Linux binary. runc, crun and youki
//     publish no Windows builds, because a Linux container needs namespaces,
//     cgroups, overlayfs and procfs, which the NT kernel does not provide. On
//     Windows the engine is containerd-shim-runhcs-v1 (already in containerd's
//     own archive) talking to the Host Compute Service, an OS feature we cannot
//     download. So Candidates() returns nothing on Windows, by physics, not by
//     omission.
//   - The engine is already swappable: containerd's runc-v2 shim options carry
//     BinaryName (api/types/runc/options/oci.pb.go), and containerd >= 1.6
//     accepts an absolute shim path as a runtime name. Using crun instead of
//     runc is a config write plus one client option, not a fork.
package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Versions are pinned for the same reason containerd's version is: an
// unreviewed "latest" lets an upstream release silently change what gets
// executed as root on a production host.
const (
	CrunVersion = "1.31"
	RuncVersion = "v1.6.0"
)

// Digests are SHA-256 of the exact binaries named by Binary below. They are
// copied from the checksum files each project publishes next to the release
// (crun: CHECKSUMS, runc: runc.sha256sum) and independently re-computed after
// download before being recorded here. They are required: an unverified binary
// fetched over HTTPS and then executed as root is a supply-chain vulnerability.
const (
	SHA256CrunAMD64 = "8cacae171bb0e5f9e275adac2eeb2c6ec8c69fdedff7b008eadd8cdd25b0d349"
	SHA256CrunARM64 = "f54fd58603ae031aa7a255af550bcffb035f28058aa1a971e6691b53f7f5a32e"
	SHA256RuncAMD64 = "84da88622bbfa6dcccf52262ef52e81847ff5831190be71fdc7db1358bd199a4"
	SHA256RuncARM64 = "604f08e0fabd63a58853210cee48f1edd16aa79bbef15a1a7d8f07f9f4fe2f72"
)

// EngineEnv lets an operator pick the engine. Default is auto, which means
// crun: the whole point of this feature is the smallest workable engine, and
// crun is a 3.65 MB C binary where runc is 8.3 MB of Go, with a lower idle
// footprint. Set it to runc on a host whose tooling assumes runc specifically.
const EngineEnv = "CONMAN_OCI_ENGINE"

// ShimRuncV2 is the runtime name containerd resolves to
// containerd-shim-runc-v2. crun is driven through that same shim via the
// BinaryName option, so no shim has to be installed or written.
const ShimRuncV2 = "io.containerd.runc.v2"

// DefaultRuntimeName is the name this package registers in containerd's
// config.toml as the host default. It is deliberately a *named* runtime rather
// than a rewrite of the built-in runc entry: an operator who later installs
// runc can delete the named entry and flip default_runtime_name back without
// having lost their original configuration.
const DefaultRuntimeName = "conman-crun"

// Engine describes one selectable OCI engine.
type Engine struct {
	// Name is the operator-facing id: "crun" or "runc".
	Name string
	// Version is the pinned release, tag included where the project uses one.
	Version string
	// Binary is the file name the installed binary gets, and the name the shim
	// looks for on PATH when nothing overrides it.
	Binary string
	// RuntimeName is the named runtime registered in config.toml, or "" for
	// engines left as the containerd built-in default.
	RuntimeName string
}

var (
	// Crun is the default engine: small, static, spec-complete for the
	// containerd runc-v2 shim path.
	Crun = Engine{
		Name:        "crun",
		Version:     CrunVersion,
		Binary:      "crun",
		RuntimeName: DefaultRuntimeName,
	}
	// Runc is the reference engine, offered for hosts whose existing tooling
	// expects runc by name.
	Runc = Engine{
		Name:    "runc",
		Version: RuncVersion,
		Binary:  "runc",
	}
)

// SupportedGoArch reports whether a prebuilt engine binary exists for this
// pair. crun publishes linux amd64/arm64/ppc64le/riscv64/s390x and runc
// publishes linux amd64/arm64/386/ppc64le/arm*/riscv64/s390x; both publish
// nothing for Windows. conman's own agent targets amd64/arm64, so that is the
// intersection pinned here rather than the union upstream offers.
func SupportedGoArch(goos, goarch string) bool {
	if goos != "linux" {
		return false
	}
	return goarch == "amd64" || goarch == "arm64"
}

// Candidates lists the engines this build can install, best default first.
// Empty on Windows and on unsupported architectures: there is nothing to
// download, and the caller must say so rather than 404ing.
func Candidates(goos, goarch string) []Engine {
	if !SupportedGoArch(goos, goarch) {
		return nil
	}
	return []Engine{Crun, Runc}
}

// Selected resolves the engine from EngineEnv. An unrecognised value is an
// error rather than a silent fallback: an operator who typed
// CONMAN_OCI_ENGINE=rnuc and quietly got crun would spend an afternoon chasing
// it.
func Selected(goos, goarch string) (Engine, error) {
	want := strings.ToLower(strings.TrimSpace(os.Getenv(EngineEnv)))
	if want == "" || want == "auto" {
		cands := Candidates(goos, goarch)
		if len(cands) == 0 {
			return Engine{}, fmt.Errorf("no OCI engine can be installed on %s/%s", goos, goarch)
		}
		return cands[0], nil
	}
	for _, e := range Candidates(goos, goarch) {
		if e.Name == want {
			return e, nil
		}
	}
	return Engine{}, fmt.Errorf("%s=%q is not an installable engine on %s/%s (want auto, crun or runc)",
		EngineEnv, want, goos, goarch)
}

// AssetName is the release asset holding this engine for this architecture.
// crun embeds its version and target in the asset name; runc names by GOARCH
// only, with the version living in the tag.
func (e Engine) AssetName(goarch string) (string, error) {
	switch e.Name {
	case "crun":
		return fmt.Sprintf("crun-%s-linux-%s", e.Version, goarch), nil
	case "runc":
		if goarch != "amd64" && goarch != "arm64" {
			return "", fmt.Errorf("no runc asset for %s", goarch)
		}
		return "runc." + goarch, nil
	}
	return "", fmt.Errorf("unknown engine %q", e.Name)
}

// URL is the release download for this engine/architecture.
func (e Engine) URL(goarch string) (string, error) {
	asset, err := e.AssetName(goarch)
	if err != nil {
		return "", err
	}
	switch e.Name {
	case "crun":
		return fmt.Sprintf("https://github.com/containers/crun/releases/download/%s/%s", e.Version, asset), nil
	case "runc":
		return fmt.Sprintf("https://github.com/opencontainers/runc/releases/download/%s/%s", e.Version, asset), nil
	}
	return "", fmt.Errorf("unknown engine %q", e.Name)
}

// SHA256 is the pinned digest for this engine/architecture. Empty means
// "refuse to install": the caller must not download what it cannot verify.
func (e Engine) SHA256(goarch string) string {
	switch e.Name {
	case "crun":
		switch goarch {
		case "amd64":
			return SHA256CrunAMD64
		case "arm64":
			return SHA256CrunARM64
		}
	case "runc":
		switch goarch {
		case "amd64":
			return SHA256RuncAMD64
		case "arm64":
			return SHA256RuncARM64
		}
	}
	return ""
}

// OnPath finds an engine binary already installed by someone else. It exists so
// a host that already has runc (from Docker, Podman, k3s or a distro package) is
// not quietly given a second engine: reusing what is there is smaller, and it is
// what the operator's other tools will use too.
func OnPath(name string, lookPath func(string) (string, error)) string {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if p, err := lookPath(name); err == nil {
		return p
	}
	return ""
}

// ExistingIn reports the engine binary already sitting in dir, or "". The
// installer owns the "where does it go" decision (see installer.engineBinDir),
// so this only answers "is it there", and takes a native path because the file
// is on the machine running this code.
func ExistingIn(dir, binary string) string {
	if dir == "" {
		return ""
	}
	p := filepath.Join(dir, binary)
	if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
		return p
	}
	return ""
}
