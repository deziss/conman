# Conman Agent Security Configuration

The agent's scrape server exposes container and host management operations. If
scrape mode is active, startup requires `CONMAN_SERVER_TOKEN` to be set to a
non-default secret. The same value must be configured as the server's
`AGENT_TOKEN`; callers of every `/api/*` endpoint, `/prom/metrics`, and
WebSocket route must send it in `X-Agent-Token` (a `Bearer` authorization
header is also accepted). Keep the token secret and restrict network access to
the scrape port. The public `/health` endpoint returns only a basic liveness
status.

The scrape listener defaults to all interfaces, so it requires a valid TLS
certificate and key configured with `AGENT_TLS_CERT` and `AGENT_TLS_KEY`.
Startup validates that both files form a matching certificate/key pair, and
the listener serves HTTPS when configured. For local development without TLS,
set `SCRAPE_BIND_ADDRESS=127.0.0.1`. Private-network Compose deployments may
instead bind `0.0.0.0` or a private IP and set
`SCRAPE_ALLOW_INSECURE_PLAINTEXT=true` explicitly; public, unspecified, and
link-local listener targets remain fail-closed without a valid TLS pair.

WebSocket requests with an `Origin` must be same-origin unless their exact
origin is listed in the comma-separated `AGENT_TRUSTED_ORIGINS` setting, for
example `https://dashboard.example`. Requests without an `Origin` remain
available to authenticated non-browser clients; the token is always required.

The agent sends its shared token to `CONMAN_SERVER_URL`. HTTPS is required for
non-loopback hosts. Plain HTTP is allowed for loopback development addresses;
`CONMAN_ALLOW_INSECURE_TRANSPORT=true` additionally allows private/local
development hosts only when every resolved A/AAAA address is private,
loopback, or link-local and non-metadata. DNS suffixes such as `.local` and
`host.docker.internal` do not bypass address checks. For an opted-in HTTP
server, the first fully validated private/local address is pinned per hostname
and port for the lifetime of the agent. All registration/report clients share
that pin. Later DNS answers must still include the pinned address; a private
address change fails closed, regardless of record ordering. Public, mixed, and
metadata answers are rejected before the agent token is sent. Do not enable
this option in production.

Image scanning requires `CONMAN_TRIVY_IMAGE` to be an immutable image reference
pinned with `@sha256:` and a 64-character digest, such as
`aquasec/trivy:<version>@sha256:<digest>`. Obtain and verify the digest from an
authoritative Aqua Security source. Scanning returns a configuration error
instead of pulling a mutable tag when this setting is absent or unpinned.
