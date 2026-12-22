package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"conman-agent/internal/engine"
	"conman-agent/internal/hostenv"
	"conman-agent/internal/installer"
	"conman-agent/internal/paths"
	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"
)

// containerdSetupMu serialises the setup endpoint. Two concurrent installs on
// one host would race on the same download, the same service registration and
// the same PATH edit, and there is no useful semantics to recover from that.
var containerdSetupMu sync.Mutex

// engineRecordPath is where the OCI engine marker is read from. A variable for
// the same reason as defaultContainerdSocket: the tests redirect it to a
// temporary directory instead of writing to the agent's real state dir, and the
// status endpoints must be testable with an engine present.
var engineRecordPath = paths.EngineRecordPath()

// runtimeInstallStatus is the report the agent publishes in its host info. It
// performs no installs and changes nothing.
func runtimeInstallStatus() protocol.RuntimeStatus {
	inputs := installer.CollectGateInputs()
	gate := installer.CheckGate(inputs)
	where, found := installer.EndpointPresent()

	reason := gate.Reason
	switch {
	case found:
		reason = "containerd is already serving " + where
	case gate.OK:
		reason = "containerd can be installed on this host"
	case inputs.Verdict.AllowsInstall():
		reason = gate.Reason + " (this host is bare metal)"
	}
	status := protocol.RuntimeStatus{
		BaseMetal:       inputs.Verdict.AllowsInstall(),
		ContainerdFound: found,
		CanInstall:      gate.OK,
		Reason:          reason,
	}
	// The engine is reported alongside containerd because it, not containerd, is
	// what execs a container. "containerd is serving a socket" was once the whole
	// story and it hid hosts where nothing could actually start.
	status.OciEngine = recordedEngine(engineRecordPath)
	return status
}

// recordedEngine names the engine the agent will pass to containerd, from the
// marker a setup run wrote. Empty means no marker, which is correct for hosts
// conman never installed: their runtime is whatever containerd itself decides,
// and claiming one here would let the UI advertise an engine the agent is not
// actually naming.
func recordedEngine(recordPath string) string {
	if r, ok := engine.ReadRecord(recordPath); ok {
		return r.Name
	}
	return ""
}

