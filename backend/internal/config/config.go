package config

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/viper"
)

type Config struct {
	Port                   string   `mapstructure:"PORT"`
	DatabaseURL            string   `mapstructure:"DATABASE_URL"`
	DatabaseDriver         string   `mapstructure:"DATABASE_DRIVER"` // "sqlite" (default) or "postgres"
	DatabaseDSN            string   `mapstructure:"DATABASE_DSN"`    // PostgreSQL connection string
	SecretKey              string   `mapstructure:"SECRET_KEY"`
	CorsOrigins            []string `mapstructure:"CORS_ORIGINS"`
	DockerHost             string   `mapstructure:"DOCKER_HOST"`
	MasterAPIKey           string   `mapstructure:"MASTER_API_KEY"`
	AdminEmail             string   `mapstructure:"ADMIN_EMAIL"`
	AdminPassword          string   `mapstructure:"ADMIN_PASSWORD"`
	StaticDir              string   `mapstructure:"STATIC_DIR"` // Path to frontend build
	AgentToken             string   `mapstructure:"AGENT_TOKEN"`
	AgentScrapeAllowlist   string   `mapstructure:"AGENT_SCRAPE_ALLOWLIST"`
	AgentAllowInsecureHTTP bool     `mapstructure:"AGENT_ALLOW_INSECURE_HTTP"`
	LicenseKey             string   `mapstructure:"LICENSE_KEY"`      // License key (empty = Community tier)
	LicenciaURL            string   `mapstructure:"LICENCIA_URL"`     // Licencia licensing server URL
	LicenciaAPIKey         string   `mapstructure:"LICENCIA_API_KEY"` // Licencia API key with license:validate scope
	LicenciaTenantSlug     string   `mapstructure:"LICENCIA_TENANT_SLUG"`
	LicenciaRequireSigned  bool     `mapstructure:"LICENCIA_REQUIRE_SIGNED_RESPONSE"`
	Com0URL                string   `mapstructure:"COM0_API_URL"`
	Com0APIKey             string   `mapstructure:"COM0_API_KEY"`
	Com0WebhookSecret      string   `mapstructure:"COM0_WEBHOOK_SECRET"`
	MetricsPublic          bool     `mapstructure:"METRICS_PUBLIC"` // Serve /metrics without auth (default false)
	TrivyOffline           bool     `mapstructure:"CONMAN_TRIVY_OFFLINE"`
	EventsRetention        string   `mapstructure:"EVENTS_RETENTION"` // runtime event history, e.g. 7d (default)
	// Consolidated logs (log_aggregation). Parsed by LogFanoutSettings so a bad
	// value stops the server at boot instead of silently using a default.
	LogFanoutBufferLines int    `mapstructure:"LOG_FANOUT_BUFFER_LINES"`
	LogFanoutIdleTTL     string `mapstructure:"LOG_FANOUT_IDLE_TTL"`
	LogFanoutMaxHubs     int    `mapstructure:"LOG_FANOUT_MAX_HUBS"`
	// Agent history (see internal/tsdb). MetricsBackend is "sql" (default) or
	// "clickhouse" (DSN in MetricsDatabaseDSN). MetricsDatabaseDSN, when set, puts history on
	// a separate PostgreSQL/TimescaleDB server. Retention values use "7d" style.
	MetricsBackend      string `mapstructure:"METRICS_BACKEND"`
	MetricsDatabaseDSN  string `mapstructure:"METRICS_DATABASE_DSN"`
	MetricsRetentionRaw string `mapstructure:"METRICS_RETENTION_RAW"`
	MetricsRetention5m  string `mapstructure:"METRICS_RETENTION_5M"`
	MetricsRetention1h  string `mapstructure:"METRICS_RETENTION_1H"`
	// MCP over HTTP (POST /mcp, see internal/mcp). Off by default: without
	// MCPEnabled the route is not registered at all. MCPAllowWrites adds the
	// start/stop/restart tools; without it they are not listed.
	MCPEnabled     bool `mapstructure:"MCP_ENABLED"`
	MCPAllowWrites bool `mapstructure:"MCP_ALLOW_WRITES"`
}

var AppConfig *Config

