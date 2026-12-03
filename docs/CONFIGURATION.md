# Configuration Reference

All configuration is done via environment variables. For systemd installations, edit the env files:
- Server: `/etc/conman/server.env`
- Agent: `/etc/conman-agent/agent.env`

For Docker Compose, set them in the `environment` section or a `.env` file.

---

## Server Configuration

| Variable | Default | Description |
|----------|---------|-------------|
| `PORT` | `8000` | HTTP server port |
| `DATABASE_DRIVER` | `sqlite` | Database driver: `sqlite` or `postgres` |
| `DATABASE_URL` | `app.db` | SQLite database file path |
| `DATABASE_DSN` | *(see below)* | PostgreSQL connection string |
| `SECRET_KEY` | *(none — required)* | JWT signing key. Server refuses to start if unset or a known placeholder (`your-secret-key-here`, `change-me-in-production`). Generate with `openssl rand -hex 32`. |
| `MASTER_API_KEY` | *(none — required)* | System admin API key (`X-Master-Key` header). Server refuses to start if unset or a known placeholder. Generate with `openssl rand -hex 32`. |
| `AGENT_TOKEN` | *(empty)* | Shared agent PSK. At least 32 characters; otherwise agent registration and proxying remain disabled. Set the same value as `CONMAN_SERVER_TOKEN` on agents. |
| `AGENT_SCRAPE_ALLOWLIST` | *(empty)* | Comma-separated exact agent hostnames/IPs or CIDRs permitted as scrape destinations. Unlisted hosts are rejected. |
| `AGENT_ALLOW_INSECURE_HTTP` | `false` | Explicit opt-in for private-network HTTP scrape targets only. Remote agents should use HTTPS with a valid certificate. |
| `METRICS_PUBLIC` | `false` | Serve `GET /metrics` without authentication. Left at `false`, `/metrics` answers only loopback callers or requests with a valid `X-Master-Key`; setting `true` exposes request rates, agent/container counts and host inventory to anyone who can reach the port. A startup warning is logged when enabled. |
| `ADMIN_EMAIL` | `admin@example.com` | Email for the first administrator when bootstrapping an empty database. |
| `ADMIN_PASSWORD` | *(empty)* | Required only when no administrator exists. Must be at least 16 characters, use at least 3 character classes, and fit bcrypt's 72-byte limit. It is never reapplied to existing accounts. |
| `CORS_ORIGINS` | `http://localhost:5173` | Comma-separated allowed CORS origins |
| `STATIC_DIR` | *(empty)* | Path to frontend build directory. Set to serve the web dashboard from the same binary. |
| `DOCKER_HOST` | `unix:///var/run/docker.sock` | Docker socket for local container management |
| `LICENSE_KEY` | *(empty)* | Licencia license key. Empty means the Community tier. |
| `LICENCIA_URL` | *(empty)* | Licencia licensing server URL. Empty disables activation traffic. |
| `LICENCIA_API_KEY` | *(empty)* | Licencia API key with the `license:validate` scope. A license-management write operation needs it, so a shipped default would let anyone with repository access mint activations. |

### PostgreSQL DSN Format

```
host=localhost port=5432 user=conman password=secret dbname=conman sslmode=disable
```

### Security Notes

