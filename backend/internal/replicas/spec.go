package replicas

import (
	"fmt"
	"strconv"

	"conman-backend/internal/models"
)

// ContainerSpec is the Docker-shaped create request the agent accepts at
// POST /api/containers/create. The field names match the agent's
// runtime.ContainerSpec and the Docker API types it decodes into, so they are
// spelled out here rather than imported (backend and agent are separate modules).
type ContainerSpec struct {
	Name       string          `json:"name"`
	Config     ContainerConfig `json:"config"`
	HostConfig HostConfigSpec  `json:"host_config"`
}

// ContainerConfig mirrors the Docker container.Config fields a replica uses.
type ContainerConfig struct {
	Image        string              `json:"Image"`
	Cmd          []string            `json:"Cmd,omitempty"`
	Env          []string            `json:"Env,omitempty"`
	Labels       map[string]string   `json:"Labels"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts,omitempty"`
}

// HostConfigSpec mirrors the Docker container.HostConfig fields a replica uses.
type HostConfigSpec struct {
	PortBindings  map[string][]PortBinding `json:"PortBindings,omitempty"`
	Binds         []string                 `json:"Binds,omitempty"`
	RestartPolicy RestartPolicySpec        `json:"RestartPolicy"`
	NanoCPUs      int64                    `json:"NanoCpus,omitempty"`
	Memory        int64                    `json:"Memory,omitempty"`
	NetworkMode   string                   `json:"NetworkMode,omitempty"`
}

// PortBinding is one host binding. An empty HostPort lets the runtime pick.
type PortBinding struct {
	HostPort string `json:"HostPort"`
}

// RestartPolicySpec is the Docker restart policy.
type RestartPolicySpec struct {
	Name string `json:"Name"`
}

// BuildSpec returns the create request for replica idx of a group at its
// current generation. The labels carry the group identity the read model and
// the controller rely on.
func BuildSpec(g models.ReplicaGroup, idx int) ContainerSpec {
	t := g.Template
	labels := make(map[string]string, len(t.Labels)+4)
	for k, v := range t.Labels {
		labels[k] = v
	}
	labels[LabelNamespace] = g.Namespace
	labels[LabelGroup] = g.Name
	labels[LabelReplica] = strconv.Itoa(idx)
	labels[LabelGeneration] = strconv.FormatInt(g.Generation, 10)

	spec := ContainerSpec{
		Name: ContainerName(g.Namespace, g.Name, idx),
		Config: ContainerConfig{
			Image:  t.Image,
			Cmd:    t.Cmd,
			Env:    t.Env,
			Labels: labels,
		},
		HostConfig: HostConfigSpec{
			Binds:         t.Volumes,
			RestartPolicy: RestartPolicySpec{Name: restartPolicy(t.RestartPolicy)},
			NanoCPUs:      int64(t.Resources.CPUs * 1e9),
			Memory:        t.Resources.MemoryMB * 1024 * 1024,
			NetworkMode:   t.Network,
		},
	}
	if len(t.Ports) > 0 {
		spec.Config.ExposedPorts = map[string]struct{}{}
		spec.HostConfig.PortBindings = map[string][]PortBinding{}
		for _, p := range t.Ports {
			proto := p.Protocol
			if proto == "" {
				proto = "tcp"
			}
			key := fmt.Sprintf("%d/%s", p.ContainerPort, proto)
			spec.Config.ExposedPorts[key] = struct{}{}
			host := ""
			if p.HostPort != 0 {
				host = strconv.Itoa(p.HostPort)
			}
			spec.HostConfig.PortBindings[key] = append(spec.HostConfig.PortBindings[key], PortBinding{HostPort: host})
		}
	}
	return spec
}

func restartPolicy(p string) string {
	if p == "" {
		return "unless-stopped"
	}
	return p
}