func LoadConfig() {
	viper.SetDefault("PORT", "8000")
	viper.SetDefault("DATABASE_URL", "app.db")                                                                             // Default to sqlite file
	viper.SetDefault("DATABASE_DRIVER", "sqlite")                                                                          // "sqlite" or "postgres"
	viper.SetDefault("DATABASE_DSN", "host=localhost port=5432 user=conman password=conman dbname=conman sslmode=disable") // PostgreSQL DSN
	viper.SetDefault("SECRET_KEY", "your-secret-key-here")
	viper.SetDefault("CORS_ORIGINS", []string{"http://localhost:5173"})
	viper.SetDefault("DOCKER_HOST", "unix:///var/run/docker.sock")
	viper.SetDefault("MASTER_API_KEY", "conman-master-secret-key")
	viper.SetDefault("ADMIN_EMAIL", "admin@example.com")
	// A default entry is what makes viper aware of a key: AutomaticEnv only
	// feeds values into Unmarshal for keys viper already knows (see spf13/viper
	// #1189). Without this line ADMIN_PASSWORD is silently dropped from the
	// unmarshalled config, so no fresh install can bootstrap its administrator.
	// The default itself stays empty — there is no default password any more.
	viper.SetDefault("ADMIN_PASSWORD", "")
	viper.SetDefault("STATIC_DIR", "") // Empty means static serving disabled
	viper.SetDefault("AGENT_TOKEN", "")
	viper.SetDefault("AGENT_SCRAPE_ALLOWLIST", "")
	viper.SetDefault("AGENT_ALLOW_INSECURE_HTTP", false)
	viper.SetDefault("EVENTS_RETENTION", "7d") // see events.ParseRetention
	viper.SetDefault("LOG_FANOUT_BUFFER_LINES", 5000)
	viper.SetDefault("LOG_FANOUT_IDLE_TTL", "5m")
	viper.SetDefault("LOG_FANOUT_MAX_HUBS", 50)
	viper.SetDefault("LICENSE_KEY", "")      // Empty means Community/Free tier
	viper.SetDefault("LICENCIA_URL", "")     // Licencia server URL (empty = offline mode)
	viper.SetDefault("LICENCIA_API_KEY", "") // Licencia API key with license:validate scope
	// The tenant slug identifies whose signing keys authenticate Licencia's
	// responses. "deziss" owns the conman product; it is not derivable from
	// the product slug, so it has to be configured.
	viper.SetDefault("LICENCIA_TENANT_SLUG", "deziss")
	// Default true: an unsigned `{"valid":true}` is exactly what a
	// man-in-the-middle would send, so verification is opt-out, not opt-in.
	viper.SetDefault("LICENCIA_REQUIRE_SIGNED_RESPONSE", true)
	// com0 is the notification gateway. Empty COM0_API_URL disables the com0
	// alert channel entirely rather than silently dialling a developer laptop.
	viper.SetDefault("COM0_API_URL", "https://com0.deziss.com")
	viper.SetDefault("COM0_API_KEY", "")
	// The secret com0 signs deliveries with. Empty means the receiver endpoint
	// is not mounted, which is the safe default: an unauthenticated webhook
	// sink would let anyone mark alerts as delivered.
	viper.SetDefault("COM0_WEBHOOK_SECRET", "")
	viper.SetDefault("METRICS_PUBLIC", false)
	viper.SetDefault("METRICS_BACKEND", "sql")
	viper.SetDefault("METRICS_DATABASE_DSN", "")
	viper.SetDefault("METRICS_RETENTION_RAW", "7d")
	viper.SetDefault("METRICS_RETENTION_5M", "90d")
	viper.SetDefault("METRICS_RETENTION_1H", "400d")
	// MCP is opt-in: an operator must switch the endpoint on, and writes need a
	// second, explicit switch. Both default to false.
	viper.SetDefault("MCP_ENABLED", false)
	viper.SetDefault("MCP_ALLOW_WRITES", false)
	// Offline scanning: when true, Trivy reads only the vulnerability database
	// already in its cache volume and never tries to download one. On a host
	// with no egress the default (false) makes every scan burn the full timeout
	// failing to fetch a database. Sync the database beforehand (see
	// docs/SECURITY.md "Scanning without a network").
	viper.SetDefault("CONMAN_TRIVY_OFFLINE", false)

	viper.AutomaticEnv()

	config := &Config{}
	if err := viper.Unmarshal(config); err != nil {
		log.Fatal("Error loading config:", err)
	}
	AppConfig = config

	// Agent endpoints fail closed unless a sufficiently long shared secret is
	// configured. Never include secret values in startup logs.
	if !IsStrongAgentToken(config.AgentToken) {
		log.Println("WARNING: AGENT_TOKEN is unset or too short; agent registration and proxying are disabled.")
	}

	// Known-insecure placeholder values shipped in this repo's own compose files
	// and Go defaults. Booting with any of these grants trivial admin bypass
	// (MASTER_API_KEY) or forgeable JWTs (SECRET_KEY), so refuse to start
	// rather than only warn.
	insecureSecretKeys := map[string]bool{
		"your-secret-key-here":                 true, // config.go default
		"your-secret-key-change-in-production": true, // docker-compose.simple.yml / .scaled.yml default
		"change-me-in-production":              true, // packaging/server.env default
		"":                                     true,
	}
	insecureMasterKeys := map[string]bool{
		"conman-master-secret-key": true, // config.go default
		"change-me-in-production":  true, // packaging/server.env default
		"":                         true,
	}

	if insecureSecretKeys[config.SecretKey] {
		log.Fatal("FATAL: SECRET_KEY is unset or a known placeholder value. Set it to a random secret " +
			"(e.g. `openssl rand -hex 32`) before starting the server — refusing to boot with a forgeable JWT signing key.")
	}
	if insecureMasterKeys[config.MasterAPIKey] {
		log.Fatal("FATAL: MASTER_API_KEY is unset or the default placeholder value. Set it to a random secret " +
			"(e.g. `openssl rand -hex 32`) before starting the server — refusing to boot with a known admin bypass key.")
	}
}