// containerdStatusResponse is the GET status body.
type containerdStatusResponse struct {
	RuntimeStatus protocol.RuntimeStatus `json:"runtime_status"`
	// Endpoint is where containerd was found, when it was found.
	Endpoint string `json:"endpoint,omitempty"`
	// Version is the pinned release the installer would use.
	Version string `json:"version"`
	// GOOS / GOARCH are echoed so the UI can explain an unsupported platform.
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`
	// BootstrapEnabled is the operator opt-in, surfaced so a "can_install:
	// false" is never a mystery.
	BootstrapEnabled bool `json:"bootstrap_enabled"`
	// OverrideEnv tells an operator how to force the verdict on a platform that
	// cannot decide for itself.
	OverrideEnv string `json:"override_env"`
	// Engine is the OCI runtime engine this host would use, or empty where there
	// is nothing to install (Windows: the engine is the OS Host Compute Service).
	// Surfacing it matters because the engine, not containerd, is what actually
	// starts a container, and "containerd is installed" used to hide its absence.
	Engine string `json:"engine,omitempty"`
	// EnginePath is where that engine was found.
	EnginePath string `json:"engine_path,omitempty"`
	// EngineNote explains a skip or a reuse so an empty Engine is never a mystery.
	EngineNote string `json:"engine_note,omitempty"`
	// EngineEnv is the variable an operator sets to choose an engine, echoed so a
	// refusal names the knob rather than making them read the source.
	EngineEnv string `json:"engine_env"`
}

// engineReport describes the engine state without changing anything. EngineEnv
// is deliberately not resolved here: Selected() errors on an invalid value, and
// a bad CONMAN_OCI_ENGINE must fail the *install* loudly rather than blanking a
// status field the UI renders on every host.
func engineReport() (name, path, note string) {
	out, err := installer.InspectEngine(installer.Options{LookPath: defaultLookPath})
	if err != nil {
		return "", "", err.Error()
	}
	return out.Engine, out.Path, out.Reason
}

// handleContainerdStatus answers the readiness question with no side effects.
func (a *Agent) handleContainerdStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	inputs := installer.CollectGateInputs()
	gate := installer.CheckGate(inputs)
	where, found := installer.EndpointPresent()

	reason := gate.Reason
	if found {
		reason = fmt.Sprintf("containerd is already serving %s", where)
	}
	if gate.OK {
		reason = "containerd can be installed on this host"
	}

	resp := containerdStatusResponse{
		RuntimeStatus: protocol.RuntimeStatus{
			BaseMetal:       inputs.Verdict.AllowsInstall(),
			ContainerdFound: found,
			CanInstall:      gate.OK,
			Reason:          reason,
			// The same marker host info reports, read the same way, so the two
			// surfaces can never disagree about which engine is in charge.
			OciEngine: recordedEngine(engineRecordPath),
		},
		Endpoint:         where,
		Version:          installer.Version,
		GOOS:             runtime.GOOS,
		GOARCH:           runtime.GOARCH,
		BootstrapEnabled: inputs.BootstrapEnabled,
		OverrideEnv:      hostenv.OverrideEnv,
		EngineEnv:        engine.EngineEnv,
	}
	resp.Engine, resp.EnginePath, resp.EngineNote = engineReport()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// defaultLookPath is the real PATH probe used to pick a distro package manager.
func defaultLookPath(name string) (string, error) { return exec.LookPath(name) }

// progressEvent is one NDJSON line of install progress.
type progressEvent struct {
	Stage   string `json:"stage"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// writeProgress emits one NDJSON line and flushes it. Flushing per line is the
// whole point: without it the client gets the entire transcript at the end and
// the progress stream is worthless.
func writeProgress(w http.ResponseWriter, ev progressEvent) {
	line, err := json.Marshal(ev)
	if err != nil {
		return
	}
	if _, err := w.Write(append(line, '\n')); err != nil {
		return
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// handleContainerdSetup installs containerd, streaming NDJSON progress.
//
// Every gate is checked before anything is touched, and a refusal is reported
// with its own reason rather than a generic error. Nothing here reboots: where a
// reboot is required the stream says so and stops.
func (a *Agent) handleContainerdSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// The gate is evaluated before the stream starts so a refusal is a normal
	// HTTP status the control plane can surface, not a 200 followed by an error.
	inputs := installer.CollectGateInputs()
	gate := installer.CheckGate(inputs)
	if !gate.OK {
		status := http.StatusForbidden
		if gate.NeedsReboot {
			status = http.StatusConflict
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error":           gate.Reason,
			"reboot_required": gate.NeedsReboot,
		})
		return
	}

	if !containerdSetupMu.TryLock() {
		http.Error(w, "A containerd install is already running on this host", http.StatusConflict)
		return
	}
	defer containerdSetupMu.Unlock()

	// Headers mirror the pull endpoint: a stream of JSON objects, served as
	// application/json with no length, plus no-cache so no proxy buffers it.
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}

	emit := func(stage, status, message string) {
		writeProgress(w, progressEvent{Stage: stage, Status: status, Message: message})
	}
	log.Printf("containerd setup started (version %s, %s/%s)", installer.Version, runtime.GOOS, runtime.GOARCH)

	writeProgress(w, progressEvent{Stage: "plan", Status: "start",
		Message: fmt.Sprintf("Preparing to install containerd %s on %s/%s", installer.Version, runtime.GOOS, runtime.GOARCH)})

	planOpts := installer.Options{
		GOOS:           runtime.GOOS,
		GOARCH:         runtime.GOARCH,
		PackageManager: installer.SelectPackageManager(defaultLookPath),
	}
	steps, err := installer.Plan(planOpts)
	if err != nil {
		// No package manager and no pinned digest is a legitimate, explainable
		// refusal, surfaced as a 200 stream that ends in an error line.
		emit("plan", "error", err.Error())
		log.Printf("containerd setup failed to plan: %v", err)
		return
	}
	emit("plan", "done", fmt.Sprintf("%d steps planned", len(steps)))

	// On linux with passwordless sudo the gate passes as elevated, so the plan
	// has to run through sudo too; otherwise every step dies on EPERM.
	runner := installer.Runner{Prefix: installer.SudoPrefix()}
	if err := runner.Run(steps, emit); err != nil {
		log.Printf("containerd setup failed: %v", err)
		return
	}

	// Record which OCI engine the host now has. This is not bookkeeping: the
	// containerd runc-v2 shim execs the binary named "runc" unless told
	// otherwise, so without this record a freshly installed crun would sit on
	// disk unused and every container would still fail with "exec: runc: not
	// found". It runs after the steps so the recorded Version reflects what was
	// actually downloaded.
	emit("engine", "start", "Recording the OCI runtime engine")
	outcome, err := installer.WriteEngineRecord(planOpts, engineRecordPath)
	if err != nil {
		// A missing record degrades to the host default engine, which is the
		// pre-feature behaviour, so this is a warning rather than a failed install.
		emit("engine", "progress", "could not record the engine: "+err.Error())
		log.Printf("containerd setup could not record the OCI engine: %v", err)
	} else {
		msg := outcome.Reason
		if msg == "" {
			msg = outcome.Engine + " at " + outcome.Path
		}
		emit("engine", "done", outcome.Action+": "+msg)
		log.Printf("containerd setup engine decision: %s (%s)", outcome.Action, msg)
	}

	// A Windows host may still need a reboot before containers can actually run
	// (the Hyper-V / Windows Containers feature). conman never reboots: it says
	// so and leaves the decision to the operator.
	if runtime.GOOS == "windows" {
		emit("reboot", "progress",
			"No reboot performed. If the Windows Containers / Hyper-V feature was not already enabled, it must be enabled and the host rebooted by the operator before containers can run.")
	}

	emit("verify", "start", "Waiting for the containerd endpoint")
	where, ok := installer.WaitEndpoint(20 * time.Second)
	if !ok {
		emit("verify", "error", "containerd did not start serving its endpoint; the Windows Containers / Hyper-V feature may need enabling, which requires a reboot conman will not perform")
		return
	}
	emit("verify", "done", "containerd is serving "+where)

	// A serving socket is not a working host. containerd answers gRPC happily even
	// with no usable OCI runtime: it accepts the task and then every container
	// start fails when the shim cannot exec an engine, which is precisely the
	// failure "installed and serving" used to cover up. So run one real container
	// before claiming anything, in a namespace this probe owns and cleans up.
	emit("smoke", "start", "Verifying a container can actually start")
	smoke := conmanruntime.SmokeTest(context.Background(), where)
	switch smoke.Verdict {
	case conmanruntime.SmokePass:
		emit("smoke", "done", fmt.Sprintf("%s (in %s)", smoke.Reason, smoke.Duration))
		emit("complete", "done", "containerd "+installer.Version+" installed on "+where+
			"; verified by running "+smoke.Image+" to exit 0")
		log.Printf("containerd setup completed, endpoint %s, smoke test passed (%s)", where, smoke.Duration)
	case conmanruntime.SmokeFail:
		// The install itself worked, so this is not an error: it is an install that
		// cannot yet run containers, stated as such instead of being called done.
		emit("smoke", "error", smoke.Reason)
		emit("complete", "done", "containerd "+installer.Version+" is installed and serving, "+
			"but a container could NOT start: "+smoke.Reason)
		log.Printf("containerd setup completed, endpoint %s, but smoke test FAILED: %s", where, smoke.Reason)
	default:
		// Usually no outbound registry access. Say plainly what was not proven, so
		// nobody reads "done" as "verified".
		emit("smoke", "progress", "Not verified: "+smoke.Reason)
		emit("complete", "done", "containerd "+installer.Version+" installed and serving "+where+
			"; container start NOT verified ("+smoke.Reason+")")
		log.Printf("containerd setup completed, endpoint %s, smoke test inconclusive: %s", where, smoke.Reason)
	}
}
