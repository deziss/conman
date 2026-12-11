package service

import "testing"

func TestLocalRegistrationAllowedOnlyForDocker(t *testing.T) {
	if ok, reason := localRegistrationAllowed("docker"); !ok || reason != "" {
		t.Fatalf("docker: allowed=%v reason=%q, want allowed with no reason", ok, reason)
	}
	for _, runtime := range []string{"containerd", "podman"} {
		ok, reason := localRegistrationAllowed(runtime)
		if ok {
			t.Errorf("%s: allowed = true, want false (auto-registration is Docker-only)", runtime)
		}
		if reason == "" {
			t.Errorf("%s: want a reason telling the user to run an agent", runtime)
		}
	}
}