// IsStrongAgentToken reports whether a configured agent PSK meets the minimum
// length required before agent registration or proxying is enabled.
func IsStrongAgentToken(token string) bool {
	return len(token) >= 32 && !strings.ContainsAny(token, "\r\n")
}

// IsStrongInitialAdminPassword applies the bootstrap-only password policy.
// The password is not required once an administrator already exists.
func IsStrongInitialAdminPassword(password string) bool {
	if utf8.RuneCountInString(password) < 16 || len(password) > 72 {
		return false
	}

	var upper, lower, digit, symbol bool
	for _, r := range password {
		switch {
		case unicode.IsUpper(r):
			upper = true
		case unicode.IsLower(r):
			lower = true
		case unicode.IsDigit(r):
			digit = true
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			symbol = true
		}
	}

	classes := 0
	for _, present := range []bool{upper, lower, digit, symbol} {
		if present {
			classes++
		}
	}
	return classes >= 3
}

// LogFanoutSettings returns the consolidated-log hub limits. The buffer must be
// positive and bounded, the idle TTL a positive duration, and the hub cap
// positive; anything else is an error so the server refuses to start.
func (c *Config) LogFanoutSettings() (bufferLines int, idleTTL time.Duration, maxHubs int, err error) {
	if c.LogFanoutBufferLines <= 0 || c.LogFanoutBufferLines > 100000 {
		return 0, 0, 0, fmt.Errorf("LOG_FANOUT_BUFFER_LINES must be between 1 and 100000, got %d", c.LogFanoutBufferLines)
	}
	idleTTL, err = time.ParseDuration(c.LogFanoutIdleTTL)
	if err != nil || idleTTL <= 0 {
		return 0, 0, 0, fmt.Errorf("LOG_FANOUT_IDLE_TTL must be a positive Go duration such as 5m, got %q", c.LogFanoutIdleTTL)
	}
	if c.LogFanoutMaxHubs <= 0 || c.LogFanoutMaxHubs > 1000 {
		return 0, 0, 0, fmt.Errorf("LOG_FANOUT_MAX_HUBS must be between 1 and 1000, got %d", c.LogFanoutMaxHubs)
	}
	return c.LogFanoutBufferLines, idleTTL, c.LogFanoutMaxHubs, nil
}

// ParseRetention parses a retention such as "7d", "400d", "12h" or "90m".
// Days are accepted as a suffix because Go's time.ParseDuration stops at hours.
func ParseRetention(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if strings.HasSuffix(v, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(v, "d"))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid retention %q: want a positive number of days such as 7d", v)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid retention %q: want a duration such as 7d, 12h", v)
	}
	return d, nil
}
