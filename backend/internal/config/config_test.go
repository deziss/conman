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

// LoadConfig must surface every Config field from the environment. viper only
// binds AutomaticEnv values during Unmarshal for keys it already knows about
// (via SetDefault/BindEnv), so a field without a default entry is silently
// dropped — which once made ADMIN_PASSWORD unreadable and bricked fresh-install
// administrator bootstrap (the server restart-looped demanding a password that
// *was* set). If you add a mapstructure key to Config, give it a SetDefault.
func TestLoadConfigReadsAdminPasswordFromEnv(t *testing.T) {
	t.Setenv("SECRET_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("MASTER_API_KEY", "fedcba9876543210fedcba9876543210")
	t.Setenv("ADMIN_PASSWORD", "P@ssphrase-2026-admin")

	LoadConfig()

	if AppConfig.AdminPassword != "P@ssphrase-2026-admin" {
		t.Fatalf("ADMIN_PASSWORD was not loaded from the environment: %q", AppConfig.AdminPassword)
	}
	if !IsStrongInitialAdminPassword(AppConfig.AdminPassword) {
		t.Fatalf("loaded ADMIN_PASSWORD failed the bootstrap policy")
	}
}
