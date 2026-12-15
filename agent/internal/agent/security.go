package agent

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// imageRefRe accepts the characters that legitimately appear in an image
// reference / ID. Mirrors the backend's service.ValidateImageRef rules so the
// agent refuses crafted refs before they reach docker/trivy argv.
var imageRefRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+\-]{0,511}$`)

// validateImageReference rejects empty refs, leading-dash values (option
// smuggling into docker/trivy argv) and anything outside the OCI charset.
func validateImageReference(ref string) error {
	if ref == "" {
		return fmt.Errorf("no image reference provided")
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("invalid image reference")
	}
	if !imageRefRe.MatchString(ref) {
		return fmt.Errorf("invalid image reference")
	}
	return nil
}

// psArgsRe allowlists only option-free ps operands: BSD-style keywords
// ("aux") and simple key=value filters ("name=nginx"). Any leading-dash flag
// ("-ef", "--format=...") is rejected so user input cannot select ps options;
// the handler supplies its own default flags when no ps_args is given.
var psArgsRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._:=%+-]{0,63}(?:=[A-Za-z0-9._:/*,%+-]{0,63})?$`)

// validatePsArgs reports whether raw is a safe single ps argument.
func validatePsArgs(raw string) bool {
	return raw != "" && psArgsRe.MatchString(raw)
}

// shellCandidates is the fixed allowlist of shells the agent may exec inside a
// container. Mirrors the backend behavior in internal/api/containers.go.
var shellCandidates = []string{"/bin/sh", "/bin/bash", "/bin/ash", "/usr/bin/sh", "/usr/bin/bash", "sh", "bash"}

// validateShellArg reports whether a user-supplied shell parameter is one of
// the allowlisted shells (empty/"auto" mean "auto-detect" and are handled by
// the caller).
func validateShellArg(shell string) bool {
	if shell == "" || shell == "auto" {
		return true
	}
	for _, s := range shellCandidates {
		if s == shell {
			return true
		}
	}
	return false
}

var knownDefaultServerTokens = map[string]struct{}{
	"change-me":                   {},
	"change-me-in-production":     {},
	"changeme":                    {},
	"conman-agent-psk":            {},
	"conman-dev-token":            {},
	"conman":                      {},
	"default":                     {},
	"password":                    {},
	"secret":                      {},
	"your-agent-token":            {},
	"your-agent-psk":              {},
	"your-token":                  {},
	"your-secret-psk":             {},
	"your-secret-key-here":        {},
	"replace-me":                  {},
	"replace-with-a-secure-token": {},
}

func (cfg *Config) Validate() error {
	if cfg == nil {
		return fmt.Errorf("agent configuration is required")
	}

	apiEnabled := cfg.ScrapeEnabled && (cfg.Mode == ModeScrape || cfg.Mode == ModeHybrid)
	if apiEnabled && (strings.TrimSpace(cfg.ServerToken) == "" ||
		cfg.ServerToken != strings.TrimSpace(cfg.ServerToken) ||
		isKnownDefaultServerToken(cfg.ServerToken)) {
		return fmt.Errorf("CONMAN_SERVER_TOKEN must be set to a non-default secret when scrape/API management is enabled")
	}

	if apiEnabled {
		for _, origin := range cfg.TrustedOrigins {
			if _, ok := normalizeConfiguredOrigin(origin); !ok {
				return fmt.Errorf("AGENT_TRUSTED_ORIGINS contains an invalid origin %q; use comma-separated http(s)://host[:port] origins without paths", origin)
			}
		}
		if err := validateScrapeListener(cfg.ScrapeBindAddress, cfg.TLSCert, cfg.TLSKey, cfg.ScrapeAllowInsecurePlaintext); err != nil {
			return err
		}
	}

	pushEnabled := cfg.PushEnabled && (cfg.Mode == ModePush || cfg.Mode == ModeHybrid)
	if pushEnabled {
		if err := validateServerTransport(cfg.ServerURL, cfg.AllowInsecureTransport); err != nil {
			return err
		}
	}

	return nil
}

func isKnownDefaultServerToken(token string) bool {
	_, ok := knownDefaultServerTokens[strings.ToLower(strings.TrimSpace(token))]
	return ok
}

