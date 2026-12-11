package runtime

import (
	"os/exec"

	"conman-agent/pkg/protocol"
)

// binaryOnPath reports whether an executable is available. Capabilities that
// shell out to a CLI are reported by its presence, not assumed.
func binaryOnPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func yes(via string) protocol.Capability {
	return protocol.Capability{Supported: true, Via: via}
}

func no(reason string) protocol.Capability {
	return protocol.Capability{Supported: false, Reason: reason}
}

const (
	reasonNotImplemented = "not implemented for this runtime yet"
	reasonNoDockerCLI    = "requires the docker CLI, which was not found on the agent host"
	reasonSwarm          = "Swarm service management is not implemented yet"
)

// dockerAPICapabilities is the full capability set of a Docker-compatible API
// provider. cliOK says whether the docker CLI is on PATH for compose and scans.
func dockerAPICapabilities(via string, cliOK bool) map[string]protocol.Capability {
	cliCap := yes("cli")
	if !cliOK {
		cliCap = no(reasonNoDockerCLI)
	}
	return map[string]protocol.Capability{
		protocol.CapContainerCreate:     yes(via),
		protocol.CapContainerStart:      yes(via),
		protocol.CapContainerStop:       yes(via),
		protocol.CapContainerKill:       yes(via),
		protocol.CapContainerRestart:    yes(via),
		protocol.CapContainerPause:      yes(via),
		protocol.CapContainerRemove:     yes(via),
		protocol.CapContainerUpdate:     yes(via),
		protocol.CapContainerLogs:       yes(via),
		protocol.CapContainerExec:       yes(via),
		protocol.CapContainerStats:      yes(via),
		protocol.CapContainerTop:        yes(via),
		protocol.CapContainerFilesRead:  yes(via),
		protocol.CapContainerFilesWrite: yes(via),
		protocol.CapContainerPrune:      yes(via),
		protocol.CapImagePull:           yes(via),
		protocol.CapImageRemove:         yes(via),
		protocol.CapImageUpdateCheck:    yes(via),
		protocol.CapImagePrune:          yes(via),
		protocol.CapImageScan:           scanCapability(cliOK),
		protocol.CapNetworkList:         yes(via),
		protocol.CapNetworkCreate:       yes(via),
		protocol.CapNetworkRemove:       yes(via),
		protocol.CapNetworkConnect:      yes(via),
		protocol.CapNetworkPrune:        yes(via),
		protocol.CapVolumeList:          yes(via),
		protocol.CapVolumeCreate:        yes(via),
		protocol.CapVolumeRemove:        yes(via),
		protocol.CapVolumeBrowse:        yes(via),
		protocol.CapVolumePrune:         yes(via),
		protocol.CapSystemDF:            yes(via),
		protocol.CapComposeApply:        cliCap,
		protocol.CapComposeScale:        cliCap,
		protocol.CapStackAdopt:          yes(via),
		protocol.CapSwarmServices:       no(reasonSwarm),
		protocol.CapEvents:              yes(via),
	}
}

// trivyOnHost reports whether the host trivy binary is installed, and where. Image
// scanning falls back to it when no docker CLI runs the trivy image.
func trivyOnHost() (string, bool) {
	p, err := exec.LookPath("trivy")
	return p, err == nil
}

// scanCapability is image.scan for a Docker-API provider: the docker CLI runs the
// trivy image (unchanged), else the host trivy binary, else unsupported.
func scanCapability(cliOK bool) protocol.Capability {
	if cliOK {
		return yes("cli")
	}
	if _, ok := trivyOnHost(); ok {
		return yes("native")
	}
	return no("image scanning needs the docker CLI or a trivy binary on the agent host")
}

// HostTrivyPath returns the host trivy binary, if one is installed.
func HostTrivyPath() (string, bool) { return trivyOnHost() }
