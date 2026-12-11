package replicas

import (
	"fmt"
	"regexp"
	"strings"

	"conman-backend/internal/models"
)

// Field-level validation for replica groups. Validate is pure: the handler
// supplies the fleet view and the other groups, and gets back the list of
// problems. An empty list means the group may be written.

// NameRE is the rule for group and namespace names.
var NameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$`)

// Limits the API enforces.
const (
	MaxDesired     = 100
	MaxMaxUnavail  = 100
	maxPauseSecond = 24 * 60 * 60
)

// FieldError is one validation problem. Field is a dotted path into the group,
// such as "template.ports[0].host_port" or "placement.host_ids".
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// ValidateInput is the context Validate checks a group against.
type ValidateInput struct {
	// Hosts is the fleet, keyed by agent id.
	Hosts map[string]Host
	// Others are the stored groups, excluding the one being validated.
	Others []models.ReplicaGroup
}

// Validate checks one group. The group's Name, Namespace and any defaults must
// already be filled in by the caller.
func Validate(g models.ReplicaGroup, in ValidateInput) []FieldError {
	var errs []FieldError
	add := func(field, format string, args ...any) {
		errs = append(errs, FieldError{Field: field, Message: fmt.Sprintf(format, args...)})
	}

	if !NameRE.MatchString(g.Name) {
		add("name", "name must be 1-42 lowercase letters, digits or hyphens, starting and ending with a letter or digit")
	}
	if !NameRE.MatchString(g.Namespace) {
		add("namespace", "namespace must be 1-42 lowercase letters, digits or hyphens, starting and ending with a letter or digit")
	}
	for _, o := range in.Others {
		if o.Name == g.Name && o.Namespace == g.Namespace && o.ID != g.ID {
			add("name", "a replica group named %q already exists in namespace %q", g.Name, g.Namespace)
			break
		}
	}

	validateTemplate(g.Template, add)

	if g.Desired < 0 || g.Desired > MaxDesired {
		add("desired", "desired must be between 0 and %d", MaxDesired)
	}
	if g.Update.MaxUnavailable < 1 || g.Update.MaxUnavailable > MaxMaxUnavail {
		add("update.max_unavailable", "max_unavailable must be between 1 and %d", MaxMaxUnavail)
	}
	if g.Update.PauseSeconds < 0 || g.Update.PauseSeconds > maxPauseSecond {
		add("update.pause_seconds", "pause_seconds must be between 0 and %d", maxPauseSecond)
	}

	validatePlacement(g, in, add)
	validateHostPorts(g, in, add)
	return errs
}

// validateTemplate checks the container description, without reference to hosts.
func validateTemplate(t models.ReplicaTemplate, add func(field, format string, args ...any)) {
	if strings.TrimSpace(t.Image) == "" {
		add("template.image", "image is required")
	}
	for i, e := range t.Env {
		key, _, ok := strings.Cut(e, "=")
		if !ok || key == "" {
			add(fmt.Sprintf("template.env[%d]", i), "environment entries must be KEY=VALUE")
		}
	}
	for i, p := range t.Ports {
		f := fmt.Sprintf("template.ports[%d]", i)
		if p.ContainerPort < 1 || p.ContainerPort > 65535 {
			add(f+".container_port", "container_port must be between 1 and 65535")
		}
		if p.HostPort < 0 || p.HostPort > 65535 {
			add(f+".host_port", "host_port must be 0 (any) or between 1 and 65535")
		}
		if p.Protocol != "tcp" && p.Protocol != "udp" {
			add(f+".protocol", "protocol must be tcp or udp")
		}
	}
	for i, v := range t.Volumes {
		if err := checkVolume(v); err != "" {
			add(fmt.Sprintf("template.volumes[%d]", i), "%s", err)
		}
	}
	for k := range t.Labels {
		if strings.HasPrefix(k, LabelPrefix) {
			add("template.labels."+k, "label keys starting with %s are reserved", LabelPrefix)
		}
		if k == "" {
			add("template.labels", "label keys must not be empty")
		}
	}
	if t.Resources.CPUs < 0 {
		add("template.resources.cpus", "cpus must not be negative")
	}
	if t.Resources.MemoryMB < 0 {
		add("template.resources.memory_mb", "memory_mb must not be negative")
	}
	switch t.RestartPolicy {
	case "no", "on-failure", "always", "unless-stopped":
	default:
		add("template.restart_policy", "restart_policy must be no, on-failure, always or unless-stopped")
	}
}

// checkVolume accepts docker -v syntax, "src:dst[:ro]", with an absolute
// container path. It returns the problem, or "".
func checkVolume(v string) string {
	parts := strings.Split(v, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return "volume must be src:dst or src:dst:ro"
	}
	if strings.TrimSpace(parts[0]) == "" {
		return "volume source must not be empty"
	}
	if !strings.HasPrefix(parts[1], "/") {
		return "volume destination must be an absolute path"
	}
	if len(parts) == 3 && parts[2] != "ro" && parts[2] != "rw" {
		return "volume mode must be ro or rw"
	}
	return ""
}

func validatePlacement(g models.ReplicaGroup, in ValidateInput, add func(field, format string, args ...any)) {
	p := g.Placement
	if len(p.HostIDs) == 0 {
		add("placement.host_ids", "at least one host is required")
	}
	if p.Strategy != "spread" && p.Strategy != "pack" {
		add("placement.strategy", "strategy must be spread or pack")
	}
	seen := make(map[string]bool, len(p.HostIDs))
	for i, id := range p.HostIDs {
		f := fmt.Sprintf("placement.host_ids[%d]", i)
		if seen[id] {
			add(f, "host %s is listed more than once", id)
			continue
		}
		seen[id] = true
		h, ok := in.Hosts[id]
		if !ok || !h.Known {
			add(f, "host %s is not known to this server", id)
			continue
		}
		if !h.CanCreate {
			reason := h.Reason
			if reason == "" {
				reason = "container.create is not supported"
			}
			add(f, "host %s cannot create containers: %s", h.Name, reason)
		}
	}
	// A containerd host without nerdctl can only run host-networked containers
	// with nothing published. The message names the host, so the operator knows
	// which placement entry to drop.
	for _, id := range p.HostIDs {
		h, ok := in.Hosts[id]
		if !ok || !h.Known || !h.CanCreate || !h.HostNetworkOnly {
			continue
		}
		if len(g.Template.Ports) > 0 {
			add("template.ports", "host %s runs containerd without nerdctl, which cannot publish ports; remove the ports or drop the host", h.Name)
		}
		if g.Template.Network != "" && g.Template.Network != "host" {
			add("template.network", "host %s runs containerd without nerdctl, which only supports network host or none; drop the host or change the network", h.Name)
		}
	}
}

// validateHostPorts checks fixed host ports: one replica per host for each
// fixed port, and no clash with another group that runs on the same host.
func validateHostPorts(g models.ReplicaGroup, in ValidateInput, add func(field, format string, args ...any)) {
	type portKey struct {
		port  int
		proto string
	}
	mine := make(map[portKey]int)
	for i, p := range g.Template.Ports {
		if p.HostPort == 0 {
			continue
		}
		f := fmt.Sprintf("template.ports[%d].host_port", i)
		k := portKey{p.HostPort, p.Protocol}
		if _, dup := mine[k]; dup {
			add(f, "host port %d/%s is published twice in this template", p.HostPort, p.Protocol)
		}
		mine[k] = i
		if g.Desired > len(g.Placement.HostIDs) && len(g.Placement.HostIDs) > 0 {
			add(f, "fixed host port %d needs one host per replica: desired %d exceeds the %d hosts in placement", p.HostPort, g.Desired, len(g.Placement.HostIDs))
		}
	}
	if len(mine) == 0 {
		return
	}
	placed := make(map[string]bool, len(g.Placement.HostIDs))
	for _, id := range g.Placement.HostIDs {
		placed[id] = true
	}
	for _, o := range in.Others {
		if o.Desired == 0 || o.ID == g.ID {
			continue
		}
		for _, p := range o.Template.Ports {
			if p.HostPort == 0 {
				continue
			}
			if _, clash := mine[portKey{p.HostPort, p.Protocol}]; !clash {
				continue
			}
			for _, id := range o.Placement.HostIDs {
				if placed[id] {
					add("placement.host_ids", "host port %d/%s is already published by replica group %s/%s on host %s", p.HostPort, p.Protocol, o.Namespace, o.Name, id)
				}
			}
		}
	}
}