func agentAPIAuth(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAgentProtectedPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if !requestHasAgentToken(r, token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isAgentAPIPath(path string) bool {
	return path == "/api" || strings.HasPrefix(path, "/api/")
}

func isAgentProtectedPath(path string) bool {
	return isAgentAPIPath(path) || path == "/prom/metrics"
}

func requestHasAgentToken(r *http.Request, token string) bool {
	if token == "" {
		return false
	}

	provided := 0
	for _, value := range r.Header.Values("X-Agent-Token") {
		provided++
		if !secureTokenEqual(strings.TrimSpace(value), token) {
			return false
		}
	}
	for _, value := range r.Header.Values("Authorization") {
		provided++
		fields := strings.Fields(value)
		if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") || !secureTokenEqual(fields[1], token) {
			return false
		}
	}
	return provided > 0
}

func secureTokenEqual(provided, expected string) bool {
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func websocketOriginAllowed(r *http.Request, trustedOrigins []string) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		// Non-browser clients are still authenticated by agentAPIAuth.
		return true
	}
	if len(origins) != 1 {
		return false
	}
	originHeader := origins[0]
	origin, ok := normalizeConfiguredOrigin(originHeader)
	if !ok {
		return false
	}

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	requestOrigin, ok := normalizeOrigin(scheme, r.Host)
	if ok && origin == requestOrigin {
		return true
	}
	for _, trustedOrigin := range trustedOrigins {
		trusted, ok := normalizeConfiguredOrigin(trustedOrigin)
		if ok && trusted == origin {
			return true
		}
	}
	return false
}

func normalizeConfiguredOrigin(raw string) (string, bool) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil ||
		parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" {
		return "", false
	}
	return normalizeOrigin(parsed.Scheme, parsed.Host)
}

func normalizeOrigin(scheme, authority string) (string, bool) {
	scheme = strings.ToLower(scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}

	parsed, err := url.Parse("//" + authority)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Path != "" {
		return "", false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "" {
		return "", false
	}
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	}

	port := parsed.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return scheme + "://" + net.JoinHostPort(host, port), true
}

func validateServerTransport(serverURL string, allowInsecure bool) error {
	parsed, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" {
		return fmt.Errorf("CONMAN_SERVER_URL must be an absolute http(s) URL with a host and no credentials")
	}
	host := parsed.Hostname()
	if host == "" || strings.Contains(host, "%") || isMetadataHost(host) {
		return fmt.Errorf("CONMAN_SERVER_URL must not target an invalid or metadata-service host")
	}

	switch strings.ToLower(parsed.Scheme) {
	case "https":
		if ip := net.ParseIP(host); ip != nil && !isSafeHTTPSAddress(ip) {
			return fmt.Errorf("CONMAN_SERVER_URL must not target an unsafe or metadata-service address")
		}
		return nil
	case "http":
		if ip := net.ParseIP(host); ip != nil {
			if isMetadataIP(ip) {
				return fmt.Errorf("CONMAN_SERVER_URL must not target a metadata-service address")
			}
			if ip.IsLoopback() {
				return nil
			}
			if allowInsecure {
				if isAllowedInsecureHTTPAddress(ip) {
					return nil
				}
				return fmt.Errorf("plain HTTP server address %q is not private/local or is otherwise unsafe", host)
			}
		}
		if isLoopbackHost(host) {
			return nil
		}
		if allowInsecure {
			// DNS names are checked against every resolved A/AAAA record immediately
			// before dialing; suffixes are never trusted as evidence of locality.
			return nil
		}
		return fmt.Errorf("CONMAN_SERVER_URL=%q sends CONMAN_SERVER_TOKEN over plain HTTP; use HTTPS, or set CONMAN_ALLOW_INSECURE_TRANSPORT=true only for private/local development", serverURL)
	default:
		return fmt.Errorf("CONMAN_SERVER_URL must use http or https")
	}
}

func isLoopbackHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && normalizeIP(ip).IsLoopback()
}

type serverIPLookup func(context.Context, string) ([]net.IPAddr, error)
type serverDialContextFunc func(context.Context, string, string) (net.Conn, error)

type serverAddressPins struct {
	mu        sync.Mutex
	addresses map[string]net.IPAddr
}

func newServerAddressPins() *serverAddressPins {
	return &serverAddressPins{addresses: make(map[string]net.IPAddr)}
}

