package installer

import (
	"os"
	"path/filepath"
	"strings"

	"conman-agent/internal/engine"
)

// ContainerdConfigPaths are the files containerd reads by default. They are
// opened read-only and only ever consulted to answer two questions: has the
// operator chosen a runtime themselves, and which cgroup driver did they pick.
// conman never writes these files — on a Kubernetes node they hold the CRI
// configuration, and overwriting them would take the node's workloads with it.
var ContainerdConfigPaths = []string{
	"/etc/containerd/config.toml",
	`C:\Program Files\containerd\config.toml`,
}

// EngineOutcome reports what the engine decision was, so the progress stream can
// say something truer than "done".
type EngineOutcome struct {
	// Action is installed | reused | skipped-operator-config | none.
	Action string `json:"action"`
	Engine string `json:"engine,omitempty"`
	Path   string `json:"path,omitempty"`
	// Reason explains a skip or a reuse.
	Reason string `json:"reason,omitempty"`
}

// WriteEngineRecord records which OCI engine the agent should name when it
// creates a container.
//
// Recording is the half that makes the install work. Dropping crun into
// /usr/local/bin changes nothing by itself: containerd's runc-v2 shim execs the
// binary called "runc" unless the BinaryName option names another
// (v2 cmd/containerd-shim-runc-v2/runc/container.go sets
// CreateConfig.Runtime from opts.BinaryName), so a downloaded-but-unrecorded
// crun leaves every container failing exactly as it did before the feature.
//
// WriteEngineRecord decides and records the engine conman should name when it
// creates a container. It takes no binDir: engineBinPath(o) is the single source
// of truth, shared with the plan, so a record can never name a path the plan did
// not write to. Only an engine this run downloaded is recorded with our pinned
// Version; anything already on the host is someone else's build, and claiming it
// as ours would be a lie that survives into support conversations.
func WriteEngineRecord(o Options, recordPath string) (EngineOutcome, error) {
	o = o.withDefaults()
	if o.GOOS != "linux" {
		return EngineOutcome{Action: "none",
			Reason: "no OCI engine binary exists for " + o.GOOS + ": Windows containers run through the OS Host Compute Service"}, nil
	}
	if p := operatorConfiguredRuntime(); p != "" {
		return EngineOutcome{Action: "skipped-operator-config",
			Reason: "containerd is configured at " + p + "; leaving the operator's default runtime in charge"}, nil
	}
	// needed reports whether the plan had to download the engine, which is the
	// only case where our pinned Version may be recorded.
	e, needed, err := engineDecision(o)
	if err != nil {
		return EngineOutcome{}, err
	}
	at := engineBinPath(o, e)
	if _, err := statFile(at); err != nil {
		if onPath := engine.OnPath(e.Binary, o.LookPath); onPath != "" {
			return EngineOutcome{Action: "reused", Engine: e.Name, Path: onPath,
				Reason: "reusing the " + e.Name + " already at " + onPath}, nil
		}
		// Neither in the install dir nor on PATH: the download must have been
		// skipped or failed. Recording a path that does not exist would trade a
		// clear message for a confusing one at first container start.
		return EngineOutcome{Action: "none", Engine: e.Name,
			Reason: e.Binary + " is not present in the bin directory after the install steps"}, nil
	}

	// installed is derived, never passed in: engineDecision reports whether the
	// plan had to download, so a recorded Version can only ever be one we placed.
	version := ""
	if needed {
		version = e.Version
	}
	rec := engine.Record{
		Name: e.Name,
		// A version we did not install is recorded as unknown rather than as our
		// pinned one.
		Version: version,
		Path:    at,
		// Mirrored from the host's own containerd configuration, never invented:
		// a wrong cgroup driver is the classic "containers will not start", and
		// naming a runtime here overrides the config's value for every container
		// conman creates.
		SystemdCgroup: hostWantsSystemdCgroup(),
	}
	if err := engine.WriteRecord(recordPath, rec); err != nil {
		return EngineOutcome{}, err
	}
	action := "reused"
	if needed {
		action = "installed"
	}
	return EngineOutcome{Action: action, Engine: e.Name, Path: at}, nil
}