- `SECRET_KEY` and `MASTER_API_KEY` have no usable default — the server calls `log.Fatal` at boot if either is unset or matches a known placeholder value. This is enforced regardless of how the server is started (compose, systemd package, bare binary).
- The systemd package's postinstall script generates random values for blank or legacy-placeholder `SECRET_KEY` and `MASTER_API_KEY` entries. Existing customized values are never overwritten. Set `AGENT_TOKEN` yourself before enabling agent connections.
- `docker-compose.simple.yml` and `docker-compose.scaled.yml` require `SECRET_KEY` and `MASTER_API_KEY`; the scaled example also requires `POSTGRES_PASSWORD`, `AGENT_TOKEN`, `AGENT_SCRAPE_ALLOWLIST`, and an explicit `AGENT_ALLOW_INSECURE_HTTP` choice. `ADMIN_PASSWORD` is empty by default and must be set for a new database; the backend rejects bootstrap without a strong password.
- `AGENT_TOKEN` must be a strong shared secret of at least 32 characters. If it is unset or too short, agent registration and proxying are disabled. The token is not logged.
- On a new database, startup requires a strong explicit `ADMIN_PASSWORD`. On an existing database with an administrator, an unset password is harmless and no administrator credentials or roles are overwritten. Change existing credentials through authenticated user management; startup environment variables are not a password-reset mechanism.
- Scrape URLs must use HTTP or HTTPS, contain no credentials, and match `AGENT_SCRAPE_ALLOWLIST`. Loopback, link-local, and cloud metadata destinations are rejected. DNS answers are validated and pinned at connection time.
- HTTPS scrape clients use normal certificate and hostname verification. Private-network HTTP additionally requires `AGENT_ALLOW_INSECURE_HTTP=true`; HTTP is still rejected if the target resolves to a public address. The simple Compose file explicitly enables this only for its local agent on the private Compose network.
- Ordinary environment and stack list/get responses omit stored tokens and `.env` content. Stack environment retrieval is a separate `GET /stacks/{id}/environment` operation requiring the `stacks_secrets:read` permission (admin by default). Alert-channel response config replaces secret-bearing fields with `<redacted>`; sending that marker back on update preserves the stored secret. `url`, `endpoint` and `auth` are deliberately in that list: Slack/Discord/Telegram webhook URLs and Com0 endpoints carry their bearer token inside the URL, so the URL *is* the credential. The Settings UI therefore shows a "hidden" placeholder instead of a webhook destination — that is intended, not a broken channel.
- `POST /auth/login` is rate limited per source IP (about one login every two seconds, burst 10); excess requests get `429` with `Retry-After: 30`. The limiter keys on the TCP source address and deliberately ignores `X-Forwarded-For`, because there is no trusted-proxy list — trusting the header would let an attacker pick a fresh bucket per request. Behind Kong, nginx, or any other proxy every login therefore shares one bucket; give the proxy its own source-based throttle, or forward real client addresses only once RealIP handling with a trusted-proxy allowlist exists.
- `GET /metrics` is authenticated unless `METRICS_PUBLIC=true`: loopback requests and requests carrying a valid `X-Master-Key` are served, everything else receives `403`. `GET /api/v1/health` stays public but only reports `healthy`/`degraded`/`unhealthy`; the per-subsystem `checks` detail requires loopback or `X-Master-Key`, since those strings used to echo raw driver and DSN error text.
- Access logs no longer record query strings, so JWTs passed as `?token=` on WebSocket handshakes cannot land in logs or a log aggregator.
- Alert webhook and Com0 egress goes through a client that refuses link-local, cloud-metadata, multicast and unspecified addresses and never follows redirects; image-registry lookups are restricted to public registry addresses, so neither feature can be pointed at the server's own network or an IMDS endpoint.
- Every agent `/api/*` route and `/prom/metrics` requires the agent token in `X-Agent-Token` (or a `Bearer` header). These endpoints were previously unauthenticated, so any upgrade of a reachable agent means its scrape port stops answering callers that do not present `CONMAN_SERVER_TOKEN`.
- Authorization is enforced per route group via Casbin, including `/stacks`, `/environments`, `/license`, `/alerts/*` and `/scanner/*`. A role needs an explicit `<object>:<action>` grant; `viewer` is read-only and has no `stacks_secrets` grant, so anything that read stack `.env` through the ordinary stack endpoints must call `GET /stacks/{id}/environment` with `stacks_secrets:read`.
- The audit trail (`GET /activities`, `GET /activities/stats`) needs the Enterprise `audit_logs` feature *and* the `activities:read` permission, which the bootstrap policy grants to `admin` only — `viewer`, `operator` and API-key callers get `403` even on an Enterprise license. The trail records logins with source IPs, API-key lifecycle and configuration changes, so it is not readable by the roles that used to see it. Grant `activities:read` to a role in the Casbin policy table to open it up.
- `AGENT_SCRAPE_ALLOWLIST` matches hostnames and IPs exactly; a CIDR entry authorizes *addresses*, never names. A hostname is permitted only if it appears verbatim, so a CIDR-only allowlist no longer admits every hostname at registration time (the resolved addresses are still checked against the prefix when the server dials them).
- `docker-compose.simple.yml` attaches the server to the `local_stack_backend` network declared `external: true`. Compose never creates external networks, so `docker compose -f docker-compose.simple.yml up` fails until that network exists: run `docker network create local_stack_backend` once per host.

---

## Agent Configuration

The agent's listener, TLS, transport and scanning settings are security
boundaries rather than plain tuning knobs. [Agent security configuration](../agent/README.md)
explains what each option does to the agent's attack surface, how the
certificate/key pair is validated at startup, and how the server-address pinning
works; the table below is the reference for the variables themselves.

| Variable | Default | Description |
|----------|---------|-------------|
| `AGENT_ID` | *(auto-generated)* | Persistent UUID. Auto-generated and saved to `/var/lib/conman-agent/agent-id` on first run. |
| `AGENT_NAME` | *(hostname)* | Display name shown in the dashboard |
| `CONMAN_SERVER_URL` | `http://localhost:8080` | URL of the Conman server |
| `CONMAN_SERVER_TOKEN` | *(empty)* | Strong shared secret (at least 32 characters); must match the server's `AGENT_TOKEN` |
| `CONMAN_ALLOW_INSECURE_TRANSPORT` | `false` | Explicitly allow private/local HTTP server destinations; public and metadata addresses remain rejected |
| `AGENT_MODE` | `hybrid` | Communication mode: `push`, `scrape`, or `hybrid` |
| `SCRAPE_BIND_ADDRESS` | *(all interfaces)* | Listener bind address; loopback plaintext is allowed, while exposed plaintext requires TLS or the private-network opt-in |
| `AGENT_TLS_CERT` / `AGENT_TLS_KEY` | *(empty)* | Matching TLS certificate and key for an exposed scrape/API listener |
| `SCRAPE_ALLOW_INSECURE_PLAINTEXT` | `false` | Explicit opt-in for private-network plaintext listeners; never use for public-facing deployments |
| `AGENT_TRUSTED_ORIGINS` | *(empty)* | Comma-separated browser origins allowed to open this agent's WebSocket endpoints (e.g. `https://conman.example`). Without it, only the listener's own origin is accepted, which blocks cross-site WebSocket hijacking from a page the operator happens to visit |
| `CONMAN_TRIVY_IMAGE` | *(empty)* | Trivy image used for agent-side scans. Must be pinned as `name@sha256:<64-hex-digest>`; unpinned or empty makes scanning fail closed rather than pull a mutable tag, because that image runs with the Docker socket mounted |
| `CONMAN_DATA_DIR` | `/var/lib/conman` (or `~/.config/conman`) | Persistent host directory for stacks, specs, and state storage |