func (p *serverAddressPins) selectAddress(host, port string, addresses []net.IPAddr) (net.IPAddr, error) {
	if p == nil {
		return net.IPAddr{}, fmt.Errorf("server address pin state is unavailable")
	}
	key := net.JoinHostPort(canonicalServerHost(host), port)

	p.mu.Lock()
	defer p.mu.Unlock()

	pinned, exists := p.addresses[key]
	if !exists {
		if len(addresses) == 0 {
			return net.IPAddr{}, fmt.Errorf("configured server host resolved to no addresses")
		}
		pinned = cloneIPAddr(addresses[0])
		p.addresses[key] = pinned
		return cloneIPAddr(pinned), nil
	}

	for _, address := range addresses {
		if sameIPAddr(pinned, address) {
			return cloneIPAddr(pinned), nil
		}
	}
	return net.IPAddr{}, fmt.Errorf("configured server DNS no longer includes its process-pinned address")
}

func cloneIPAddr(address net.IPAddr) net.IPAddr {
	ip := normalizeIP(address.IP)
	return net.IPAddr{
		IP:   append(net.IP(nil), ip...),
		Zone: address.Zone,
	}
}

func sameIPAddr(left, right net.IPAddr) bool {
	return normalizeIP(left.IP).Equal(normalizeIP(right.IP)) && left.Zone == right.Zone
}

func resolveServerAddresses(
	ctx context.Context,
	host string,
	scheme string,
	allowInsecure bool,
	lookup serverIPLookup,
) ([]net.IPAddr, error) {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if isMetadataHost(host) {
		return nil, fmt.Errorf("configured server host is a metadata-service endpoint")
	}

	var addresses []net.IPAddr
	if ip := net.ParseIP(host); ip != nil {
		addresses = []net.IPAddr{{IP: ip}}
	} else {
		if lookup == nil {
			lookup = lookupAllIPAddrs
		}
		var err error
		addresses, err = lookup(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("could not resolve configured server host: %w", err)
		}
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("configured server host resolved to no addresses")
	}

	for _, address := range addresses {
		ip := normalizeIP(address.IP)
		if ip == nil || isMetadataIP(ip) {
			return nil, fmt.Errorf("configured server host resolved to an unsafe or metadata-service address")
		}
		switch strings.ToLower(scheme) {
		case "http":
			if allowInsecure {
				if !isAllowedInsecureHTTPAddress(ip) {
					return nil, fmt.Errorf("plain HTTP server host resolved to a public or unsafe address")
				}
			} else if !ip.IsLoopback() {
				return nil, fmt.Errorf("plain HTTP server host resolved outside loopback")
			}
		case "https":
			if !isSafeHTTPSAddress(ip) {
				return nil, fmt.Errorf("HTTPS server host resolved to an unsafe or metadata-service address")
			}
		default:
			return nil, fmt.Errorf("configured server URL must use http or https")
		}
	}
	return addresses, nil
}

// lookupIPAddr is the resolver lookupAllIPAddrs asks. A variable so a test can
// hand it a resolver that answers one family only, which is what every name in
// /etc/hosts does - the shape that broke this function in production.
var lookupIPAddr = net.DefaultResolver.LookupIPAddr

// lookupAllIPAddrs resolves a server host to every address it has, both
// families.
//
// It deliberately asks for both families in ONE query rather than looping
// LookupIP over "ip4" and "ip6". A per-family lookup reports "no records of this
// family" as *net.DNSError with IsNotFound only for DNS answers; for a name that
// resolved from /etc/hosts (or any source with no address of that family) Go
// returns *net.AddrError "no suitable address found" instead. Treating any error
// that is not IsNotFound as fatal therefore threw away a perfectly good IPv4
// answer whenever the host had no IPv6 address - which is every container name
// on a bridge network, so an agent on its own compose network could never resolve
// its server while curl inside the same container resolved it fine.
func lookupAllIPAddrs(ctx context.Context, host string) ([]net.IPAddr, error) {
	resolved, err := lookupIPAddr(ctx, host)
	if err != nil {
		// A name that simply does not exist is not a transport failure: report it
		// as "no addresses" and let the caller's existing check word it.
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return nil, nil
		}
		return nil, err
	}

	addresses := make([]net.IPAddr, 0, len(resolved))
	for _, ipAddr := range resolved {
		addresses = append(addresses, net.IPAddr{IP: ipAddr.IP, Zone: ipAddr.Zone})
	}
	return addresses, nil
}