// InspectEngine reports the engine decision without writing anything, for the
// status endpoint. It shares engineDecision with the plan and the recorder, so
// what the UI shows is what an install would actually do rather than a second
// guess that can disagree with it.
func InspectEngine(o Options) (EngineOutcome, error) {
	o = o.withDefaults()
	if o.GOOS != "linux" {
		return EngineOutcome{Action: "none",
			Reason: "no OCI engine binary exists on " + o.GOOS + "; Windows containers run through the OS Host Compute Service"}, nil
	}
	if p := operatorConfiguredRuntime(); p != "" {
		return EngineOutcome{Action: "skipped-operator-config",
			Reason: "containerd is configured at " + p + "; its own default runtime stays in charge"}, nil
	}
	e, _, err := engineDecision(o)
	if err != nil {
		return EngineOutcome{}, err
	}
	// engineDecision reports needed=false for both "already on PATH" and "already
	// in the bin dir", so the two cases are told apart here, by where the file is.
	if at := engineBinPath(o, e); DefaultFileExists(at) {
		return EngineOutcome{Action: "reused", Engine: e.Name, Path: at,
			Reason: "already installed in " + engineBinDir(o)}, nil
	}
	if onPath := engine.OnPath(e.Binary, o.LookPath); onPath != "" {
		return EngineOutcome{Action: "reused", Engine: e.Name, Path: onPath,
			Reason: "found on PATH"}, nil
	}
	return EngineOutcome{Action: "none", Engine: e.Name,
		Reason: e.Binary + " is not installed; setup would fetch " + e.Name + " " + e.Version}, nil
}

// operatorConfiguredRuntime reports the first containerd config that names a
// runtime. A file that exists but names none — a stock `containerd config
// default` — is not an operator decision, and treating it as one would disable
// this feature on exactly the fresh hosts it exists for.
func operatorConfiguredRuntime() string {
	for _, p := range ContainerdConfigPaths {
		buf, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if namesRuntime(string(buf)) {
			return p
		}
	}
	return ""
}

// namesRuntime is a deliberately dumb line scan for the two keys that mean "a
// runtime was chosen": a named runtimes table, or default_runtime_name set to
// something other than the generated "runc". It is not a TOML parser on
// purpose: this reads a root-owned file we do not control, during an install,
// and a parser panic or a strict-format rejection would take the install down
// over a heuristic.
func namesRuntime(config string) bool {
	for _, raw := range strings.Split(config, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, ".runtimes.") {
			return true
		}
		if rest, ok := cutKey(line, "default_runtime_name"); ok {
			if val := strings.Trim(strings.TrimSpace(rest), `"'`); val != "" && val != "runc" {
				return true
			}
		}
	}
	return false
}

// hostWantsSystemdCgroup mirrors what the host's containerd config says, and
// only that. Absent means false, which is what `containerd config default`
// generates, so an absent value and an explicit false behave identically.
//
// This must not fall back to "is systemd PID 1": systemd being init says nothing
// about which driver the operator pointed containerd at, and getting it wrong
// here breaks every container conman creates on a working host. Changing a
// working host's cgroup driver is worse than not shipping the smaller engine.
func hostWantsSystemdCgroup() bool {
	for _, p := range ContainerdConfigPaths {
		buf, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, raw := range strings.Split(string(buf), "\n") {
			line := strings.TrimSpace(raw)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if rest, ok := cutKey(line, "SystemdCgroup"); ok {
				return strings.EqualFold(strings.TrimSpace(rest), "true")
			}
		}
	}
	return false
}

func cutKey(line, key string) (string, bool) {
	i := strings.Index(line, key)
	if i < 0 {
		return "", false
	}
	rest := line[i+len(key):]
	j := strings.Index(rest, "=")
	if j < 0 {
		return "", false
	}
	return rest[j+1:], true
}

func statFile(p string) (os.FileInfo, error) { return os.Stat(filepath.Clean(p)) }
