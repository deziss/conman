package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/pkg/cio"
	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/containerd/containerd/v2/pkg/oci"
)

// Smoke verification.
//
// "containerd is serving a socket" is not the same statement as "a container can
// start on this host", and for a long time the installer claimed the second thing
// on the strength of the first. The class of failure it hid is the missing or
// misconfigured OCI runtime: containerd answers gRPC happily, creates the task,
// and then the shim cannot exec an engine, so the operator gets a daemon that
// looks healthy and cannot run anything. This file proves the real thing, in a
// scope it owns, and reports *why* it failed when it cannot.
//
// It is deliberately blunt about limits: pulling a known image needs registry
// access, so a host without outbound network gets VerdictUnknown with that
// reason rather than a false "broken".

// SmokeImage is the workload used for the check. Busybox is ~4 MB, its shell is
// present in every variant, and `true` exits 0 without needing a TTY, a network
// namespace or a writable layer beyond the snapshot itself.
const SmokeImage = "docker.io/library/busybox:latest"

// smokeNamespace is where the probe runs. It is created and deleted by the probe
// so nothing can collide with a workload namespace, and it can never be mistaken
// for a container the operator owns.
const smokeNamespace = "conman-smoke"

// Verdicts. Unknown is not a failure: it is the honest answer when the host
// cannot be asked the question.
const (
	SmokePass    = "pass"
	SmokeFail    = "fail"
	SmokeUnknown = "unknown"
)

// SmokeResult is the outcome of one probe. Duration is included because "it
// worked but took 90 seconds" is information an operator wants when the
// alternative is a mysterious slow first container start.
type SmokeResult struct {
	Verdict   string `json:"verdict"`
	Reason    string `json:"reason"`
	Image     string `json:"image"`
	Namespace string `json:"namespace"`
	Stage     string `json:"stage"`
	// Marshals as nanoseconds, being a time.Duration; the UI prints it with
	// Duration.String(), so the field name must not claim milliseconds.
	Duration time.Duration `json:"duration"`
	ExitCode int32         `json:"exit_code"`
}

// OK reports whether the probe actually proved a container ran.
func (r SmokeResult) OK() bool { return r.Verdict == SmokePass }

// Errors that get their own reason string instead of a raw gRPC blob, because
// the operator has to act on the difference.
var (
	errSmokeNoEndpoint = errors.New("no containerd endpoint to probe")
	errSmokeNoImage    = errors.New("image could not be pulled")
	errSmokeNoRuntime  = errors.New("containerd could not start a task: no usable OCI runtime")
)

// maxSmokeStage bounds each phase. A stalled pull or a task that never reaches
// the running state must not pin the setup stream open forever.
const maxSmokeStage = 90 * time.Second

// SmokeTest connects to the containerd endpoint at address, runs one container
// from SmokeImage to a zero exit status, and removes everything it created.
//
// address is a containerd address as the client takes it: a unix socket path on
// Linux, or an npipe:// URL on Windows. An empty address is refused rather than
// guessed at, because probing the wrong daemon would report on the wrong host.
// SmokeImageEnv lets an operator name the image to probe with. It exists mainly
// for Windows, where a usable image must match the host's OS build and only the
// operator knows that build; the default image is refused there rather than
// guessed at.
const SmokeImageEnv = "CONMAN_SMOKE_IMAGE"

// smokeImage resolves the image for this host. An explicit override always wins.
// On Windows with no override there is no safe default: a Windows container's
// base image must match the host build revision, so pulling the "obvious" image
// fails on a perfectly healthy host and would report a false failure.
func smokeImage(goos string) (string, bool) {
	if v := strings.TrimSpace(os.Getenv(SmokeImageEnv)); v != "" {
		return v, true
	}
	// No safe default for Windows containers: the base image must match the host
	// build revision, so the Linux default would fail on a healthy host.
	return SmokeImage, goos != "windows"
}

