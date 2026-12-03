package config

import "testing"

func TestIsStrongAgentToken(t *testing.T) {
	tests := []struct {
		name  string
		token string
		want  bool
	}{
		{name: "empty", token: "", want: false},
		{name: "short", token: "agent-token", want: false},
		{name: "long", token: "0123456789abcdef0123456789abcdef", want: true},
		{name: "newline", token: "0123456789abcdef0123456789abcde\n", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsStrongAgentToken(tt.token); got != tt.want {
				t.Fatalf("IsStrongAgentToken() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsStrongInitialAdminPassword(t *testing.T) {
	tests := []struct {
		name     string
		password string
		want     bool
	}{
		{name: "empty", password: "", want: false},
		{name: "short", password: "Ab1!short", want: false},
		{name: "single class", password: "abcdefghijklmnop", want: false},
		{name: "strong", password: "P@ssphrase-2026-admin", want: true},
		{name: "bcrypt length exceeded", password: "A1!a" + string(make([]byte, 72)), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsStrongInitialAdminPassword(tt.password); got != tt.want {
				t.Fatalf("IsStrongInitialAdminPassword() = %v, want %v", got, tt.want)
			}
		})
	}
}
