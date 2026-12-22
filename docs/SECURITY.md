# Security and trust

This document states what ConMan **actually does**, read from the code — not what
a deployment guide would like to be true. Every claim here has a file reference.
Where a control is missing, it says so, because an infra engineer deciding whether
to attach a root Docker socket to an agent needs the gaps as much as the features.

If you find a mismatch between this document and the code, that is a bug: report
it (see [Reporting a vulnerability](#reporting-a-vulnerability)).

**Contents** · [Threat model](#threat-model) · [Network topology](#network-topology-and-who-dials-whom) · [Authentication](#authentication) · [Authorization](#authorization-rbac) · [Egress: exactly what talks to what](#egress-exactly-what-talks-to-what) · [Secrets at rest](#secrets-at-rest) · [Docker socket privilege](#the-docker-socket-and-privilege) · [Audit log](#audit-log) · [Hardening defaults](#hardening-and-safe-by-default-behaviour) · [Scanning offline](#scanning-without-a-network) · [Known limitations](#known-limitations-read-first) · [Licence](#licence) · [SBOM and verification](#build-provenance-and-verification)

---

## Threat model

What ConMan is designed against:

- **A malicious or corrupt agent** cannot escalate: agent routes accept only the
  shared agent token, are separately gated, and the server never trusts an agent's
  reported inventory as an authorization input.
- **A stolen or leaked stack `.env`** is contained: `.env` travels nowhere by
  default and the secrets API is separately permissioned.
- **A caller who can reach the server's port but has no credential** gets login,
  version and health only. Everything else is 401.
- **Directory traversal / archive bombs / SSRF / argv injection** are treated as
  expected attacker behaviour, not accidents, and have specific defences (below).

What ConMan is **not** designed against:

- **A compromised host.** An agent runs with enough privilege to control its
  container runtime. If that host is root-compromised, treat the agent token, its
  cached licence lease and its stack files as exposed. The server must not treat
  agent trust as equal to host trust.
- **A malicious container image.** ConMan manages containers; it does not
  sandbox them.
- **Traffic analysis or supply-chain compromise** of the base images.
  [Build provenance](#build-provenance-and-verification) lists what is and is not
  signed today.

---

## Network topology and who dials whom

The **agent dials the server**; the server does not open connections to agents in
the push path. Agents register, heartbeat, and push inventory and metrics over
HTTP (`agent/internal/agent/pusher.go`), and the server can additionally *scrape*
an agent's Prometheus listener when it is allow-listed.

### Transport: what to say honestly

| Claim | Reality |
|---|---|
| Mutual TLS (client certificates) | **Not implemented.** There is no `ClientAuth`/`ClientCAs` configuration anywhere in the codebase. Do not advertise mTLS. |
| Server-side TLS | **The ConMan server does not terminate TLS.** `backend/cmd/server/main.go` calls `ListenAndServe()` only. Put a TLS-terminating reverse proxy (or the bundled Kong in `docker-compose.scaled.yml`) in front of it for anything beyond loopback. |
| Agent scrape listener TLS | **Yes.** Serving the scrape/API listener on a non-loopback address requires `AGENT_TLS_CERT` and `AGENT_TLS_KEY`, validated to be a matching pair at startup; the listener then serves HTTPS (`agent/internal/agent/security.go`, `validateScrapeListener`). Loopback may run plain HTTP for development. |
| Agent → server transport security | **TLS required for non-loopback.** `CONMAN_SERVER_URL` must be HTTPS unless the host is loopback; `CONMAN_ALLOW_INSECURE_TRANSPORT=true` relaxes this *only* to private/loopback/link-local addresses and never to a resolved public or metadata address (`agent/internal/agent/security.go`). Do not enable it in production. |
| Credential in the transport | Shared bearer/PSK token: `X-Agent-Token` (a `Bearer` header is also accepted), compared with `subtle.ConstantTimeCompare` (`agent/internal/agent/security.go`). It is a PSK, **not** a certificate — revocation means rotating the token on both sides. |

Because both ends use a shared token rather than certificates, an attacker who
reads the agent→server channel and knows the token *is* an agent. That is why
HTTPS is mandatory off-loopback rather than recommended, and why DNS/TLS identity
is checked before the token is ever sent.

### SSRF and DNS-rebinding defences

All server-initiated outbound calls go through one guarded transport
(`backend/internal/service`, `NewOutboundHTTPClient`):

- `DialContext` is replaced by a policy dialer, so the **resolved address**, not
  the URL string, decides whether a connection is allowed.
- `CheckRedirect` returns `http.ErrUseLastResponse` — **redirects are never
  followed**, so a hostile endpoint cannot bounce a credentialed request into an
  internal network.

On the agent side, the server hostname is resolved with **one** query that asks
for both address families (`LookupIPAddr`), and *every* returned address must pass
the policy check - a host that answers with an IPv4 private address and an IPv6
public one is rejected, not dialled via the acceptable family. Resolving family by
family would be both unsafe and, as it turned out, broken: Go reports "no address of
this family" as a not-found DNS error only for DNS answers, and as a different error
type for names that came from `/etc/hosts`, so a per-family loop discarded the good
IPv4 answer for every container name on a bridge network.

Once a valid address is chosen, and when insecure HTTP is explicitly opted into for
a private server, the first fully validated private address is **pinned per hostname
and port** for the agent's lifetime; a later DNS answer that drops the pinned address
fails closed. That closes the classic rebinding swap (`good.internal → 127.0.0.1`
after validation).

---

## Authentication

| Surface | Credential | Notes |
|---|---|---|
| Human session | JWT, HS256, 24 h expiry, signed with `SECRET_KEY` (`backend/internal/api/auth.go`) | Rotate `SECRET_KEY` to invalidate all sessions. |
| Programmatic | Scoped API keys with optional expiry; `X-API-Key` | Full key shown **once** at creation; only a prefix is stored/displayed afterwards (`backend/internal/api/user.go`). |
| Break-glass admin | `X-Master-Key` = `MASTER_API_KEY` | Constant-time compared. Grants admin. Keep it out of images and CI logs. |
| Agent | `X-Agent-Token` = server's `AGENT_TOKEN` | ≥ 32 chars enforced; registration and proxying are **disabled** rather than defaulted when unset. |
| Stack webhooks | HMAC-SHA256 over the payload with the stack's secret | Timed/compared server-side (`backend/internal/api/stacks.go`). |
| com0 delivery callbacks | HMAC-SHA256 with `COM0_WEBHOOK_SECRET` | Endpoint is **not mounted at all** when the secret is empty, so there is no anonymous "marked delivered" sink. |

**No insecure defaults.** `SECRET_KEY`, `MASTER_API_KEY` and `AGENT_TOKEN` have no
usable default in the shipped templates: `.env.example` leaves them blank and
startup fails closed. The historical placeholder `your-secret-key-here` is present
in the code specifically so it can be *detected and refused*
(`agent/internal/agent/security.go`), not accepted.

There is **no default password**. `ADMIN_PASSWORD` is required only to create the
first administrator in an empty database and is never reapplied on restart.

### Brute force and abuse

- `/api/v1/auth/login` is behind a per-client-IP token bucket: 0.5 req/s, burst 10
  (`middleware.NewRateLimiter(0.5, 10)` in `backend/cmd/server/main.go`). The
  limiter map is bounded and refuses *new* keys rather than growing without limit.
- Login burns a bcrypt comparison against a fixed dummy hash when the user does not
  exist, so response timing does not reveal valid accounts.
- Password policy is enforced on creation (minimum length, character classes, and
  within bcrypt's 72-byte limit).

### Not implemented

- **No OIDC / SAML / LDAP / social login.** Authentication is local accounts, API
  keys and the master key only. `models/license.go` reserves an `sso` feature code;
  the comment beside it states plainly that no OIDC/SAML/Keycloak login exists, and
  it must not be sold until it does. **Do not advertise SSO.** This is the single
  most-requested enterprise gap.
- **No security response headers are set by the Go server** (no
  `Content-Security-Policy`, `X-Frame-Options`, `Strict-Transport-Security`,
  `X-Content-Type-Options`). If you terminate TLS at a proxy, add them there;
  until then, do not claim HSTS or CSP.
- **No CSRF token.** Browser auth is a bearer `Authorization` header rather than a
  cookie, which is why cookie-based CSRF does not apply — but that also means a
  cross-origin *script* with a token in scope can act. Keep `CORS_ORIGINS` minimal;
  it defaults to localhost origins only.

---

## Authorization (RBAC)

Authorization is Casbin-backed and enforced **per route group**, so a hidden UI
page is never the only control (`backend/internal/api/agents.go` wraps the whole
agent-proxied stack group, for example).

Two honest caveats:

- **Multi-role RBAC is licence-gated.** Only the `admin` role exists on Community
  and Pro; `middleware.RequireRole` returns 403 for every other role with an
  explicit "requires an Enterprise license" message (`backend/internal/api/auth.go`).
  Say "single implicit admin role out of the box; multi-role on Enterprise", not
  "RBAC included".
- **Feature gating is real but must be kept honest.** Codes enforced today:
  `stacks`, `alerts`, `multi_host`, `update_check`, `trivy`, `com0_alerts`, `api`,
  `rbac`, `audit_logs`, `air_gapped`. `health_recovery` and `sso` are reserved and
  enforced by nothing usable yet. `docs/CONFIGURATION.md` records the authoritative
  list; keep this document and `licencia/conman-features.json` in step with it.

Sensitive reads are deliberately separated: `stacks_secrets:read` is required for
stack environment values, and the audit trail requires
`admin`/`audit_logs` rather than being visible to API-key holders and viewers.

---

## Egress: exactly what talks to what

Every hardcoded remote host in the Go code, enumerated:

| Destination | When it is contacted | Opt-out |
|---|---|---|
| `com0.deziss.com` | **Only if `COM0_API_KEY` is set.** `com0.NewClient` refuses an empty API key, so with no key there is no client and no dial. `COM0_API_URL` defaults to this host. | `COM0_API_URL` + no `COM0_API_KEY` = never dialled |
| `licencia.deziss.com` | Licence validation, **only if `LICENCIA_URL` is set** (`buildClient` returns nil when it is empty). The hardcoded URL is a fallback for the *plans catalogue* request, and that request additionally requires `LICENCIA_API_KEY`; without it the bundled catalogue is served and no call is made (`backend/internal/api/license.go`, `fetchLivePlans`). | `LICENCIA_URL=` and no `LICENCIA_API_KEY` = offline mode |
| `registry-1.docker.io`, `ghcr.io`, `quay.io`, `auth.docker.io` | Image update checks ("is there a newer tag?") — `backend/internal/service/registry.go`. Strictly on demand: the only caller is a request handler, so nothing queries a registry unless someone clicks *check update* or calls the endpoint. There is no background beacon and no periodic fleet-wide scan of this kind — the only long-running ticker in `main.go` deletes old metric rows from your own database. | Licence feature `update_check` (Community-off); or no egress |
| The image registry of whatever you scan/pull | Normal runtime pull behaviour | n/a |
| Trivy database CDN | Only on a **non-offline** scan (see below) | `CONMAN_TRIVY_OFFLINE=true` |
| `github.com` (containerd **and** OCI engine release assets) | **Only on an explicit, operator-initiated containerd install** (`POST /api/hosts/{id}/system/containerd/setup`, the *Install containerd* action on a host). The agent downloads the pinned containerd release tarball for its own OS/architecture, plus — when no engine is already present — one pinned OCI runtime binary, `crun` from `github.com/containers/crun` (or `runc` from `github.com/opencontainers/runc` if `CONMAN_OCI_ENGINE=runc`). The engine is a separate asset because containerd's tarball ships only `containerd-shim-runc-v2`, which `exec`s an engine binary it does not contain. Every binary is checked against a SHA-256 pinned in the agent at build time and the install is **refused** if no digest is pinned; digests are taken from the upstream `CHECKSUMS` / `runc.sha256sum` assets. Nothing re-checks for a newer version in the background, and the install is refused unless the host is verified bare metal, containerd is genuinely absent, the agent is elevated, and `CONMAN_CONTAINERD_BOOTSTRAP=true` — which is **off by default precisely because it is new egress**. On Linux a distribution package manager (`apt`/`dnf`/`yum`/`zypper`/`apk`) is preferred, in which case containerd comes from your own configured mirrors (a distro containerd package normally pulls its own engine). | `CONMAN_CONTAINERD_BOOTSTRAP` unset (the default) = the endpoint refuses and the UI shows no action at all |
| Container registry, for the install **verification** step | The last step of that same operator-initiated install pulls one small image (`docker.io/library/busybox:latest`, or `CONMAN_SMOKE_IMAGE`) into a private `conman-smoke` namespace and runs it, because a serving socket does not prove a container can start. The namespace, container and snapshot are deleted afterwards. This is the same registry traffic a `docker pull` makes, and it only happens while that install is running — never afterwards, and never if `CONMAN_CONTAINERD_BOOTSTRAP` is unset. On Windows no image is pulled at all: the base image must match the host OS build, so the step reports *not verified* rather than guessing | `CONMAN_CONTAINERD_BOOTSTRAP` unset = never; an unreachable registry yields *not verified*, not a failure |

**There is no product analytics, crash reporting, "phone home" or usage
telemetry.** Nothing is sent to Deziss unless you configure a licence or
notification integration, and both are explicit credentials you mint.

To verify this yourself rather than trusting this table, run the server with no
egress and confirm it starts and operates:

```bash
# Start the server with the network disabled; it must come up and serve.
docker run --rm --network none \
  -e SECRET_KEY="$(openssl rand -hex 32)" \
  -e MASTER_API_KEY="$(openssl rand -hex 32)" \
  -e ADMIN_PASSWORD="$(openssl rand -base64 24)" \
  -e AGENT_TOKEN="$(openssl rand -hex 32)" \
  ghcr.io/deziss/conman-server:latest
```

With `LICENCIA_URL` unset, licensing runs from a previously verified signed lease
("offline lease") rather than reaching out. An air-gapped installation is a
supported configuration, not a degraded one.

Observed on `v1.5.0` running the command above (`--network none`, no licence, no
agent token, no Docker socket): the container starts, seeds its SQLite database,
serves `GET /api/v1/health` with `200`, and logs **zero** `dial tcp` / `no such
host` / `i/o timeout` lines across its whole lifetime. Licence state resolves
locally to `no cached license found, starting in Community mode` — it does not
retry a remote validation. The only log noise is the expected
`no container runtime socket found on this host`, because that container was
deliberately given no socket to manage.

---

## Secrets at rest

| Data | Storage |
|---|---|
| User passwords | bcrypt (`backend/internal/api/user.go`). |
| API keys | Stored server-side; the plaintext is returned once at creation and only a short prefix is kept for display. |
| Agent token, `SECRET_KEY`, `MASTER_API_KEY` | Environment only; never written to the database. |
| Stack `.env` files | **Plaintext on disk**, under the agent's stack storage root, because `docker compose` requires a readable env file. This is real, unavoidable, and must be disclosed. Protect it with filesystem permissions: the directory is `0700`-style root-owned under `/var/lib/conman`. |
| Database (SQLite default) | Plaintext file. It contains stack environments, alert channels and users. Postgres is supported for shared/production deployments; `docker-compose.scaled.yml` refuses to start without `POSTGRES_PASSWORD`. |
| git credentials for import/export | **Never persisted.** Accepted per request, zeroed as soon as the clone returns, scrubbed from logs and from the provenance sidecar by `GitAuth.String()`/`redactURL`, and a URL with embedded credentials is rejected outright. |

Ordinary environment/stack list responses omit stored tokens, and environment
*values* need the separate `stacks_secrets:read` permission.

### Export cannot leak the environment by accident

`.env` is excluded from every zip and git export unless explicitly requested, and
when requested, the UI names the exact variables before confirming. Because ConMan
snapshots `.env` → `.env.bak` before each deploy, the exclusion list also covers
`*.bak`, `*.tmp`, `.conman.spec.json` and `.conman.import.json` — those stay
excluded **even under explicit include**, because publishing an old secret is never
the intent (`IsInternalStackFile`, `agent/internal/stack/safepath.go`). Git history
is permanent, so an export filter that leaks once leaks forever.

---

## The Docker socket and privilege

The socket is the sharpest edge in the product, so it gets its own section.

**Anyone who can write to the Docker socket is root on that host.** That is a
property of Docker, not of ConMan, and ConMan does not pretend otherwise.

What the code does about it:

- The standalone compose file mounts the socket **read-only**
  (`/var/run/docker.sock:/var/run/docker.sock:ro`, `docker-compose.agent.yml`).
  The simple local-agent Compose file mounts it read-write, because that agent
  also *deploys* stacks.
- The Trivy sidecar mounts the socket, so **the Trivy image must be
  digest-pinned**. `CONMAN_TRIVY_IMAGE` is validated to be `name@sha256:<64 hex>`;
  unpinned or empty makes scanning fail closed rather than pull a mutable tag
  (`validateTrivyImageReference`). Its RPC listener binds the container's own
  loopback (`127.0.0.1:4954`), not `0.0.0.0`, because a socket-backed RPC exposed
  to the network is a remote root.
- The agent refuses to bind the scrape/API listener on a public, unspecified or
  link-local address without a valid TLS pair. Public listeners stay fail-closed.
- The agent's own `/api/*` surface, `/prom/metrics` and WebSocket routes all
  require the token; `/health` alone is unauthenticated and returns only liveness.

### Where the packaging falls short (do not claim otherwise)

- `packaging/systemd/conman-agent.service` runs as **`User=root`**. It is now
  hardened (`NoNewPrivileges`, `ProtectSystem=strict` with an explicit
  `ReadWritePaths`, `RestrictAddressFamilies`, `RestrictSUIDSGID`,
  `RestrictRealtime`, `LockPersonality`) and verifies clean under
  `systemd-analyze verify`, but hardening a root process is containment, not
  least privilege. The unit file lists the stronger directives that were
  considered and rejected, each with the reason.
- **There is no rootless or dedicated-user mode today.** Rootless Podman *workloads*
  are supported (the agent talks to `/run/user/<uid>/podman/podman.sock`), which is
  not the same as the agent itself being unprivileged.
- The agent image has **no `USER` directive**, so the container runs as root.

Do not describe the agent as "least-privilege" or "unprivileged" — it is
root-equivalent on its host, and its token and network access should be scoped
on that assumption.

---

## Audit log

`Activity` records actor, actor type (`user`/`system`/`engine`/`external`), entity
type, action, severity, target, details, exit code and timestamp
(`backend/internal/models/models.go`), including logins with source IP and API-key
lifecycle events.

Be precise about what it is **not**: it is an application-level activity trail in
the primary database, **not** an append-only, hash-chained, tamper-evident audit
log. There is no signing, no WORM store and no export/sign attestation. An
operator with database write access can alter or delete rows. If your compliance
boundary requires tamper evidence, ship the rows to external append-only storage.
Read access is restricted (`admin` plus the `audit_logs` feature) so at least the
trail is not casually visible or writable by ordinary API roles.

---

## Hardening and safe-by-default behaviour

These are the defaults that hold today, worth listing in evaluation material:

- **Fail-closed startup**: refuses to boot without strong `SECRET_KEY` /
  `MASTER_API_KEY` / `AGENT_TOKEN`; no default administrator password.
- **Constant-time comparison** for agent tokens and the master key.
- **Redirects never followed** on any server-initiated HTTP call; address-policy
  dialing instead of URL-string checks.
- **Import path safety before any syscall**: absolute paths, drive letters, `..`
  segments, embedded NULs and backslash-smuggled separators are rejected;
  containment is checked against *resolved* roots so the root itself cannot be a
  symlink; archive entries are validated **before** extraction and symlink/device/
  FIFO members are refused, not sanitised.
- **Archive limits**: 2 000 entries, 8 MiB per file, 64 MiB total, 200:1 declared
  expansion ratio — re-checked against bytes *actually read*, so a lying header
  cannot buy extra disk.
- **`CONMAN_IMPORT_ROOTS`** gates directory imports *and* `file://` git remotes in
  both directions. Unset means only the agent's own stack storage root, never
  "anything on this host" — otherwise directory import becomes a way to copy
  `/etc` into a stack and download it.
- **argv injection guards**: image references are validated against the OCI
  character set before reaching `exec.Command`, so a reference cannot become a
  Trivy flag; `ps` operands are allow-listed to option-free forms.
- **WebSocket origin pinning**: cross-origin sockets are refused unless the exact
  origin is in `AGENT_TRUSTED_ORIGINS`, which blocks cross-site WebSocket hijacking
  from a page an operator happens to have open.
- **Licensing responses are cryptographically verified** (RFC 9421 response
  signature + signed offline lease) with verification **on by default**; an
  unsigned `{"valid":true}` is rejected, because that is exactly what a
  man-in-the-middle would send. Disabling it logs a warning.
- **Prometheus `/metrics` requires loopback or the master key** unless you
  explicitly set `METRICS_PUBLIC=true`.
- **CORS defaults to localhost origins only.**
- **Systemd units ship with hardening that survives verification.** Both
  `packaging/systemd/*.service` set `NoNewPrivileges`, `ProtectSystem=strict` with
  an explicit `ReadWritePaths`, `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6`,
  `RestrictSUIDSGID`, `RestrictRealtime` and `LockPersonality`, and log to journald
  only. Each unit parses clean under `systemd-analyze verify`, and the file records
  which stronger directives were considered and *rejected*, with the reason (e.g.
  `ProtectHome` would hide the agent's own storage directory the moment anyone runs
  it rootless for Podman, because `ResolveStorageDir()` returns
  `~/.config/conman/stacks` for non-root). Hardening you have not run is worse than
  none: it fails in production rather than in review. The agent still runs as
  `User=root` by default because it must reach the container sockets — see
  [The Docker socket and privilege](#the-docker-socket-and-privilege).

---

## Scanning without a network

Trivy downloads its vulnerability database before its first scan, so on a host with
no egress every scan failed after burning the whole timeout. That is fixed:

```bash
CONMAN_TRIVY_OFFLINE=true
```

With it set (server and agent), scans add
`--skip-db-update --skip-java-db-update --offline-scan`, the long-lived Trivy
server container adds `--skip-update`, and nothing is fetched. The database must be
seeded into the `conman-trivy-cache` volume out of band, e.g. from a connected
staging host:

```bash
# Connected host: populate the cache, then export it.
docker run --rm -v conman-trivy-cache:/root/.cache \
  aquasec/trivy@sha256:<digest> image --download-db-only
docker run --rm -v conman-trivy-cache:/cache -v "$PWD":/out alpine \
  tar -czf /out/trivy-db.tar.gz -C /cache .

# Air-gapped host: import it into the same volume name.
docker run --rm -v conman-trivy-cache:/cache -v "$PWD":/in alpine \
  tar -xzf /in/trivy-db.tar.gz -C /cache
```

Schedule the transfer on whatever media your policy allows. Offline mode is
deliberately opt-in: silently scanning against a stale database without saying so
would be worse than failing, so the flag also means accepting that findings age at
the rate you refresh the bundle.

---

## Known limitations (read first)

Stated plainly, with the honest phrasing to use publicly:

| Area | Status | Say this instead |
|---|---|---|
| mTLS between agent and server | Not implemented | "TLS with a pinned shared token; certificate-based mutual auth is on the roadmap" |
| Server TLS termination | Not built in | "Terminates at your reverse proxy / bundled Kong" |
| OIDC / SAML / LDAP | Not implemented | "Local accounts + scoped API keys; SSO is planned" |
| Multi-role RBAC off Enterprise | 403 for non-admin | "Single admin role on Community/Pro" |
| Security headers (CSP/HSTS/…) | Not set by the app | "Set at your proxy today" |
| Agent runs as root, no systemd hardening | `User=root`, no isolation directives | "Agent is root-equivalent on its host; scoped token + network ACLs" |
| Audit log tamper evidence | None | "Application-level trail; export for WORM retention" |
| Raw `containerd` write path | **Native since v1.8.0**: start, stop (SIGTERM, then SIGKILL after the timeout), restart, kill, pause/unpause, update (resources), remove, top, exec (TTY and one-shot), stats, logs (CRI, nerdctl json-file and the conman log driver) and events use the containerd gRPC API. **Also**: container create, file browse/download/upload (running containers only), volumes, CNI networks, `SystemDiskUsage`, image pull, prune and update checks, and compose plus scale. Create and compose need the **host** `nerdctl` (not bundled), and create without it is host networking only. Network connect and volume browse return `ErrNotSupported` with a reason | "Containerd containers are managed natively: lifecycle, logs, exec, stats, events, files and volumes. Create, compose and bridge networking run through the nerdctl installed on the agent host. On Kubernetes nodes, conman acts on kubelet-owned containers unless `K8S_CONTAINER_OPS=observe`, and exec and file access bypass Kubernetes RBAC and audit" |
| Podman in CLI mode (`RUNTIME_USE_CLI=true`) | **Severely degraded, not a fallback equal to the socket**: `ListContainers`, `InspectContainer`, `ListImages`, `ListNetworks`, `ListVolumes` are unimplemented and error out, so the dashboard comes up empty. Logs, exec, file browse, per-container stats, disk usage and events return `ErrNotSupported`. Start/stop/restart/kill/remove/pull work | "Use the Podman API socket; CLI mode only reaches a host that cannot expose a socket, and shows no inventory" |
| Image update checks | Implemented for Docker, Podman (API mode) and containerd through one decision helper: local repo digests against the registry manifest digest. Registry credentials are read from the agent host's docker `config.json`; credential helpers (`credHelpers`, `credsStore`) are not read. Podman CLI mode cannot inspect images | "Digest comparison against the registry, using the same credentials as `docker pull` when they are inline in config.json" |

| GPU metrics (NVIDIA) | Per-container attribution maps `nvidia-smi` compute-process PIDs to containers through the runtime's `top` call, so it works only where `ContainerTop` does (Docker, Podman over its socket), and not at all for MIG/vGPU devices that expose no per-process data. It does not need `pid: host`. Raw containerd and Podman CLI mode report host-level GPU only | "NVIDIA GPU telemetry: host-level everywhere `nvidia-smi` runs, per-container on Docker and Podman-over-socket" |
| GPU device access for the agent | Collecting any GPU data needs `nvidia-smi` to run inside the agent's own environment, so a containerised agent must be granted the GPUs (`gpus: all` or a device reservation) and the NVIDIA Container Toolkit. That is device access for the agent container, on top of its existing runtime-socket privilege; leave `COLLECT_GPU=false` (or do not request the GPUs) on hosts where you do not want it | "GPU telemetry is opt-in: the agent needs GPU device access, and `COLLECT_GPU=false` turns it off" |
| Image update checks | Implemented for Docker only. Podman (both modes) and raw containerd return `HasUpdate: false` unconditionally | "Registry update checks on Docker hosts; the others honestly report no data rather than guessing" |
| Trivy DB in air-gapped mode | Requires out-of-band seeding | "Offline scanning supported with a mirrored DB bundle" (`CONMAN_TRIVY_OFFLINE`) |
| Multi-arch `.deb`/`.rpm` packages | `packaging/nfpm-*.yaml` pin `arch: amd64` and `build-packages.sh` builds no `GOARCH` variant. CI attaches them to each release from the next tag onward, but only for amd64 | "ARM installs use the container image; the .deb/.rpm is amd64-only" |
| Container image signing | No Cosign/Sigstore signature. Provenance is attached to every published image; the SBOM lands with the next tag. Neither is a signature | "Verify the digest and its provenance attestation; there is no signature to verify yet" |
| Independent security audit | None has been performed. The hardening recorded in `CHANGELOG.md` is self-review plus tests, not third-party assurance | "No external audit yet. Tests and a written threat model exist; an audit does not" |

The `containerd` row matters for positioning: raw `containerd` is managed at the
container level and covers create, files, networks, volumes and
compose. Create, compose and bridge networking depend on a host `nerdctl`, and
network connect is not offered. Do not market it as full parity with Docker.

### Swarm service actions run on a manager

Scale, restart and rollback of a Swarm service go to a manager agent, which calls
the Docker API on that manager, so the change applies to the whole cluster, not
one host. They need the `swarm` feature and Casbin `swarm` write (operator and
above), and each one is written to the audit trail. Service logs are read-only
and need `swarm` read.

### containerd agent is node-root

A containerd agent is effectively root on its host. It talks to the containerd
socket, which can start containers with any mount, including the host root. It also
needs `pid: host`, `CAP_SYS_PTRACE` and an unconfined AppArmor profile so it can
read `/proc/<pid>/root` and enter task namespaces (see
[INSTALLATION.md](INSTALLATION.md#containerd-agent-requirements)). Treat the agent
host as you would a Kubernetes node, and keep the agent token secret.

- **Exec on Kubernetes bypasses Kubernetes RBAC and audit.** `exec` on a containerd
  container runs directly through containerd, not the kubelet API server, so
  `kubectl exec` audit logs and RBAC rules do not see it. The agent writes an
  `exec audit` line to its own log for every exec. In this release that line is
  not recorded in the server's activity log, and it is not Kubernetes audit.
- **Kubelet-owned containers.** `K8S_CONTAINER_OPS=observe` makes exec, start,
  stop, kill, restart, remove, pause and update on kubelet-owned containers return
  `501`. In the default `ops` mode, stop and kill are refused in
  `K8S_PROTECTED_NAMESPACES` (default `kube-system`). The kubelet re-creates
  containers that conman stops, so use `kubectl` for scale, rollout and pod delete.
- **Log driver output.** The conman log driver writes container output to
  `CONMAN_AGENT_LOG_DIR` (default `/var/lib/conman-agent/logs`) in plain json-file
  form, readable by anyone with access to that directory. Output can contain
  secrets the application printed.
- **Namespace discovery.** With `CONTAINERD_NAMESPACES` unset, every namespace is
  watched. Set an explicit list on shared hosts so a tenant's namespace is not
  managed by accident.
- **Create and compose are host-root operations.** A create request can bind any
  absolute host path, and the mount list, `privileged` and capabilities are passed
  to nerdctl. Docker's API has the same reach, so an agent token that can create
  containers is root on the host. Native create (no nerdctl) refuses privileged
  mode, capabilities, mounts and published ports.
- **File access is scoped to the container root.** Reads and writes go through
  `/proc/<pid>/root` with `securejoin.OpenInRoot`/`OpenatInRoot`, and upload creates
  each entry through a directory handle with `O_NOFOLLOW`, so a symlink inside the
  container cannot redirect a read or write to the host. Tar entries with absolute
  or `..` names are refused. Stopped containers are refused rather than mounted.
- **The staged log driver is executed by containerd.** A containerized agent copies
  its own binary into `CONMAN_AGENT_HOST_BIN_DIR` (default
  `/var/lib/conman-agent/bin`) and containerd runs that copy as the log driver.
  Only root on the host should be able to write that directory.
- **Volumes and networks are guarded.** A volume that a container mounts cannot be
  removed. Conman removes only `nerdctl-*.conflist` networks with no containers, and
  refuses `bridge`, `host` and `none`.
- **Registry credentials stay on the agent host.** Pulls and update checks read the
  docker `config.json` (`DOCKER_CONFIG` or `/root/.docker/config.json`). The
  credentials are never sent to the server or returned by the API.
`README.md` carries the full per-operation matrix; keep the two in sync when the
runtime layer changes.

---

## Licence

- **Server: AGPL-3.0-or-later.** The network clause applies: offer source for a
  modified version you let others use over a network.
- **Agent: AGPL-3.0-or-later today** (`packaging/nfpm-agent.yaml` declares it; there
  is no separate agent licence file).

**The open question worth deciding deliberately:** the agent runs on customer
production hosts, sometimes inside a larger proprietary system, and AGPL's network
clause is the term legal review is most likely to flag. Relicensing the *agent* to
Apache-2.0 while keeping the server AGPL is a common open-core shape, and it removes
that friction without giving up server-side protection. It requires either explicit
contributor licence agreements or a clean history for every agent file, so it is a
decision to make consciously with all contributors — not a `sed` on a licence header.
Until it changes, do not describe the agent as permissively licensed.

---

## Build provenance and verification

- Images are published to GHCR per release: `ghcr.io/deziss/conman-server`
  (unified dashboard + API) and `ghcr.io/deziss/conman-agent`, tagged with the
  version, `<major>.<minor>` and `latest`, built by
  `.github/workflows/release.yml`.
- **Pin by digest.** Every image reference ConMan itself runs is digest-pinned for
  exactly this reason (the Trivy image is enforced, not merely recommended).
- **`.deb`/`.rpm` packages are `amd64` only.** `packaging/nfpm-server.yaml` and
  `packaging/nfpm-agent.yaml` both pin `arch: amd64`, and
  `packaging/build-packages.sh` builds a single `GOARCH`. On ARM hosts use the
  container image, which *is* multi-arch (next bullet).
- **Releases attach packages starting with the next tag.** Releases up to and
  including `v1.5.0` attached no `.deb`/`.rpm` files at all — the release
  workflow built only container images, while `INSTALLATION.md` told Debian and
  RHEL users to `dpkg -i` a package that was never published. A `packages` job
  now builds them and uploads them to the release. If a tag predates this change,
  the download is a 404 and the container image is the supported path.
- **A tag publishes the release; it does not leave one for review.**
  `scripts/publish-release.sh` takes the title and body from `CHANGELOG.md` and
  publishes. Previously the workflow created a *draft* with placeholder notes
  when the tag had no release object, and nothing published it — so
  `/releases/latest`, which the install snippet in `README.md` and
  `INSTALLATION.md` is built on, kept answering with the *previous* version while
  CI was green. `v1.6.0` was published by hand for exactly this reason. The
  guarantees now: a version with no `CHANGELOG.md` entry fails the job instead of
  publishing a placeholder; packages are attached while the release is still a
  draft and publishing is the last command, so a failure partway leaves a draft
  rather than a live release whose documented download 404s; and existing
  hand-written notes are never overwritten on a `workflow_dispatch` republish,
  only an empty body or the old placeholder text is replaced.
- **Releases are gated on tests.** `release.yml` runs a `test` job (backend and
  agent `go vet` + `go test`, dashboard `tsc -b` + `vitest`) and both `images`
  and `packages` declare `needs: test`. Pushing a tag can no longer publish an
  image or package from a tree that `go test` rejects.
- **Multi-architecture images, as of the next release.** `release.yml` now builds
  both images for `linux/amd64` and `linux/arm64`, so an ARM host (Raspberry Pi,
  Apple Silicon VM, most small self-hosted boxes) pulls a native image rather
  than running under emulation. The arm64 server binary is a statically linked
  CGO/SQLite build; the image was confirmed to boot, serve `/api/v1/health` and
  report its version under emulation before this was enabled.
  **Releases up to and including `v1.5.0` are `amd64` only** — check with
  `docker buildx imagetools inspect ghcr.io/deziss/conman-server:latest` and look
  for two platform entries. On an ARM host with an amd64-only tag, the container
  still runs if binfmt/QEMU is registered (Docker Desktop and `tonistiigi/binfmt`
  do this), just slowly.
- **SLSA provenance is attached to every published image, including those
  already released.** buildx attaches it by default; `docker buildx imagetools
  inspect ghcr.io/deziss/conman-server:latest --raw` lists an `unknown/unknown`
  platform entry whose layer carries
  `in-toto.io/predicate-type: https://slsa.dev/provenance/v1`, naming the commit
  and build invocation that produced the digest.
- **The SBOM arrives with the next release.** `sbom: true` was added to
  `release.yml` after `v1.5.0` was tagged, so published images currently carry
  provenance *without* a package inventory. From the next tag onward both
  attestations are present, generated in-build by buildx's syft scanner.
  Attestations are build provenance, not code signing.
- **Still not produced:** Cosign/Sigstore signatures, so there is no key-backed
  signature to verify a digest against and no `cosign verify` policy to enforce
  in admission control. Digest pinning plus the provenance attestation is what
  exists today; treat "signed" as not yet true.

---

## Reporting a vulnerability

Open a **private security advisory** on the repository
(`github.com/deziss/conman` → Security → Report a vulnerability) rather than a
public issue. Include the version (`GET /api/v1/version`, and `agent_version`
on `GET /api/v1/agents`) and your runtime
configuration (Docker/Podman/containerd, rootful/rootless). We aim to acknowledge
within 3 business days and will credit reporters unless you prefer not to be named.

Please do not open a public issue for anything that can escalate to a host. In
particular: anything involving the Docker socket, the agent token, or stack
environment files.
