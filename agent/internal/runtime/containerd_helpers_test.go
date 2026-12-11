package runtime

import "github.com/docker/docker/api/types/container"

// containerResources builds the Docker resource shape the tests feed to
// linuxResourcesFromConfig.
func containerResources(memory, shares int64) container.Resources {
	return container.Resources{Memory: memory, CPUShares: shares}
}