// SmokeAddress turns an endpoint *probe* path into the address the containerd
// client dials. They differ on Windows: detection stats the raw \\.\pipe\ name,
// while the client's npipe handler expects the npipe:// URL form.
func SmokeAddress(probePath string) string { return smokeAddress(runtime.GOOS, probePath) }

// smokeAddress is the OS-parameterised form so the mapping is testable for both
// operating systems from whichever one the test happens to run on.
func smokeAddress(goos, probePath string) string {
	// `\\.\pipe\x` becomes `//./pipe/x`, and with the npipe:// prefix that is
	// exactly npipe:////./pipe/x — the same spelling paths.ContainerdSocket uses.
	if goos == "windows" && strings.HasPrefix(probePath, `\\.\pipe\`) {
		return "npipe://" + strings.ReplaceAll(probePath, `\`, "/")
	}
	return probePath
}

func SmokeTest(ctx context.Context, probePath string) SmokeResult {
	return smokeTest(ctx, runtime.GOOS, probePath)
}

// smokeTest is the OS-parameterised probe so the Windows refusal path is
// exercised on whichever OS the tests run on. Everything after the guard is a
// real containerd round-trip and is covered by the gated integration test.
func smokeTest(ctx context.Context, goos, probePath string) SmokeResult {
	started := time.Now()
	address := smokeAddress(goos, probePath)
	image, usable := smokeImage(goos)
	res := SmokeResult{Verdict: SmokeUnknown, Image: image, Namespace: smokeNamespace, Stage: "connect", ExitCode: -1}
	finish := func() SmokeResult {
		res.Duration = time.Since(started).Round(time.Millisecond)
		return res
	}

	// Checked in order of fundamentality: an endpoint we were never given is a
	// different problem from an image we cannot pick, and reporting the second
	// when the first is true would send the operator to the wrong setting.
	if strings.TrimSpace(address) == "" {
		res.Reason = errSmokeNoEndpoint.Error()
		return finish()
	}

	if !usable {
		res.Reason = "no probe image for Windows containers: the base image must match the host OS build, so set " + SmokeImageEnv + " to one that does"
		return finish()
	}

	ctx, cancel := context.WithTimeout(ctx, maxSmokeStage)
	defer cancel()

	client, err := containerd.New(address)
	if err != nil {
		res.Reason = fmt.Sprintf("connect to containerd at %s: %v", address, err)
		return finish()
	}
	defer client.Close()

	if serving, err := client.IsServing(ctx); err != nil || !serving {
		res.Verdict = SmokeFail
		if err == nil {
			err = errors.New("endpoint answered but is not serving")
		}
		res.Reason = fmt.Sprintf("containerd is not serving at %s: %v", address, err)
		return finish()
	}

	ns, err := ensureSmokeNamespace(ctx, client)
	if err != nil {
		res.Verdict = SmokeFail
		res.Reason = err.Error()
		return finish()
	}
	res.Namespace = ns
	nctx := namespaces.WithNamespace(ctx, ns)
	// The namespace is removed whatever happens inside it, so a failed probe
	// leaves no debris behind. Its own context outlives the probe's cancellation.
	// Only the namespace this probe created is ever deleted: if creation was
	// refused and we fell back to "default", deleting that would destroy a
	// namespace the operator owns.
	defer func() {
		if ns != smokeNamespace {
			return
		}
		cctx, ccancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer ccancel()
		_ = client.NamespaceService().Delete(cctx, ns)
	}()

	res.Stage = "pull"
	img, err := client.Pull(nctx, image, containerd.WithPullUnpack)
	if err != nil {
		// A pull needs outbound registry access. That is a property of the
		// network, not proof of a broken containerd, so it is not a failure.
		res.Verdict = SmokeUnknown
		res.Reason = fmt.Sprintf("%s: %v (this needs outbound access to the registry)", errSmokeNoImage.Error(), err)
		return finish()
	}

	id := "conman-smoke-" + randSuffix()
	res.Stage = "create"
	// Any leftover from an interrupted earlier probe is cleared first: a stale
	// snapshot for the same id fails the create with a confusing "already exists".
	if stale, err := client.LoadContainer(nctx, id); err == nil {
		_ = stale.Delete(nctx, containerd.WithSnapshotCleanup)
	}
	ctr, err := client.NewContainer(nctx, id,
		containerd.WithNewSnapshot(id+"-snap", img),
		containerd.WithNewSpec(oci.WithImageConfig(img), oci.WithProcessArgs("true")),
	)
	if err != nil {
		res.Verdict = SmokeFail
		res.Reason = fmt.Sprintf("create container: %v", err)
		return finish()
	}
	defer func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer ccancel()
		cctx = namespaces.WithNamespace(cctx, ns)
		if task, terr := ctr.Task(cctx, nil); terr == nil {
			_, _ = task.Delete(cctx, containerd.WithProcessKill)
		}
		_ = ctr.Delete(cctx, containerd.WithSnapshotCleanup)
	}()

	res.Stage = "start"
	// cio.NullIO, never nil: NewTask calls the creator unconditionally.
	task, err := ctr.NewTask(nctx, cio.NullIO)
	if err != nil {
		res.Verdict = SmokeFail
		res.Reason = classifyTaskError(err)
		return finish()
	}
	if err := task.Start(nctx); err != nil {
		res.Verdict = SmokeFail
		res.Reason = classifyTaskError(err)
		return finish()
	}

	res.Stage = "wait"
	ch, err := task.Wait(nctx)
	if err != nil {
		res.Verdict = SmokeFail
		res.Reason = fmt.Sprintf("wait for the probe container: %v", err)
		return finish()
	}
	select {
	case st := <-ch:
		res.ExitCode = int32(st.ExitCode())
		if st.ExitCode() != 0 {
			res.Verdict = SmokeFail
			res.Reason = fmt.Sprintf("probe container exited %d: %v", st.ExitCode(), st.Error())
			return finish()
		}
	case <-ctx.Done():
		res.ExitCode = -1
		res.Verdict = SmokeFail
		res.Reason = fmt.Sprintf("probe container did not exit within %s", maxSmokeStage)
		return finish()
	}

	res.Verdict = SmokePass
	res.Stage = "done"
	res.Reason = fmt.Sprintf("ran %s to exit 0", image)
	return finish()
}

// ensureSmokeNamespace creates the probe namespace and returns its name. Falls
// back to "default" if creation is refused, because a locked-down containerd may
// deny namespace writes while still allowing containers in an existing one;
// "default" exists on every install, and the container id is random, so the
// fallback cannot collide with anything.
func ensureSmokeNamespace(ctx context.Context, client *containerd.Client) (string, error) {
	store := client.NamespaceService()
	if err := store.Create(ctx, smokeNamespace, map[string]string{"conman.smoke": "true"}); err == nil {
		return smokeNamespace, nil
	}
	if names, err := store.List(ctx); err == nil {
		for _, n := range names {
			if n == "default" {
				return "default", nil
			}
		}
	}
	return "", errors.New("containerd refused to create the probe namespace and has no default namespace")
}

// classifyTaskError turns the shim's error into something an operator can act
// on. The engine-missing case is the whole reason this probe exists, so it gets
// named explicitly instead of being reported as an opaque task failure.
func classifyTaskError(err error) string {
	msg := err.Error()
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "executable file not found"),
		strings.Contains(low, "no such file or directory"),
		strings.Contains(low, "runc"),
		strings.Contains(low, "crun"):
		return fmt.Sprintf("%s: %v (install an OCI engine such as crun or runc)", errSmokeNoRuntime.Error(), msg)
	default:
		return fmt.Sprintf("start the probe container: %v", msg)
	}
}

// randSuffix keeps concurrent probes from sharing an id.
func randSuffix() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
