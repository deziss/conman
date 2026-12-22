package runtime

import (
	"context"

	"conman-agent/pkg/protocol"
)

// reasons shown to operators for containerd capabilities that are not available
// on this host. They are host facts: what is missing, not what is unbuilt.
const (
	reasonCtrdNetConn = "containerd cannot attach a network to a running container; re-create the container with the network"
	reasonCtrdVolBrow = "volume browsing is not implemented on containerd; browse through a container that mounts the volume"
	reasonCtrdScan    = "image scanning needs the trivy binary on the agent host (not found on PATH)"
	reasonCtrdCompose = "compose on containerd needs nerdctl installed on the agent host (not found on PATH)"
	reasonCtrdNetCNI  = "creating a network without nerdctl writes a bridge conflist; install nerdctl on the host for the full CNI setup"
	reasonCtrdNoNerd  = "bridge networking, published ports and volumes need nerdctl on the agent host; without it only host-network containers are created"
)

// Capabilities reports what this provider can do on this host, per key.
func (c *ContainerdProvider) Capabilities(ctx context.Context) map[string]protocol.Capability {
	return c.capabilities(ctx)
}

// capabilities builds the full map. Kubernetes policy (observe mode, protected
// namespaces) and the stopped-container rule for file access are applied per
// container, not here: the host supports the operation, the guard decides whether
// this container may take it.
func (c *ContainerdProvider) capabilities(ctx context.Context) map[string]protocol.Capability {
	caps := make(map[string]protocol.Capability, len(allCapabilityKeys))
	for _, k := range allCapabilityKeys {
		caps[k] = no(reasonNotImplemented)
	}
	native := []string{
		protocol.CapContainerStart, protocol.CapContainerStop, protocol.CapContainerKill,
		protocol.CapContainerRestart, protocol.CapContainerPause, protocol.CapContainerRemove,
		protocol.CapContainerUpdate, protocol.CapContainerTop, protocol.CapContainerStats,
		protocol.CapContainerExec, protocol.CapContainerPrune, protocol.CapImagePull,
		protocol.CapImageRemove, protocol.CapImageUpdateCheck, protocol.CapImagePrune,
		protocol.CapSystemDF, protocol.CapEvents,
	}
	for _, k := range native {
		caps[k] = yes("native")
	}
	caps[protocol.CapContainerLogs] = yes("file")

	// Stats and top keep their OS-specific wording: on Windows the sources for
	// CPU percentage, network counters and the command column do not exist, and
	// an all-zero chart must not be advertised as an ordinary native reading.
	caps[protocol.CapContainerStats], caps[protocol.CapContainerTop] = statsCapabilities()

	// Container creation: nerdctl gives full run semantics; without it the
	// native path is host networking only, and the capability says so.
	if _, ok := nerdctlOnHost(); ok {
		caps[protocol.CapContainerCreate] = yes("nerdctl")
	} else {
		caps[protocol.CapContainerCreate] = protocol.Capability{Supported: true, Via: "native", Reason: reasonCtrdNoNerd}
	}

	// Files: a running container only, which the per-container error explains.
	// On Windows there is no /proc root to walk, so the pair reports unsupported
	// and the UI hides the file browser.
	caps[protocol.CapContainerFilesRead], caps[protocol.CapContainerFilesWrite] = fileAccessCapabilities()

	if _, ok := trivyOnHost(); ok {
		caps[protocol.CapImageScan] = yes("native")
	} else {
		caps[protocol.CapImageScan] = no(reasonCtrdScan)
	}

	caps[protocol.CapNetworkList] = yes("file")
	caps[protocol.CapNetworkRemove] = yes("file")
	caps[protocol.CapNetworkPrune] = yes("file")
	caps[protocol.CapNetworkConnect] = no(reasonCtrdNetConn)
	if _, ok := nerdctlOnHost(); ok {
		caps[protocol.CapNetworkCreate] = yes("nerdctl")
	} else {
		caps[protocol.CapNetworkCreate] = protocol.Capability{Supported: true, Via: "file", Reason: reasonCtrdNetCNI}
	}

	for _, k := range []string{protocol.CapVolumeList, protocol.CapVolumeCreate, protocol.CapVolumeRemove, protocol.CapVolumePrune} {
		caps[k] = yes("file")
	}
	caps[protocol.CapVolumeBrowse] = no(reasonCtrdVolBrow)

	caps[protocol.CapSystemDF] = yes("native")

	// Build cache is a BuildKit concept: containerd itself has no cache store.
	// The agent reaches it through buildctl against the buildkitd socket, so the
	// capability follows the same host-dependency rule as trivy and nerdctl.
	if _, _, err := buildkitAvailable(); err == nil {
		caps[protocol.CapBuildCachePrune] = yes("buildctl")
	} else {
		caps[protocol.CapBuildCachePrune] = no(buildkitUnavailableReason())
	}

	if _, ok := nerdctlOnHost(); ok {
		caps[protocol.CapComposeApply] = yes("nerdctl")
		caps[protocol.CapComposeScale] = yes("nerdctl")
	} else {
		caps[protocol.CapComposeApply] = no(reasonCtrdCompose)
		caps[protocol.CapComposeScale] = no(reasonCtrdCompose)
	}

	caps[protocol.CapStackAdopt] = no(reasonNotImplemented)
	caps[protocol.CapSwarmServices] = no(reasonSwarmRuntime)
	return caps
}

// canonicalContainerdState maps a containerd task status to the canonical
// state vocabulary used across providers:
// created, running, paused, restarting, exited, dead, removing, unknown.
func canonicalContainerdState(status string) string {
	switch status {
	case "created", "running", "paused", "restarting", "exited", "dead", "removing":
		return status
	case "stopped":
		return "exited"
	case "pausing":
		return "paused"
	default:
		return "unknown"
	}
}

// allCapabilityKeys lists every capability key, so providers can report a
// complete map and never leave a key absent.
var allCapabilityKeys = []string{
	protocol.CapContainerCreate, protocol.CapContainerStart, protocol.CapContainerStop,
	protocol.CapContainerKill, protocol.CapContainerRestart, protocol.CapContainerPause,
	protocol.CapContainerRemove, protocol.CapContainerUpdate, protocol.CapContainerLogs,
	protocol.CapContainerExec, protocol.CapContainerStats, protocol.CapContainerTop,
	protocol.CapContainerFilesRead, protocol.CapContainerFilesWrite, protocol.CapContainerPrune,
	protocol.CapImagePull, protocol.CapImageRemove, protocol.CapImageUpdateCheck,
	protocol.CapImagePrune, protocol.CapImageScan,
	protocol.CapNetworkList, protocol.CapNetworkCreate, protocol.CapNetworkRemove,
	protocol.CapNetworkConnect, protocol.CapNetworkPrune,
	protocol.CapVolumeList, protocol.CapVolumeCreate, protocol.CapVolumeRemove,
	protocol.CapVolumeBrowse, protocol.CapVolumePrune,
	protocol.CapSystemDF, protocol.CapBuildCachePrune, protocol.CapComposeApply,
	protocol.CapComposeScale, protocol.CapStackAdopt, protocol.CapSwarmServices,
	protocol.CapEvents,
}
