package service

import (
	"strings"
	"testing"
)

func TestClassifyComposeStatus(t *testing.T) {
	tests := []struct {
		name       string
		states     []string
		wantStatus string
	}{
		{name: "no containers", wantStatus: "stopped"},
		{name: "all running", states: []string{"running", "running"}, wantStatus: "active"},
		{name: "mixed", states: []string{"running", "exited"}, wantStatus: "partial"},
		{name: "all exited", states: []string{"exited", "exited"}, wantStatus: "exited"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			containers := make([]ContainerInfo, len(tt.states))
			for i, state := range tt.states {
				containers[i].State = state
			}
			if got := ClassifyComposeStatus(containers); got != tt.wantStatus {
				t.Fatalf("ClassifyComposeStatus() = %q, want %q", got, tt.wantStatus)
			}
		})
	}
}

func TestParseComposeContainerOutput(t *testing.T) {
	for _, output := range []string{
		`[{"Name":"a","State":"running"},{"Name":"b","State":"exited"}]`,
		"{\"Name\":\"a\",\"State\":\"running\"}\n" +
			"{\"Name\":\"b\",\"State\":\"exited\"}\n",
	} {
		containers, err := parseComposeContainerOutput([]byte(strings.TrimSpace(output)))
		if err != nil {
			t.Fatalf("parseComposeContainerOutput() error = %v", err)
		}
		if got := ClassifyComposeStatus(containers); got != "partial" {
			t.Fatalf("classify parsed output = %q, want partial", got)
		}
	}
}