### Runtime Settings

| Variable | Default | Description |
|----------|---------|-------------|
| `RUNTIME_TYPE` | `auto` | Container runtime: `auto`, `docker`, `podman`, or `containerd` |
| `RUNTIME_SOCKET_PATH` | *(auto-detected)* | Path to the container runtime socket |
| `RUNTIME_USE_CLI` | `false` | Use CLI fallback instead of API (Podman rootless) |
| `CONTAINERD_NAMESPACE` | `default` | containerd namespace (`default`, `k8s.io`, etc.) |

**Auto-detection order** (when `RUNTIME_TYPE=auto`):
1. `/var/run/docker.sock` -- Docker
2. `/run/podman/podman.sock` -- Podman (rootful)
3. `$XDG_RUNTIME_DIR/podman/podman.sock` -- Podman (rootless)
4. `/run/containerd/containerd.sock` -- containerd
5. Fallback: Docker (default socket)

### Collection Settings

| Variable | Default | Description |
|----------|---------|-------------|
| `COLLECT_INTERVAL` | `10s` | How often to collect container/image/network data |
| `METRICS_INTERVAL` | `5s` | How often to collect CPU/memory metrics |
| `HEARTBEAT_INTERVAL` | `30s` | How often to send heartbeat to server |
| `COLLECT_CONTAINERS` | `true` | Enable container collection |
| `COLLECT_IMAGES` | `true` | Enable image collection |
| `COLLECT_NETWORKS` | `true` | Enable network collection |
| `COLLECT_VOLUMES` | `true` | Enable volume collection |
| `COLLECT_METRICS` | `true` | Enable CPU/memory metrics collection |
| `COLLECT_EVENTS` | `true` | Enable Docker/containerd event watching |

### Scrape Server Settings

| Variable | Default | Description |
|----------|---------|-------------|
| `SCRAPE_ENABLED` | `true` | Enable the HTTP scrape server (for scrape/hybrid mode) |
| `SCRAPE_PORT` | `5073` | Port for the scrape server |
| `ADVERTISED_ADDRESS` | *(empty)* | Hostname/IP the server should use to reach this agent for scraping; add it to the server's `AGENT_SCRAPE_ALLOWLIST` |

### Push Settings

| Variable | Default | Description |
|----------|---------|-------------|
| `PUSH_ENABLED` | `true` | Enable push mode (send reports to server) |
| `PUSH_BATCH_SIZE` | `100` | Maximum metrics per push batch |

---

## File Paths (Package Installation)

### Server

| Path | Purpose |
|------|---------|
| `/usr/bin/conman-server` | Server binary |
| `/etc/conman/server.env` | Configuration file |
| `/etc/conman/authz/model.conf` | Casbin RBAC model — kept for reference only; the running server embeds this file into the binary at build time (`//go:embed`) and does not read it from disk |
| `/usr/share/conman/static/` | Frontend web assets |
| `/var/lib/conman/` | Database and data |
| `/var/log/conman/` | Logs |
| `/usr/lib/systemd/system/conman-server.service` | Systemd unit |

### Agent

| Path | Purpose |
|------|---------|
| `/usr/bin/conman-agent` | Agent binary |
| `/etc/conman-agent/agent.env` | Configuration file |
| `/var/lib/conman-agent/` | Persistent agent ID, report buffer |
| `/usr/lib/systemd/system/conman-agent.service` | Systemd unit |

---

## Communication Modes

### Push Mode (`AGENT_MODE=push`)

The agent actively sends data to the server at `COLLECT_INTERVAL`. The server doesn't need to reach the agent.

- Best for: NAT'd environments, firewalled agents
- Data flow: Agent -> Server

### Scrape Mode (`AGENT_MODE=scrape`)

The server periodically fetches data from the agent's HTTP endpoint. The server needs network access to the agent on `SCRAPE_PORT`.

- Best for: Pull-based monitoring setups
- Data flow: Server -> Agent

### Hybrid Mode (`AGENT_MODE=hybrid`, default)

Both push and scrape are active. The agent pushes reports and also exposes a scrape endpoint for on-demand queries (exec, logs, file browsing).

- Best for: Most deployments (recommended)
- Data flow: Bidirectional