func isAllowedInsecureHTTPAddress(ip net.IP) bool {
	ip = normalizeIP(ip)
	return ip != nil &&
		!isMetadataIP(ip) &&
		!ip.IsUnspecified() &&
		!ip.IsMulticast() &&
		(ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast())
}

func isSafeHTTPSAddress(ip net.IP) bool {
	ip = normalizeIP(ip)
	return ip != nil &&
		!isMetadataIP(ip) &&
		!ip.IsUnspecified() &&
		!ip.IsMulticast() &&
		!ip.IsLinkLocalUnicast() &&
		(ip.IsGlobalUnicast() || ip.IsLoopback())
}

func isMetadataHost(host string) bool {
	switch strings.TrimSuffix(strings.ToLower(host), ".") {
	case "metadata", "metadata.google.internal", "metadata.azure.internal",
		"metadata.aws.internal", "instance-data.ec2.internal":
		return true
	default:
		return false
	}
}

func isMetadataIP(ip net.IP) bool {
	ip = normalizeIP(ip)
	if ip == nil {
		return false
	}
	switch ip.String() {
	case "169.254.169.254", // AWS, Azure, GCP and Oracle instance metadata
		"169.254.170.2",   // AWS ECS task credentials
		"169.254.0.23",    // Tencent Cloud metadata
		"100.100.100.200", // Alibaba Cloud metadata
		"fd00:ec2::254",   // AWS IPv6 instance metadata
		"fd20:ce::254",    // Google Cloud IPv6 metadata
		"fe80::a9fe:a9fe", // Link-local encoding of 169.254.169.254
		"fe80::a9fe:aa02": // Link-local encoding of 169.254.170.2
		return true
	default:
		return false
	}
}

func pinnedServerDialContext(
	serverURL string,
	allowInsecure bool,
	lookup serverIPLookup,
	dial serverDialContextFunc,
	pins *serverAddressPins,
) func(context.Context, string, string) (net.Conn, error) {
	target, parseErr := url.Parse(strings.TrimSpace(serverURL))
	targetHost := ""
	targetPort := ""
	if parseErr == nil && target != nil {
		targetHost = target.Hostname()
		targetPort = target.Port()
		if targetPort == "" {
			switch strings.ToLower(target.Scheme) {
			case "http":
				targetPort = "80"
			case "https":
				targetPort = "443"
			}
		}
	}
	if lookup == nil {
		lookup = lookupAllIPAddrs
	}
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}

	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if parseErr != nil || target == nil || target.Host == "" || targetHost == "" || targetPort == "" {
			return nil, fmt.Errorf("invalid configured Conman server URL")
		}
		requestHost, requestPort, err := net.SplitHostPort(address)
		if err != nil || canonicalServerHost(requestHost) != canonicalServerHost(targetHost) || requestPort != targetPort {
			return nil, fmt.Errorf("outbound dial does not match configured Conman server")
		}

		addresses, err := resolveServerAddresses(ctx, targetHost, target.Scheme, allowInsecure, lookup)
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(target.Scheme, "http") && allowInsecure {
			pinned, err := pins.selectAddress(targetHost, targetPort, addresses)
			if err != nil {
				return nil, err
			}
			addresses = []net.IPAddr{pinned}
		}
		var lastErr error
		for _, resolved := range addresses {
			dialHost := resolved.IP.String()
			if resolved.Zone != "" {
				dialHost += "%" + resolved.Zone
			}
			conn, err := dial(ctx, network, net.JoinHostPort(dialHost, targetPort))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = errors.New("no validated server addresses")
		}
		return nil, fmt.Errorf("could not connect to configured Conman server: %w", lastErr)
	}
}

func canonicalServerHost(host string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if ip := net.ParseIP(host); ip != nil {
		return normalizeIP(ip).String()
	}
	return host
}

func serverHTTPClientWithResolver(
	timeout time.Duration,
	serverURL string,
	allowInsecure bool,
	lookup serverIPLookup,
	dial serverDialContextFunc,
) *http.Client {
	return serverHTTPClientWithResolverAndPins(
		timeout,
		serverURL,
		allowInsecure,
		lookup,
		dial,
		newServerAddressPins(),
	)
}

func serverHTTPClientWithResolverAndPins(
	timeout time.Duration,
	serverURL string,
	allowInsecure bool,
	lookup serverIPLookup,
	dial serverDialContextFunc,
	pins *serverAddressPins,
) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:       nil,
			DialContext: pinnedServerDialContext(serverURL, allowInsecure, lookup, dial, pins),
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			// Never forward the shared agent token through an HTTP redirect.
			return http.ErrUseLastResponse
		},
	}
}

