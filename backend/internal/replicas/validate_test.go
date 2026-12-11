package replicas

import (
	"strings"
	"testing"

	"conman-backend/internal/models"
)

func validGroup() models.ReplicaGroup {
	return models.ReplicaGroup{
		ID: 1, Name: "web", Namespace: "shop", Desired: 2, Generation: 1,
		Template: models.ReplicaTemplate{
			Image:         "nginx:1.27",
			Ports:         []models.ReplicaPort{{ContainerPort: 80, HostPort: 0, Protocol: "tcp"}},
			Volumes:       []string{"/data:/var/data:ro"},
			Labels:        map[string]string{"team": "web"},
			RestartPolicy: "unless-stopped",
		},
		Placement: models.ReplicaPlacement{HostIDs: []string{"h1", "h2"}, Strategy: "spread"},
		Update:    models.ReplicaUpdate{MaxUnavailable: 1},
	}
}

func fleetHosts(ids ...string) map[string]Host {
	m := map[string]Host{}
	for _, id := range ids {
		m[id] = Host{ID: id, Name: id, Known: true, Reachable: true, CanCreate: true}
	}
	return m
}

func hasError(errs []FieldError, field, substr string) bool {
	for _, e := range errs {
		if e.Field == field && strings.Contains(e.Message, substr) {
			return true
		}
	}
	return false
}

