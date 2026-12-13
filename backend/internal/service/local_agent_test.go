package service

import "testing"

func TestLocalRegistrationAllowedOnlyForDockerAPIRuntimes(t *testing.T) {
	// Kiri implements the Docker Engine API, so the server's own Docker client
	// reaches it exactly as it reaches Docker.
	for _, runtime := range []string{"docker", "kiri"} {
		if ok, reason := localRegistrationAllowed(runtime); !ok || reason != "" {
			t.Fatalf("%s: allowed=%v reason=%q, want allowed with no reason", runtime, ok, reason)
		}
	}
	for _, runtime := range []string{"containerd", "podman"} {
		ok, reason := localRegistrationAllowed(runtime)
		if ok {
			t.Errorf("%s: allowed = true, want false (no server-side client for this runtime)", runtime)
		}
		if reason == "" {
			t.Errorf("%s: want a reason telling the user to run an agent", runtime)
		}
	}
}