func (a *Agent) serverHTTPClient(timeout time.Duration) *http.Client {
	a.serverPinsMu.Lock()
	if a.serverPins == nil {
		a.serverPins = newServerAddressPins()
	}
	pins := a.serverPins
	a.serverPinsMu.Unlock()

	dialer := &net.Dialer{}
	return serverHTTPClientWithResolverAndPins(
		timeout,
		a.cfg.ServerURL,
		a.cfg.AllowInsecureTransport,
		lookupAllIPAddrs,
		dialer.DialContext,
		pins,
	)
}

func validateScrapeListener(bindAddress, certFile, keyFile string, allowInsecure ...bool) error {
	if strings.TrimSpace(bindAddress) != bindAddress {
		return fmt.Errorf("SCRAPE_BIND_ADDRESS must not contain surrounding whitespace")
	}
	if (certFile == "") != (keyFile == "") {
		return fmt.Errorf("AGENT_TLS_CERT and AGENT_TLS_KEY must be configured together")
	}
	if certFile == "" {
		if !isLoopbackHost(bindAddress) {
			optIn := len(allowInsecure) > 0 && allowInsecure[0]
			if optIn {
				ip := net.ParseIP(bindAddress)
				if bindAddress == "0.0.0.0" || bindAddress == "::" ||
					(ip != nil && isAllowedInsecureHTTPAddress(ip) && !ip.IsLoopback()) {
					return nil
				}
			}
			return fmt.Errorf("scrape/API listener on non-loopback address %q requires AGENT_TLS_CERT and AGENT_TLS_KEY; set SCRAPE_BIND_ADDRESS=127.0.0.1 for loopback-only development", bindAddress)
		}
		return nil
	}
	if _, err := tls.LoadX509KeyPair(certFile, keyFile); err != nil {
		return fmt.Errorf("invalid scrape/API TLS certificate or key: %w", err)
	}
	return nil
}

func normalizeIP(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if ipv4 := ip.To4(); ipv4 != nil {
		return ipv4
	}
	return ip
}

// trivyScanArgs builds the `docker run` argv for one image scan.
//
// offline adds the flags that stop Trivy fetching its vulnerability database:
// it downloads one before the first scan, so on a host with no egress every
// scan fails after burning the whole timeout. In offline mode Trivy reads only
// the database already in conman-trivy-cache, seeded out of band
// (docs/SECURITY.md). The image reference stays last and the image itself is
// validated by the caller, so nothing here is built from user input.
func trivyScanArgs(trivyImage, imageRef string, offline bool) []string {
	args := []string{"run", "--rm",
		"-v", "/var/run/docker.sock:/var/run/docker.sock",
		"-v", "conman-trivy-cache:/root/.cache/",
		trivyImage,
		"image", "--format", "json", "--quiet",
	}
	if offline {
		args = append(args, "--offline-scan", "--skip-db-update", "--skip-java-db-update")
	}
	return append(args, imageRef)
}

func validateTrivyImageReference(imageRef string) error {
	imageRef = strings.TrimSpace(imageRef)
	const digestPrefix = "@sha256:"
	digestAt := strings.LastIndex(imageRef, digestPrefix)
	if digestAt <= 0 || strings.ContainsAny(imageRef, " \t\r\n") {
		return fmt.Errorf("CONMAN_TRIVY_IMAGE must be configured as an immutable image reference pinned with @sha256:<64-hex-digest>")
	}

	digest := imageRef[digestAt+len(digestPrefix):]
	decoded, err := hex.DecodeString(digest)
	if err != nil || len(decoded) != 32 || strings.Contains(imageRef[:digestAt], "@") {
		return fmt.Errorf("CONMAN_TRIVY_IMAGE must be configured as an immutable image reference pinned with @sha256:<64-hex-digest>")
	}
	return nil
}

// hostTrivyScanArgs are the arguments for the host trivy binary. The offline
// flags match trivyScanArgs: an air-gapped host reads only the local database.
func hostTrivyScanArgs(imageRef string, offline bool) []string {
	args := []string{"image", "--format", "json", "--quiet"}
	if offline {
		args = append(args, "--offline-scan", "--skip-db-update", "--skip-java-db-update")
	}
	return append(args, imageRef)
}