func TestValidateGroup(t *testing.T) {
	type tc struct {
		name   string
		mod    func(g *models.ReplicaGroup)
		in     func() ValidateInput
		field  string // expected field of an error, or "" for none
		substr string
	}
	base := func() ValidateInput { return ValidateInput{Hosts: fleetHosts("h1", "h2", "h3")} }
	cases := []tc{
		{name: "valid group has no errors"},
		{name: "bad name", mod: func(g *models.ReplicaGroup) { g.Name = "Web_1" }, field: "name"},
		{name: "name too long", mod: func(g *models.ReplicaGroup) { g.Name = strings.Repeat("a", 43) }, field: "name"},
		{name: "bad namespace", mod: func(g *models.ReplicaGroup) { g.Namespace = "-x" }, field: "namespace"},
		{name: "duplicate name in namespace", in: func() ValidateInput {
			in := base()
			in.Others = []models.ReplicaGroup{{ID: 7, Name: "web", Namespace: "shop"}}
			return in
		}, field: "name", substr: "already exists"},
		{name: "same name in another namespace is fine", in: func() ValidateInput {
			in := base()
			in.Others = []models.ReplicaGroup{{ID: 7, Name: "web", Namespace: "other"}}
			return in
		}},
		{name: "editing a group does not clash with itself", in: func() ValidateInput {
			in := base()
			in.Others = []models.ReplicaGroup{{ID: 1, Name: "web", Namespace: "shop"}}
			return in
		}},
		{name: "image required", mod: func(g *models.ReplicaGroup) { g.Template.Image = " " }, field: "template.image"},
		{name: "env needs KEY=VALUE", mod: func(g *models.ReplicaGroup) { g.Template.Env = []string{"NOEQ"} }, field: "template.env[0]"},
		{name: "port out of range", mod: func(g *models.ReplicaGroup) { g.Template.Ports[0].ContainerPort = 70000 }, field: "template.ports[0].container_port"},
		{name: "host port out of range", mod: func(g *models.ReplicaGroup) { g.Template.Ports[0].HostPort = 70000 }, field: "template.ports[0].host_port"},
		{name: "bad protocol", mod: func(g *models.ReplicaGroup) { g.Template.Ports[0].Protocol = "sctp" }, field: "template.ports[0].protocol"},
		{name: "volume needs absolute destination", mod: func(g *models.ReplicaGroup) { g.Template.Volumes = []string{"/data:var"} }, field: "template.volumes[0]"},
		{name: "volume mode must be ro or rw", mod: func(g *models.ReplicaGroup) { g.Template.Volumes = []string{"/d:/x:bogus"} }, field: "template.volumes[0]"},
		{name: "reserved label prefix rejected", mod: func(g *models.ReplicaGroup) { g.Template.Labels["io.conman.replica"] = "9" }, field: "template.labels.io.conman.replica", substr: "reserved"},
		{name: "negative cpus", mod: func(g *models.ReplicaGroup) { g.Template.Resources.CPUs = -1 }, field: "template.resources.cpus"},
		{name: "bad restart policy", mod: func(g *models.ReplicaGroup) { g.Template.RestartPolicy = "sometimes" }, field: "template.restart_policy"},
		{name: "no hosts", mod: func(g *models.ReplicaGroup) { g.Placement.HostIDs = nil }, field: "placement.host_ids"},
		{name: "bad strategy", mod: func(g *models.ReplicaGroup) { g.Placement.Strategy = "random" }, field: "placement.strategy"},
		{name: "unknown host", mod: func(g *models.ReplicaGroup) { g.Placement.HostIDs = []string{"ghost"} }, field: "placement.host_ids[0]", substr: "not known"},
		{name: "duplicate host", mod: func(g *models.ReplicaGroup) { g.Placement.HostIDs = []string{"h1", "h1"} }, field: "placement.host_ids[1]", substr: "more than once"},
		{name: "host without container.create", in: func() ValidateInput {
			in := base()
			in.Hosts["h2"] = Host{ID: "h2", Name: "h2", Known: true, Reachable: true, CanCreate: false, Reason: "read-only"}
			return in
		}, field: "placement.host_ids[1]", substr: "read-only"},
		{name: "desired above 100", mod: func(g *models.ReplicaGroup) { g.Desired = 101 }, field: "desired"},
		{name: "max_unavailable below 1", mod: func(g *models.ReplicaGroup) { g.Update.MaxUnavailable = 0 }, field: "update.max_unavailable"},
		{name: "negative pause", mod: func(g *models.ReplicaGroup) { g.Update.PauseSeconds = -1 }, field: "update.pause_seconds"},
		{name: "fixed host port needs one host per replica", mod: func(g *models.ReplicaGroup) {
			g.Template.Ports[0].HostPort = 8080
			g.Desired = 3
		}, field: "template.ports[0].host_port", substr: "one host per replica"},
		{name: "fixed host port with replicas within host count is fine", mod: func(g *models.ReplicaGroup) {
			g.Template.Ports[0].HostPort = 8080
		}},
		{name: "fixed host port clashes with another group on a shared host", mod: func(g *models.ReplicaGroup) {
			g.Template.Ports[0].HostPort = 8080
		}, in: func() ValidateInput {
			in := base()
			in.Others = []models.ReplicaGroup{{ID: 9, Name: "api", Namespace: "shop", Desired: 1,
				Template:  models.ReplicaTemplate{Ports: []models.ReplicaPort{{ContainerPort: 80, HostPort: 8080, Protocol: "tcp"}}},
				Placement: models.ReplicaPlacement{HostIDs: []string{"h2"}}}}
			return in
		}, field: "placement.host_ids", substr: "already published"},
		{name: "fixed host port on a different host is fine", mod: func(g *models.ReplicaGroup) {
			g.Template.Ports[0].HostPort = 8080
		}, in: func() ValidateInput {
			in := base()
			in.Others = []models.ReplicaGroup{{ID: 9, Name: "api", Namespace: "shop", Desired: 1,
				Template:  models.ReplicaTemplate{Ports: []models.ReplicaPort{{ContainerPort: 80, HostPort: 8080, Protocol: "tcp"}}},
				Placement: models.ReplicaPlacement{HostIDs: []string{"h3"}}}}
			return in
		}},
		{name: "containerd without nerdctl rejects ports", mod: func(g *models.ReplicaGroup) {
			g.Placement.HostIDs = []string{"h3"}
		}, in: func() ValidateInput {
			in := base()
			in.Hosts["h3"] = Host{ID: "h3", Name: "ctrd", Known: true, Reachable: true, CanCreate: true, HostNetworkOnly: true}
			return in
		}, field: "template.ports", substr: "without nerdctl"},
		{name: "containerd without nerdctl rejects bridge network", mod: func(g *models.ReplicaGroup) {
			g.Template.Ports = nil
			g.Template.Network = "bridge"
			g.Placement.HostIDs = []string{"h3"}
		}, in: func() ValidateInput {
			in := base()
			in.Hosts["h3"] = Host{ID: "h3", Name: "ctrd", Known: true, Reachable: true, CanCreate: true, HostNetworkOnly: true}
			return in
		}, field: "template.network"},
		{name: "containerd without nerdctl accepts host networking without ports", mod: func(g *models.ReplicaGroup) {
			g.Template.Ports = nil
			g.Template.Network = "host"
			g.Placement.HostIDs = []string{"h3"}
		}, in: func() ValidateInput {
			in := base()
			in.Hosts["h3"] = Host{ID: "h3", Name: "ctrd", Known: true, Reachable: true, CanCreate: true, HostNetworkOnly: true}
			return in
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := validGroup()
			if c.mod != nil {
				c.mod(&g)
			}
			in := base()
			if c.in != nil {
				in = c.in()
			}
			errs := Validate(g, in)
			if c.field == "" {
				if len(errs) != 0 {
					t.Fatalf("want no errors, got %+v", errs)
				}
				return
			}
			if !hasError(errs, c.field, c.substr) {
				t.Fatalf("want error on %q containing %q, got %+v", c.field, c.substr, errs)
			}
		})
	}
}
