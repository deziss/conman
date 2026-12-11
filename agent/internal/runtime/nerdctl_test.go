package runtime

import (
	"reflect"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"
)

func TestBuildRunArgsMapsContainerSpec(t *testing.T) {
	spec := ContainerSpec{
		Name: "web-1",
		Config: &container.Config{
			Image:      "nginx:1.25",
			Env:        []string{"MODE=prod", "EMPTY="},
			Labels:     map[string]string{"team": "edge", "app": "web"},
			Cmd:        []string{"nginx", "-g", "daemon off;"},
			WorkingDir: "/srv",
			User:       "101",
		},
		HostConfig: &container.HostConfig{
			PortBindings: nat.PortMap{
				"80/tcp":   {{HostIP: "127.0.0.1", HostPort: "8080"}},
				"53/udp":   {{HostPort: "5353"}},
				"9000/tcp": {{}},
			},
			Binds:         []string{"/data/web:/var/www:ro"},
			NetworkMode:   "backend",
			RestartPolicy: container.RestartPolicy{Name: "unless-stopped"},
			Resources:     container.Resources{Memory: 268435456, NanoCPUs: 1500000000},
			DNS:           []string{"10.0.0.2"},
		},
	}
	got, err := BuildRunArgs(spec, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"run", "-d",
		"--name=web-1",
		"--user=101",
		"--workdir=/srv",
		"--env=MODE=prod", "--env=EMPTY=",
		"--label=app=web", "--label=team=edge",
		"--publish=5353:53/udp",
		"--publish=127.0.0.1:8080:80",
		"--publish=9000",
		"--volume=/data/web:/var/www:ro",
		"--network=backend",
		"--dns=10.0.0.2",
		"--restart=unless-stopped",
		"--memory=268435456",
		"--cpus=1.5",
		"nginx:1.25",
		"nginx", "-g", "daemon off;",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv mismatch\n got: %q\nwant: %q", got, want)
	}
}

func TestBuildRunArgsRejectsFlagLikeInput(t *testing.T) {
	cases := []ContainerSpec{
		{Config: &container.Config{Image: "--privileged"}},
		{Name: "-x", Config: &container.Config{Image: "nginx"}},
		{Name: "bad name", Config: &container.Config{Image: "nginx"}},
		{Config: &container.Config{Image: "nginx"}, HostConfig: &container.HostConfig{Binds: []string{"-v"}}},
		{Config: nil},
	}
	for i, c := range cases {
		if _, err := BuildRunArgs(c, ""); err == nil {
			t.Errorf("case %d accepted: %+v", i, c)
		}
	}
}

func TestBuildRunArgsLogDriverLabelOnlyWhenConmanSelected(t *testing.T) {
	base := ContainerSpec{Config: &container.Config{Image: "busybox"}}
	logURI := "binary:///var/lib/conman-agent/bin/conman-agent?log-driver=%2Fvar%2Flib%2Fconman-agent%2Flogs"

	plain, _ := BuildRunArgs(base, logURI)
	for _, a := range plain {
		if strings.Contains(a, labelConmanLogURI) {
			t.Fatalf("nerdctl logging must not get the conman label: %q", a)
		}
	}

	conman := base
	conman.HostConfig = &container.HostConfig{LogConfig: container.LogConfig{Type: conmanLogDriverType}}
	args, _ := BuildRunArgs(conman, logURI)
	found := false
	for _, a := range args {
		if a == "--label="+labelConmanLogURI+"="+logURI {
			found = true
		}
	}
	if !found {
		t.Fatalf("conman log driver not labelled: %q", args)
	}

	jsonFile := base
	jsonFile.HostConfig = &container.HostConfig{LogConfig: container.LogConfig{Type: "json-file"}}
	args, _ = BuildRunArgs(jsonFile, logURI)
	if !contains(args, "--log-driver=json-file") {
		t.Fatalf("explicit nerdctl driver not passed: %q", args)
	}
}

func TestBuildRunArgsEntrypointSplitAndMounts(t *testing.T) {
	spec := ContainerSpec{
		Config: &container.Config{Image: "app", Entrypoint: []string{"/bin/sh", "-c"}, Cmd: []string{"echo hi"}},
		HostConfig: &container.HostConfig{
			Mounts:     []mount.Mount{{Type: mount.TypeVolume, Source: "pgdata", Target: "/var/lib/pg"}},
			Privileged: true,
			CapAdd:     []string{"NET_ADMIN"},
		},
		NetworkingConfig: &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{"b": {}, "a": {}}},
	}
	args, err := BuildRunArgs(spec, "")
	if err != nil {
		t.Fatal(err)
	}
	if !contains(args, "--entrypoint=/bin/sh") {
		t.Fatalf("entrypoint not split: %q", args)
	}
	if !contains(args, "--mount=type=volume,dst=/var/lib/pg,src=pgdata") {
		t.Fatalf("mount missing: %q", args)
	}
	if !contains(args, "--privileged") || !contains(args, "--cap-add=NET_ADMIN") {
		t.Fatalf("privilege flags missing: %q", args)
	}
	if !contains(args, "--network=a") {
		t.Fatalf("first sorted endpoint should be the network: %q", args)
	}
	tail := args[len(args)-3:]
	if !reflect.DeepEqual(tail, []string{"app", "-c", "echo hi"}) {
		t.Fatalf("entrypoint rest + cmd must follow the image, got %q", tail)
	}
}

func TestConmanLogURIEncodesDirectory(t *testing.T) {
	got := binaryLogURI("/var/lib/conman-agent/bin/conman-agent", "/var/lib/conman-agent/logs")
	want := "binary:///var/lib/conman-agent/bin/conman-agent?log-driver=%2Fvar%2Flib%2Fconman-agent%2Flogs"
	if got != want {
		t.Fatalf("binaryLogURI = %s", got)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
