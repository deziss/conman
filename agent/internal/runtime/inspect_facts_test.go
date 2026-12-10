package runtime

import (
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
)

func TestFactsFromInspectMapsStateAndHealth(t *testing.T) {
	c := types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			RestartCount: 3,
			State: &types.ContainerState{
				StartedAt:  "2026-01-02T03:04:05.123456789Z",
				FinishedAt: "2026-01-02T04:00:00Z",
				ExitCode:   137,
				OOMKilled:  true,
				Health:     &types.Health{Status: "unhealthy"},
			},
			HostConfig: &container.HostConfig{},
		},
		Config: &container.Config{},
	}
	f := FactsFromInspect(c)
	if f.RestartCount != 3 || f.ExitCode != 137 || !f.OOMKilled || f.Health != "unhealthy" {
		t.Fatalf("facts = %+v", f)
	}
	if f.StartedAt == 0 || f.FinishedAt <= f.StartedAt {
		t.Fatalf("timestamps = %d %d", f.StartedAt, f.FinishedAt)
	}
	if f.GPURequested {
		t.Fatal("no GPU requested")
	}
}

func TestFactsFromInspectZeroTimeIsUnknown(t *testing.T) {
	c := types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			State:      &types.ContainerState{StartedAt: "0001-01-01T00:00:00Z", FinishedAt: ""},
			HostConfig: &container.HostConfig{},
		},
		Config: &container.Config{},
	}
	f := FactsFromInspect(c)
	if f.StartedAt != 0 || f.FinishedAt != 0 || f.Health != "" {
		t.Fatalf("facts = %+v", f)
	}
}

func TestRequestsNVIDIA(t *testing.T) {
	gpuReq := func(hc container.HostConfig, env ...string) types.ContainerJSON {
		return types.ContainerJSON{
			ContainerJSONBase: &types.ContainerJSONBase{State: &types.ContainerState{}, HostConfig: &hc},
			Config:            &container.Config{Env: env},
		}
	}
	cases := map[string]struct {
		c    types.ContainerJSON
		want bool
	}{
		"--gpus all":        {gpuReq(container.HostConfig{Resources: container.Resources{DeviceRequests: []container.DeviceRequest{{Count: -1, Capabilities: [][]string{{"gpu"}}}}}}), true},
		"driver nvidia":     {gpuReq(container.HostConfig{Resources: container.Resources{DeviceRequests: []container.DeviceRequest{{Driver: "nvidia"}}}}), true},
		"nvidia runtime":    {gpuReq(container.HostConfig{Runtime: "nvidia"}), true},
		"env visible":       {gpuReq(container.HostConfig{}, "NVIDIA_VISIBLE_DEVICES=0"), true},
		"env void":          {gpuReq(container.HostConfig{}, "NVIDIA_VISIBLE_DEVICES=void"), false},
		"plain container":   {gpuReq(container.HostConfig{}), false},
		"unrelated devices": {gpuReq(container.HostConfig{Resources: container.Resources{DeviceRequests: []container.DeviceRequest{{Capabilities: [][]string{{"utility"}}}}}}), false},
	}
	for name, tc := range cases {
		if got := requestsNVIDIA(tc.c); got != tc.want {
			t.Errorf("%s: got %v want %v", name, got, tc.want)
		}
	}
}

func TestForwardedDockerEventTypes(t *testing.T) {
	for _, typ := range []string{"container", "image", "volume", "network", "builder"} {
		if !forwardedDockerEventType(typ) {
			t.Errorf("%s should be forwarded", typ)
		}
	}
	for _, typ := range []string{"plugin", "daemon", "node", ""} {
		if forwardedDockerEventType(typ) {
			t.Errorf("%s should not be forwarded", typ)
		}
	}
}
