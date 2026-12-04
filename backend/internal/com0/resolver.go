package com0

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"conman-backend/internal/config"
	"conman-backend/internal/service"
)

// DefaultTimeout is the per-request budget for a notification send. Alert
// evaluation is on a timer, so a hung provider must not stall the loop.
const DefaultTimeout = 10 * time.Second

// ErrNotConfigured means com0 has not been set up on this instance. Callers
// treat it as "feature unavailable" rather than a send failure.
var ErrNotConfigured = errors.New("com0 is not configured: set COM0_API_KEY (and optionally COM0_API_URL)")

// ChannelConfig is the JSON stored in an AlertChannel of type "com0".
type ChannelConfig struct {
	Endpoint string `json:"endpoint,omitempty"`
	APIKey   string `json:"api_key,omitempty"`
	Channel  string `json:"channel"`
	To       string `json:"to"`
}

// Validate reports the configuration problems a user can actually fix, with
// messages safe to show in the UI.
func (c ChannelConfig) Validate() error {
	if strings.TrimSpace(c.To) == "" {
		return errors.New("com0: recipient is required")
	}
	if !IsValidChannel(c.Channel) {
		return fmt.Errorf("com0: channel %q is not supported; use one of %s", c.Channel, channelList())
	}
	return nil
}

func channelList() string {
	parts := make([]string, 0, len(ValidChannels))
	for _, c := range ValidChannels {
		parts = append(parts, string(c))
	}
	return strings.Join(parts, ", ")
}

// GlobalConfigured reports whether a deployment-level com0 key exists.
func GlobalConfigured() bool {
	return config.AppConfig != nil && strings.TrimSpace(config.AppConfig.Com0APIKey) != ""
}

// GlobalEndpoint returns the configured com0 base URL, defaulting to the
// hosted service. An empty COM0_API_URL is treated as the default rather than
// as "disabled", because an empty string here previously produced a client that
// dialled `http://localhost:3000` — a developer laptop's port that happens to
// be com0's own dev port, so a misconfigured production install quietly sent
// customer alerts into nothing.
func GlobalEndpoint() string {
	if config.AppConfig != nil && strings.TrimSpace(config.AppConfig.Com0URL) != "" {
		return strings.TrimSpace(config.AppConfig.Com0URL)
	}
	return BaseURL
}

// ClientFor builds the client used to deliver on a specific alert channel.
//
// Per-channel API keys are supported so a team can point one alert rule at a
// different com0 project, but a per-channel endpoint may only retarget the
// *host* of the configured com0 service. Without that restriction any user who
// can edit an alert channel could send the deployment's bearer token to a host
// they control.
func ClientFor(cfg ChannelConfig) (*Client, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		if !GlobalConfigured() {
			return nil, ErrNotConfigured
		}
		apiKey = strings.TrimSpace(config.AppConfig.Com0APIKey)
	}

	endpoint, err := ResolveEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}

	return NewClient(endpoint, apiKey, service.NewOutboundHTTPClient(DefaultTimeout))
}

// ResolveEndpoint decides which com0 base URL to use, enforcing the host
// restriction described on ClientFor.
func ResolveEndpoint(override string) (string, error) {
	base := GlobalEndpoint()
	override = strings.TrimSpace(override)
	if override == "" {
		return base, nil
	}

	baseURL, err := parse(base)
	if err != nil {
		return "", err
	}
	overrideURL, err := parse(override)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(baseURL.Hostname(), overrideURL.Hostname()) {
		return "", fmt.Errorf("com0: channel endpoint host %q is not the configured com0 host %q; set COM0_API_URL to change it", overrideURL.Hostname(), baseURL.Hostname())
	}
	if overrideURL.Scheme != baseURL.Scheme {
		return "", fmt.Errorf("com0: channel endpoint scheme %q must match COM0_API_URL scheme %q", overrideURL.Scheme, baseURL.Scheme)
	}
	return strings.TrimRight(override, "/"), nil
}

func parse(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil {
		return nil, fmt.Errorf("com0: invalid URL %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("com0: unsupported URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("com0: URL %q has no host", raw)
	}
	return u, nil
}

// HTTPClient exposes the SSRF-guarded transport used for com0 calls, for tests
// and the webhook receiver.
func HTTPClient() *http.Client {
	return service.NewOutboundHTTPClient(DefaultTimeout)
}
