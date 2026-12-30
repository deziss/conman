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
| `MCP_ENABLED` | `false` | Serve `POST /mcp`, the Model Context Protocol endpoint for agents (read tools, API-key auth). Off means no `/mcp` route. See the README section "MCP over HTTP". |
| `MCP_ALLOW_WRITES` | `false` | Add the `start_container`, `stop_container` and `restart_container` tools. Has no effect unless `MCP_ENABLED` is `true`. |
| `EVENTS_RETENTION` | `7d` | How long runtime events (container start/die/OOM history behind the Namespaces view) are kept. Accepts a day count (`7d`, `30d`) or a Go duration (`36h`). Pruned hourly. Invalid values stop the server at boot. The audit log (`activities`) is separate and not affected. |
| `LOG_FANOUT_BUFFER_LINES` | `5000` | Replay buffer per consolidated-log hub (the Namespaces log view, `log_aggregation`). New viewers of a filter receive the newest buffered lines first. Must be between 1 and 100000. Memory grows with this value times the number of active hubs. |
| `LOG_FANOUT_IDLE_TTL` | `5m` | How long a consolidated-log hub keeps its agent connections after its last viewer leaves. Accepts a Go duration such as `90s` or `5m`. Must be positive. |
| `LOG_FANOUT_MAX_HUBS` | `50` | Maximum number of distinct consolidated-log filters live on this backend instance. A new filter beyond the cap gets an `error` frame; existing filters keep working. Must be between 1 and 1000. |
| `ADMIN_EMAIL` | `admin@example.com` | Email for the first administrator when bootstrapping an empty database. |
| `ADMIN_PASSWORD` | *(empty)* | Required only when no administrator exists. Must be at least 16 characters, use at least 3 character classes, and fit bcrypt's 72-byte limit. It is never reapplied to existing accounts. |
| `CORS_ORIGINS` | `http://localhost:5173` | Comma-separated allowed CORS origins |
| `STATIC_DIR` | *(empty)* | Path to frontend build directory. Set to serve the web dashboard from the same binary. |
| `DOCKER_HOST` | `unix:///var/run/docker.sock` | Docker socket for local container management |
| `LICENSE_KEY` | *(empty)* | Licencia licence key. Also settable from the dashboard, which stores it in the database; this value wins when present so a deployment can pin it. Empty means the Community tier. |
| `LICENCIA_URL` | *(empty)* | Licencia licensing server URL, e.g. `https://licencia.deziss.com`. Empty means no server: entitlements are then served only from a lease that was previously verified with Licencia and signed by its tenant key, never from the mere presence of a key. |
| `LICENCIA_API_KEY` | *(empty)* | Licencia API key with the `license:validate` scope. A licence-management write operation needs it, so a shipped default would let anyone with repository access mint activations. A `401` on this value is a server misconfiguration: ConMan keeps serving the customer's entitlements in grace and logs which knob to turn. |
| `LICENCIA_TENANT_SLUG` | `deziss` | Whose signing keys authenticate Licencia's responses. This is the **vendor's** tenant slug (the tenant that issued the licence), not the product slug `conman`. A wrong slug makes every response unverifiable, so licence checks fail closed rather than falling back to an unverified answer. |
| `LICENCIA_REQUIRE_SIGNED_RESPONSE` | `true` | Verify Licencia's RFC 9421 response signature, the `Digest` body hash, and the signed offline lease against the tenant JWKS. Keep this enabled: an unsigned `{"valid":true}` is exactly what a man-in-the-middle can forge. Setting it `false` leaves licensing unauthenticated and is logged loudly at boot; it exists for a local test harness. |
| `LICENCIA_HARDWARE_ID` | *(empty)* | Pins the machine identity ConMan sends as `hardwareId`, which is what a licence seat is bound to. Set it when the container's hostname or MAC changes on every start, otherwise each restart consumes another seat and activation eventually fails with `MAX_ACTIVATIONS_REACHED`. It must be stable per installation. |
| `COM0_API_URL` | `https://com0.deziss.com` | Default target for Com0 alert channels. A per-channel `endpoint` may change the path but never the scheme or host of this value, because the project bearer token travels with the request and editing a channel must not be able to redirect it. |
| `COM0_API_KEY` | *(empty)* | Com0 project API key (`com0_...`). Server-side only: production Com0 strips CORS, so the dashboard can never call it directly. Per-channel keys override it. Empty disables the Com0 sender. |
| `COM0_WEBHOOK_SECRET` | *(empty)* | The secret Com0 signs delivery callbacks with. Empty means `POST /api/v1/webhooks/com0` is not mounted at all rather than mounted unauthenticated. Registering the webhook is a Com0 control-plane (JWT) operation, so an operator configures it after deployment; without it ConMan still sends alerts, it just cannot report what happened after a message was queued. |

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
- Stack import can read the agent's filesystem, so it is allow-listed: `CONMAN_IMPORT_ROOTS` limits which directories a client may import from and which `file://` git repositories it may clone **or push** to. Unset, only the agent's own stack storage root qualifies and `file://` is effectively refused. Set it to the narrowest set of directories you actually import from — see [Stack Import and Export](#stack-import-and-export).
- Archive and git imports never carry `.git`, symlink entries, or an environment file unless explicitly requested, and stack export excludes `.env` under its default policy. git credentials are accepted per request only, erased immediately after the clone, and kept out of logs, responses and the `.conman.import.json` provenance sidecar.
- Authorization is enforced per route group via Casbin, including `/stacks`, `/environments`, `/license`, `/alerts/*` and `/scanner/*`. A role needs an explicit `<object>:<action>` grant; `viewer` is read-only and has no `stacks_secrets` grant, so anything that read stack `.env` through the ordinary stack endpoints must call `GET /stacks/{id}/environment` with `stacks_secrets:read`.
- The audit trail (`GET /activities`, `GET /activities/stats`) needs the Enterprise `audit_logs` feature *and* the `activities:read` permission, which the bootstrap policy grants to `admin` only — `viewer`, `operator` and API-key callers get `403` even on an Enterprise license. The trail records logins with source IPs, API-key lifecycle and configuration changes, so it is not readable by the roles that used to see it. Grant `activities:read` to a role in the Casbin policy table to open it up.
- `AGENT_SCRAPE_ALLOWLIST` matches hostnames and IPs exactly; a CIDR entry authorizes *addresses*, never names. A hostname is permitted only if it appears verbatim, so a CIDR-only allowlist no longer admits every hostname at registration time (the resolved addresses are still checked against the prefix when the server dials them).
- `docker-compose.simple.yml` attaches the server to the `local_stack_backend` network declared `external: true`. Compose never creates external networks, so `docker compose -f docker-compose.simple.yml up` fails until that network exists: run `docker network create local_stack_backend` once per host.

---

## Licensing and Entitlements (Licencia)

ConMan buys its paid tiers from [Licencia](https://licencia.deziss.com). The server talks to it server-side only; the dashboard never sees the API key.

**What a licence unlocks.** Licencia answers with a *plan slug* (`pro`, `conman-enterprise`, or a custom name such as `conman-owner`) plus a set of feature booleans and numeric limits. ConMan maps the slug onto one of three internal capability tiers for display, then lets the plan's own entitlements decide what actually works. Two consequences are deliberate:

- An unknown-but-paid slug is treated as the highest capability tier, with the plan's features and limits doing the restricting. Renaming a plan in Licencia must never silently downgrade someone who is paying.
- An absent numeric limit means *unlimited*, not zero. Licencia omits null limits from its response, so the Enterprise plan legitimately arrives with no `max_hosts` key at all.

Feature codes enforced today: `stacks`, `trivy`, `com0_alerts`, `api`, `rbac`, `audit_logs`, `update_check`, `volume_sizes`, `file_download`, `live_tuning`. Concretely: `stacks` gates the stack routes and the agent-side stack endpoints, `trivy` the scanner routes, `api` the API-key-scoped surface, `audit_logs` the activity log, `update_check` `POST /images/{id}/check-update`, `rbac` the non-admin role checks in `middleware.RequirePermission`, `com0_alerts` the Com0 delivery path in `internal/api/alerts.go`, `volume_sizes` the two `system/df` routes (Community never triggers the du/inspect scan and the Volumes page hides its SIZE column), `file_download` the container-file and volume download routes, and `live_tuning` the container limit-update routes behind the "Live Resource Tuning" button.

Codes that are **not** enforced by anything, and must not be sold as gates:

- `alerts` — webhook alert rules and channels work on every tier. Community gets them (see the README edition table); `com0_alerts` is the gated part.
- `multi_host` — the host count is enforced through the `max_hosts` limit, not this flag. Granting the flag changes nothing.
- `air_gapped` — no route or code path reads it, and it is *false* on Community and Pro while offline operation demonstrably works on all tiers (see [SECURITY.md](SECURITY.md#egress-exactly-what-talks-to-what)). Treat offline capability as a property of the software, not an entitlement.
- `health_recovery` — reserved; no auto-heal evaluator exists.
- `sso` — reserved; no OIDC/SAML/Keycloak login exists.

`health_recovery`, `sso` and `air_gapped` stay in `AllFeatureCodes` so the codes remain stable, and all three are accepted from a plan as harmless metadata, but none may appear in `DefaultFeatures` or in a plan's sellable benefits: charging for an entitlement that gates nothing is a refund waiting to happen. If you want `air_gapped` to mean something, either gate the license-validation call on it or drop it from the storefront. The authoritative list is `AllFeatureCodes` in [models/license.go](../backend/internal/models/license.go) and `licencia/conman-features.json`, which is the import payload for the Licencia app.

Limits enforced today: `max_hosts` only, checked when an agent registers or a host is added (`LicenseState.CanAddHost`). `max_users` and the `com0_messages` allowance ship on the plans as **commercial metadata the dashboard displays**, not enforcement: ConMan does not refuse the fourth user on Community and does not stop Com0 at 100 messages. Either enforce them or keep them out of the marketing copy - do not imply a hard wall that is not there.

Two feature codes are reserved and sold by no plan: `health_recovery` (no auto-heal evaluator) and `sso` (no OIDC/SAML/Keycloak login exists). Both stay in `AllFeatureCodes` so the codes are stable, and both are accepted from a plan as harmless metadata, but neither may appear in `DefaultFeatures` or in a plan's sellable benefits: charging for an entitlement that gates nothing is a refund waiting to happen.

**Published plans.** The live ConMan product has `community` (1 host, 3 users, 100 Com0 messages), `pro` (10 hosts, 25 users, 2 000 messages soft-limited) and `enterprise` published, with the entitlement matrix in `licencia/conman-plans.json`. Enterprise has *no* `max_hosts`/`max_users` rows on purpose - an omitted limit is how Licencia encodes unlimited, and a `0` there would mean the same thing. A plan must be published (`isPublic`) to appear in `GET /api/v1/license/plans`; unpublished or archived plans are skipped, and plans belonging to other Deziss products are filtered out because Licencia's `/plans` endpoint is tenant-wide, not product-scoped.

Apply or re-apply either payload with `licencia/apply-licencia-catalogue.ps1` (Licencia has no bulk importer). It creates missing feature keys and plans, then rewrites each plan's full entitlement set from the JSON, so editing a value and re-running is the whole procedure. It does not publish a plan unless you pass `-Publish`, because publishing puts the plan in the storefront.

**Which JSON goes into which Licencia dialog.** The app has import dialogs whose payloads look similar and are not interchangeable; the mismatch shows up as *"JSON must be an array of entitlements or an object with an `entitlements` array"*.

| Licencia dialog | File it wants | Envelope |
|---|---|---|
| Product → **Import Features** | `licencia/conman-features.json` | bare array, or `{"features": [ … ]}` |
| Plan → **Import Plan Entitlements** | `licencia/conman-plan-<slug>-entitlements.json` (one per plan, run `python licencia/gen-plan-imports.py` to regenerate) | bare array, or `{"entitlements": [ … ]}` |
| *(no dialog - script only)* | `licencia/conman-plans.json` | multi-plan source of truth |

Rows are keyed by `featureKey`, never by `featureId`; the import endpoint resolves the key against the product's features, which is what keeps these files portable if a plan is ever recreated. `conman-plans.json` therefore cannot be imported by the entitlement dialog - it describes three plans at once. Use the script for it, since it is also the only way to create plans and to **delete** an entitlement: both import endpoints upsert and never remove a row that is missing from the upload.

Both endpoints are reachable with the licence API key via the `x-api-key` header (the app's own session JWT also works; `Authorization: Bearer <api key>` is rejected), e.g. `POST /api/v1/products/<id>/features/import` and `POST /api/v1/plans/<id>/entitlements/import`. A round-trip of the checked-in files is a no-op: each returns `201` with `created:0, updated:<all rows>`.

**What happens when Licencia is unreachable.** Licence validation and licence *verdicts* are different things, and conflating them is how an outage turns paying customers into Community users:

| Licencia answer | ConMan behaviour |
|---|---|
| `503` with `Retry-After`, `5xx`, `429`, or no answer at all | Retried, then entitlements are frozen for a grace window. Nothing is downgraded. |
| `401`/`403` on the *server's* API key | Entitlements frozen in grace; the log names `LICENCIA_API_KEY`. The customer did nothing wrong. |
| `MAX_ACTIVATIONS_REACHED` | Tier preserved, `seat_blocked` set, dashboard offers **Reclaim Seat**, which re-claims this machine's seat instead of demoting. |
| `valid:false`, `REVOKED`, `EXPIRED`, `NOT_FOUND` | Real verdict: demote to Community immediately, no grace. |

The grace window is the `onlineGracePeriod` Licencia publishes for that licence, clamped to 24 hours - 14 days. Re-validation cadence comes from `checkInInterval`, clamped to 15 minutes - 24 hours.

**Offline operation.** With `LICENCIA_URL` unset, ConMan serves entitlements only from a lease it previously verified and can still verify locally against the tenant's published key, bound to this machine's hardware id and unexpired. A key that has never been validated grants nothing — the previous behaviour of granting Pro to any non-empty `LICENSE_KEY` made every paid feature free.

**Signature verification.** Every licensing response carries an HTTP Message Signature (`Licencia-Signature`) over a `Digest` of the body, signed with the tenant's Ed25519 key from `GET /api/v1/tenants/{slug}/keys`. ConMan recomputes the digest over the bytes it actually received and verifies the signature against a key it looked up by `kid` in the pinned key set — never against a key the response asks it to trust. The offline lease (`alg: EdDSA`, `typ: LEA`) is verified the same way, and its hardware claim must match this machine.

**Seats.** Activations are enforced by Licencia, not by ConMan. `GET /api/v1/license/seat` reads usage through the anonymous `validate-key` route, which answers from the key's own proof of possession and does **not** consume a seat, so the dashboard can show `1 / 1` without side effects.

---

## Notifications (Com0)

Alert channels deliver either through a plain webhook or through [Com0](https://com0.deziss.com), which fronts SMS, WhatsApp, Email, RCS, Voice, Push, Telegram, LINE, X DM, Discord DM, Slack DM, Instagram and Messenger behind one API.

- **Channels are named in uppercase.** `WHATSAPP`, `SMS`, `EMAIL`, ... The saved config keeps whatever the operator typed; it is normalised before sending, and `TestChannel` returns Com0's own validation message rather than a generic HTTP error, because `whatsapp` and `WHATSAPP` are not the same thing to Com0. `IN_APP` is deliberately absent: Com0 accepts it but has no dispatcher, so a message sent there is never delivered to anyone.
- **Sends are idempotent.** Each alert carries an `Idempotency-Key` derived from the rule, agent and firing, so an evaluator restart or a retried tick cannot double-message an operator.
- **Failures are classified.** `403` is a permanent policy gate on Com0's side (channel not enabled for the project, recipient not opted in, sender unverified) and is recorded, not retried. `429` is warmup or quota and stays pending for a later attempt. `5xx` and transport errors are retryable.
- **Delivery outcomes are stored.** `GET /api/v1/alerts/channels` carries the last outcome per channel, and `GET /api/v1/com0/deliveries` returns verified callbacks. Com0's API-key surface has no message read or status endpoint, so the send response and the signed webhook are the only sources of truth; without storing them, a dropped alert leaves nothing but a log line.
- **The receiver is signature-gated.** `POST /api/v1/webhooks/com0` verifies `Com0-Signature: t=<ts>,v1=<hmac_sha256(ts + "." + rawBody)>` with a ±5 minute window over the raw bytes, and is mounted only when `COM0_WEBHOOK_SECRET` is set. Replays of a delivery id update the existing row rather than growing the table. Registering the webhook with Com0 is a control-plane (JWT) operation an operator performs once per deployment.
- **Channel endpoints cannot redirect the credential.** A per-channel `endpoint` may point at a different path, but its scheme and host must match `COM0_API_URL`; otherwise editing one channel would be a way to send the project bearer token to an arbitrary host.

---

## Metrics Storage and Retention

Host and container metrics are stored by the server and back the history and
reports endpoints (see [API](API.md#reports-and-history)). These variables control
where they are stored and how long each tier is kept.

| Variable | Default | Description |
|----------|---------|-------------|
| `METRICS_BACKEND` | `sql` | Metrics store. `sql` keeps metrics in the configured SQL database (SQLite, PostgreSQL, or TimescaleDB). `clickhouse` stores them in ClickHouse; it needs `METRICS_DATABASE_DSN` set to a `clickhouse://` DSN (see below). |
| `METRICS_DATABASE_DSN` | *(empty)* | Optional separate database for metrics. For `sql`, a PostgreSQL/TimescaleDB DSN in the same format as `DATABASE_DSN` (see [PostgreSQL DSN Format](#postgresql-dsn-format)); not a SQLite path. For `clickhouse`, a ClickHouse DSN (below). Empty stores metrics in the main database (`sql` only). |
| `METRICS_RETENTION_RAW` | `7d` | How long raw samples are kept. Accepts `Nd` (days) or a Go duration such as `168h`. |
| `METRICS_RETENTION_5M` | `90d` | How long the 5-minute rollup tier is kept. Accepts `Nd` or a Go duration. |
| `METRICS_RETENTION_1H` | `400d` | How long the 1-hour rollup tier is kept. Accepts `Nd` or a Go duration. |

Notes:

- Raw retention (`METRICS_RETENTION_RAW`) governs raw samples. The 5-minute and
  1-hour rollup tiers are kept for their own retention windows.
- Image and container event history follows the 1-hour tier
  (`METRICS_RETENTION_1H`).

### ClickHouse metrics backend

Set `METRICS_BACKEND=clickhouse` and a DSN of the form:

```
clickhouse://USER:PASSWORD@HOST:9000/DATABASE
clickhouses://USER:PASSWORD@HOST:9440/DATABASE   # TLS
```

The bundled compose file has an optional `clickhouse` profile
(`docker compose --profile clickhouse up -d`) with a pinned
`clickhouse/clickhouse-server` image and low-memory overrides in
`deploy/clickhouse/config.d/`. Its defaults are `conman` / `conman`; change
`CLICKHOUSE_PASSWORD` for anything beyond a local trial.

How it stores data:

- Raw tables are `MergeTree` (`ReplacingMergeTree` for the tables with unique
  keys, which are read with `FINAL`), with a `TTL` per retention tier.
- The 5-minute and 1-hour rollups are `AggregatingMergeTree` tables fed by
  materialized views on insert, so no Go maintenance job computes them.
- Retention is enforced by `TTL` during merges, and `RunMaintenance` also
  deletes rows past retention so the cut-off is visible immediately.
- ClickHouse is Apache-2.0 licensed, so this backend works in every build.

### TimescaleDB (PostgreSQL metrics)

When the metrics database is TimescaleDB, the raw tables become hypertables
automatically. The rollups are still computed by the Go job on every backend.

On the **Timescale License** (`timescaledb.license = 'timescale'`), the server
also adds a compression policy (after one day, segmented by agent) and a
retention policy to each raw hypertable. Retention then runs as
`drop_chunks` in the maintenance job, with the Timescale background policy as
the backstop.

Licensing:

- Compression and retention policies are Timescale License **community**
  features. They are not part of the Apache-2.0 build. The `-oss` image
  (`timescaledb.license = 'apache'`) gets no policies. It keeps the Go
  retention job, which still works.
- Continuous aggregates are not used. The rollup tables are plain tables that
  the Go job writes on every backend, so a continuous aggregate would replace
  the table the job depends on.
- ClickHouse is Apache-2.0 and needs no special license handling.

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
| `CONMAN_TRIVY_OFFLINE` | `false` | Scan against the vulnerability database already in `conman-trivy-cache` and never download one. Set this on hosts with no egress, or every scan fails after burning the 3-minute timeout. Seed the database first — see [Scanning without a network](SECURITY.md#scanning-without-a-network) |
| `CONMAN_DATA_DIR` | `/var/lib/conman` (or `~/.config/conman`) | Persistent host directory for stacks, specs, and state storage |
| `CONMAN_IMPORT_ROOTS` | *(empty — stack storage root only)* | Path list of directories stack import may read from, and the allow-list for `file://` git repositories used as clone **or** push targets. Unset means only the agent's own stack storage root is importable. See [Stack Import and Export](#stack-import-and-export). |
| `CONMAN_STACK_PATH_MAPS` | *(empty)* | `HOST=AGENT` prefix pairs (comma or semicolon separated) telling the agent where host Compose project directories were mounted inside it. Only paths discovered from the runtime's Compose labels are translated. See [Which Stacks Have Editable Files](#which-stacks-have-editable-files). |

### Runtime Settings

| Variable | Default | Description |
|----------|---------|-------------|
| `RUNTIME_TYPE` | `auto` | Container runtime: `auto`, `docker`, `podman`, `kiri`, or `containerd` |
| `RUNTIME_SOCKET_PATH` | *(auto-detected)* | Path to the container runtime socket |
| `RUNTIME_USE_CLI` | `false` | Use CLI fallback instead of API (Podman rootless) |
| `CONTAINERD_NAMESPACE` | `default` | containerd namespace (`default`, `k8s.io`, etc.) |
| `CONTAINERD_NAMESPACES` | *(all)* | Comma-separated containerd namespaces to watch (`k8s.io,default`), or `*` to discover every namespace. Unset discovers all, skipping `moby` and `buildkit` when a Docker socket exists. Takes precedence over `CONTAINERD_NAMESPACE` |
| `CONTAINERD_FIFO_DIR` | `/run/containerd/fifo` | Directory for exec FIFOs. Must be shared with the host when the agent is containerized |
| `CONMAN_AGENT_LOG_DIR` | `/var/lib/conman-agent/logs` | Output directory of conman's `binary://` log driver (`<dir>/<namespace>/<id>.log`) |
| `CONMAN_AGENT_HOST_BIN_DIR` | *(unset)* | Host directory a containerized agent copies its binary into for containerd's log driver (default used when containerized: `/var/lib/conman-agent/bin`). Must be a host bind mount. Setting it also marks the agent as containerized |
| `NERDCTL_DATA_ROOT` | `/var/lib/nerdctl` | nerdctl data root. Volumes live under `<root>/<hash>/volumes/<namespace>/<name>/_data`, the layout nerdctl uses |
| `CNI_CONF_DIR` | `/etc/cni/net.d` | Directory of CNI conflists (`nerdctl-*.conflist`). Listing reads it, and network create and remove write into it |
| `BUILDKIT_SOCKET` | `/run/buildkit/buildkitd.sock` | BuildKit daemon socket the containerd agent prunes and measures its build cache through, with `buildctl`. A containerized agent needs the host socket mounted at this path; without the socket or the binary, `buildcache.prune` is reported unsupported |
| `K8S_CONTAINER_OPS` | `ops` | `ops` allows container operations on kubelet-owned containers. `observe` makes exec, start, stop, kill, restart, remove, pause and update return `501`; logs, stats and inspect stay available |
| `K8S_PROTECTED_NAMESPACES` | `kube-system` | Kubernetes namespaces whose containers cannot be stopped, killed or restarted through conman |
| `CLUSTER_NAME` | *(empty)* | Cluster label used to scope Kubernetes namespaces (`k8s/<cluster>/<namespace>`). Set it on every node of a cluster |

`CONTAINERD_NAMESPACE` (legacy, single namespace) is still read when
`CONTAINERD_NAMESPACES` is unset.

**Auto-detection order** (when `RUNTIME_TYPE=auto`):
1. `\\.\pipe\docker_engine` on Windows, `/var/run/docker.sock` elsewhere -- Docker
2. `/run/podman/podman.sock` -- Podman (rootful)
3. `$XDG_RUNTIME_DIR/podman/podman.sock` -- Podman (rootless)
4. `/run/kiri/docker.sock` or `$HOME/.kiri/run/docker.sock` -- Kiri (`\\.\pipe\kiri` on Windows)
5. `\\.\pipe\containerd-containerd` on Windows, `/run/containerd/containerd.sock`
   elsewhere, then `/run/k3s/containerd/containerd.sock` -- containerd
6. Fallback: Docker (default socket for the operating system)

Detection stats the raw filesystem or pipe name, but the endpoint it records is the
one the client dials, which on Windows is the `npipe://` URL form of the same pipe.
`RUNTIME_TYPE=docker` with no `RUNTIME_SOCKET_PATH` therefore resolves to
`npipe:////./pipe/docker_engine` on Windows and `unix:///var/run/docker.sock`
elsewhere; a `unix://` endpoint cannot be dialled on Windows at all.

**Kiri** speaks the Docker Engine API, so the agent reuses the Docker client and
only relabels the host: the badge says `kiri`, and Swarm capabilities are reported
as unavailable because Kiri has no Swarm. On Linux it is detected on its own socket;
on Windows on its named pipe. Kiri deliberately hands `\\.\pipe\docker_engine` back
to Docker Desktop, so that pipe is never probed for Kiri -- doing so would mislabel a
Docker Desktop host. Set `RUNTIME_TYPE=kiri` to force it; the socket then defaults to
`/run/kiri/docker.sock` (Linux) or `npipe:////./pipe/kiri` (Windows).

### Containerd Bootstrap Settings

These apply only to the *Install containerd* action and are **off by default** --
see [Installing containerd from conman](containerd-bootstrap.md) for what gets
downloaded, verified and written, and for what Windows can and cannot run.

| Variable | Default | Description |
|----------|---------|-------------|
| `CONMAN_CONTAINERD_BOOTSTRAP` | `false` | Required for the agent to install anything. Off by default because it is new egress and a new root-level write path |
| `CONMAN_OCI_ENGINE` | `auto` | OCI runtime engine to install when the host has none: `auto` (crun), `crun`, or `runc`. An unrecognised value is an error, not a silent fallback. Ignored on Windows, where no OCI engine has a Windows build |
| `CONMAN_BASE_IS_METAL` | *(unset)* | Forces the bare-metal verdict on a host conman cannot decide for itself. Needed on some Windows hosts, where no user-mode API answers the question. Unknown fails closed, so leaving it unset refuses the install |
| `CONMAN_SMOKE_IMAGE` | `docker.io/library/busybox:latest` on Linux, *(unset)* on Windows | Image used by the final `smoke` step, which proves a container actually starts. **Required on Windows**: a Windows container's base image must match the host OS build, so there is no safe default and the probe reports *not verified* rather than guessing. On Linux it also lets an air-gapped host point at an image in its own registry |

An engine already on `PATH` (from Docker, Podman, k3s or a distro package) is
reused rather than replaced, and a host whose `config.toml` already names a
runtime gets no engine installed and no runtime override at create time.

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
| `INSPECT_INTERVAL` | `60s` | Longest a cached container inspect result (restart count, exit code, OOM-killed, health, GPU request) is trusted. A container is also re-inspected when first seen, when its status changes and when an event arrives for it, so this only bounds staleness. Accepts Go durations. |
| `DISK_USAGE_INTERVAL` | `5m` | How often the agent runs the runtime's `system df` for volume sizes, per-image and per-container sizes and the build cache. It is expensive, so it is polled on its own timer and attached to one report per poll. Docker and Podman over their sockets; containerd measures snapshots, images, volumes and the BuildKit build cache (the build cache needs `buildctl` and `BUILDKIT_SOCKET`). Podman CLI mode never sends it. Accepts Go durations. |
| `COLLECT_GPU` | `auto` | NVIDIA GPU telemetry through `nvidia-smi`: `auto` collects only when `nvidia-smi` is found on the agent's `PATH`, `true` always tries (and logs once if it fails), `false` never does. See [GPU telemetry](#gpu-telemetry). |

These three feed the history and reports pages (see [Metrics Storage and Retention](#metrics-storage-and-retention)).

#### GPU telemetry

The agent runs `nvidia-smi` for host GPU utilisation, memory, temperature and power. For a container-based agent the NVIDIA Container Toolkit must be installed on the host and the agent container must be given the GPUs (`gpus: all` or a `deploy.resources.reservations.devices` entry with `driver: nvidia`); `docker-compose.agent.yml` has a commented example. A packaged (systemd) agent needs only the NVIDIA driver on the host.

Per-container GPU usage is attributed by matching `nvidia-smi` compute-process PIDs to each container's `top` output, which reports host PIDs, so the agent does **not** need `pid: host`. It needs a runtime that supports `top` (Docker, or Podman over its socket). On other runtimes, and for MIG or vGPU setups that expose no per-process data, only host-level GPU is reported.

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

## Which Stacks Have Editable Files

Reading or editing a stack's Compose manifest and `.env` (`GET` / `POST`
`/api/stacks/config` on the agent, `GET` / `POST
/api/v1/agents/{id}/stacks/{stackName}/config` through the server) works for a
file the **agent process can read** and for nothing else. ConMan resolves that
file in this order (`resolveStackDir` and `stackDirFromLabels`,
`agent/internal/agent/api.go`):

1. **The stack registry** (`.registry.json` inside the agent's stack storage
   root): every stack ConMan created, adopted or imported, mapped to the
   directory recorded for it.
2. **ConMan's managed stacks root**: `$CONMAN_DATA_DIR/stacks`,
   `/var/lib/conman/stacks` when the agent runs as root, `~/.config/conman/stacks`
   otherwise (`ResolveStorageDir`, `agent/internal/stack/storage.go`), with the
   legacy `/tmp/conman-stacks` still honoured. Stacks here are always editable —
   the agent wrote the files itself — which is why the shipped Compose files back
   this root with a volume (`conman_stack_data:/var/lib/conman`,
   `conman_agent_stacks:/var/lib/conman`) so an edit survives a container
   recreate.
3. **The runtime's own Compose labels** on the project's containers:
   `com.docker.compose.project.working_dir`, falling back to the directory of
   `com.docker.compose.project.config_files`. This is what makes a stack brought
   up natively with `docker compose up` — never created through ConMan, so in
   neither the registry nor managed storage — editable at all: the engine has
   already recorded where the files live. Both `/` and `\` spellings resolve, so
   a Windows engine reporting `C:\proj\docker-compose.yml` yields `C:\proj`.

A save from the UI always converges through ConMan's managed storage
(`/var/lib/conman/stacks/{stackName}` — see
[API Reference](API.md#post-agentsidstacksstacknameconfig)) and then records the
stack in the registry, so the first edit turns a discovered stack into a
registry-managed one; the project's original directory keeps its own files
untouched.

### The agent must be able to read the project directory

Step 3 is conditional: a directory the engine reports is used **only if this
process can actually read it**. Those two things differ routinely. The engine
spells paths the way its own host does, so a containerised agent that has not
been mounted onto the compose project's directory gets a perfectly real path it
cannot open, and a stack that shows up in the list with containers, images and
logs refuses to open its config.

**A containerised agent sees exactly what you bind-mount into it — nothing else
on the host.** Running the agent as a host binary or systemd service (the
`.deb`/`.rpm` installation) needs no mounts at all: it already shares the host
filesystem with the engine.

### Bind-mounting a project directory into the agent

Mount the project directory at the **same path the engine reported**, because
that is the path the agent then stats. Take it verbatim from the error message
described below.

```yaml
# Linux host: the compose project lives at /srv/deployments/grafana
services:
  conman-agent:
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      # Same path inside and outside, so the engine's answer is usable as-is
      - /srv/deployments/grafana:/srv/deployments/grafana
      # Inspect-only? Mount it read-only — the UI can then open the files but
      # saving from them fails, which is the point:
      # - /srv/deployments/grafana:/srv/deployments/grafana:ro
      # Several projects under one parent? Mount the parent so all of them
      # resolve without editing this file per stack:
      # - /srv/deployments:/srv/deployments
```

```yaml
# Windows host (Docker Desktop / a Windows engine)
services:
  conman-agent:
    volumes:
      - C:\Users\ops\projects\grafana:C:\Users\ops\projects\grafana
      # Under Docker Desktop with Linux containers, the labels often carry the
      # VM's own spelling rather than a drive letter. Mount whatever the error
      # message printed, at that exact path:
      # - /run/desktop/mnt/host/c/Users/ops/projects/grafana:/run/desktop/mnt/host/c/Users/ops/projects/grafana
      # - C:\Users\ops\projects\grafana:C:\Users\ops\projects\grafana:ro
```

The mount is a plain bind mount of a host directory; the `:ro` suffix is
Compose's read-only flag. Both forms persist nothing — they expose files that
already exist on the host. Do **not** confuse them with the named volumes backing
the managed stacks root, which store ConMan's own copies.

### `CONMAN_STACK_PATH_MAPS`

Mounting at the same path is the simplest option, but sometimes it is not
possible: a Windows engine reports `C:\Users\ops\projects\grafana`, which cannot
be a path inside a Linux container, and a single agent that serves several
projects may prefer to mount them all under one directory. `CONMAN_STACK_PATH_MAPS`
tells the agent how the two spellings relate:

```yaml
services:
  conman-agent:
    volumes:
      # Several host projects gathered under one directory in the container
      - C:\Users\ops\projects:/stacks
    environment:
      # How the engine spells a directory = where it was mounted
      - CONMAN_STACK_PATH_MAPS=C:\Users\ops\projects=/stacks
```

An agent that also keeps its legacy managed root somewhere else can carry both
mappings at once:

```yaml
CONMAN_STACK_PATH_MAPS=/tmp/conman-stacks=/stacks,C:\Users\ops\projects=/stacks
```

- Pairs are separated by `,` or `;`; entries without `=` are logged and ignored.
- The **longest** matching prefix wins, so a specific project can override its
  parent directory.
- The engine's separators and drive-letter case are folded before comparison, so
  `C:\proj`, `c:/proj` and `C:/proj` all match the same entry. Case **inside** the
  rest of the path is preserved, because a Linux engine treats `Proj` and `proj`
  as different directories.
- A prefix must match at a directory boundary: `C:\proj` matches
  `C:\proj\web` but not `C:\project\web`.
- Only label-discovered paths are translated. Directories the agent recorded
  itself (its managed storage and the registry) are already in its own terms.

The manifest itself is translated by the same rule, which matters because a
project may use any file name: the engine reports the exact file it started
(`docker-compose.simple.yml`, `docker-compose.prod.yml`), and ConMan shows that
file rather than guessing from a list of common names.

### "lives in <path> on the Docker host, which this agent cannot read"

When the config endpoint answers:

```
Stack "grafana" lives in /home/ops/grafana on the Docker host, which this agent
cannot read. Mount that directory into the agent container to edit this stack's
files.
```

it means the agent found the stack — the labels named its directory — but that
directory does not exist *inside the agent's own filesystem view*. It is not a
permissions error and not a missing stack. `404`, with two fixes:

- **Bind-mount the path**, exactly as the message spells it, into the agent
  container (see above). Add one line per project, or one for their parent
  directory, then recreate the agent (`docker compose up -d conman-agent`).
- **Run the agent on the host filesystem** — the packaged `.deb`/`.rpm` agent, or
  the binary with `RUNTIME_SOCKET_PATH` pointed at the engine socket. No mounts
  are needed, and no path mismatch can arise, because agent and engine now see
  the same filesystem.

An unreadable mount (wrong SELinux/AppArmor label, a root-owned directory the
agent user cannot traverse) looks identical from the UI: the agent can only tell
whether `os.Stat` on the directory succeeds. Check it from inside the container:

```bash
docker compose -f docker-compose.agent.yml exec conman-agent ls -la /srv/deployments/grafana
```

If that lists the compose file, the config endpoint will open it; if it does not,
no amount of clicking in the dashboard will.

---

## Custom Files and Directories in a Stack

A Compose project is rarely only `docker-compose.yml` and `.env`: it bind mounts
`nginx/nginx.conf`, a `certs/` directory, a `seed/init.sql`. Those files can now
travel with the stack. Send them as `extra_files` on a deploy or a reconfigure
and delete them with `remove_files`; `GET .../config` lists what is there and
`GET .../config/file` reads one. The routes, request bodies and status codes are
in [API Reference](API.md#post-agentsidstacks).

Before this, the deploy and config editors could only ever write the compose
manifest and `.env`, so a stack created in the UI deployed into a directory that
was missing the files its own `volumes:` referenced. Docker answers a missing
bind-mount source by creating an empty directory, so the deploy *succeeded* and
the container failed later with something like "is a directory". The Deploy
dialog now warns when the manifest mounts `./something` and no file was supplied.

Everything below is enforced by the agent (`agent/internal/stack/extra_files.go`),
not just by the browser. The Deploy dialog's **Configuration files** area and the
**Stack Files** tab of the stack config editor (add file, add directory, edit
contents lazily, rename, mark for removal, with the number of pending changes
shown on the tab before you save) mirror these rules, so a typo is reported while
you type instead of after a round trip that fails and rolls the deploy back. An
agent too old to support the feature has no `capabilities.extra_files` flag; the
config tab then stays read-only and says so rather than collecting input that
would be silently dropped.

### Paths, and what you may not manage

Paths are slash-separated and **relative to the stack directory**, so the bind
mount `./nginx/nginx.conf` is `nginx/nginx.conf` in the API. They are confined to
that directory: parent traversal, absolute paths, drive-qualified paths and NUL
bytes are refused with `400`, never sanitised. Parent directories are created as
needed. Backslashes are rejected rather than translated, because a path written
one way cannot then be misread by the other platform. **Symlinks are never
written through, followed, or listed** - a link in a stack directory would
otherwise be a way to read or overwrite anything the agent process can reach,
which is usually root.

Two families of paths are excluded, and the exclusion list is the same one the
import/export filters use, so the UI's list and the write path agree on what "a
custom file" means:

| Excluded | Why |
|---|---|
| `.env`, `docker-compose.yml`, `docker-compose.yaml`, `compose.yml`, `compose.yaml` | Engine-owned. Each has its own field in the request and its own editor tab; a generic write would fight with the writer that owns it. |
| `.conman.spec.json`, `.conman.import.json`, `*.bak`, `*.tmp` | Agent bookkeeping - and `.env.bak` is a snapshot of the previous `.env`. |
| `.git`, `node_modules`, `__pycache__`, `.venv`, `venv`, `.idea`, `.vscode`, `.next`, `.terraform`, `.pytest_cache`, `.mypy_cache`, `.ruff_cache`, `.DS_Store`, `Thumbs.db`, `desktop.ini` | Not part of a definition. `dist/` and `vendor/` are **kept**, because for some stacks they are genuine build inputs. |

The engine-owned names match the **whole** relative path, not the base name:
`nginx/conf.d/docker-compose.yml` is just a file and is perfectly editable.

The stack directory has to be readable **and writable** by the agent, which is
the same mount requirement described in
[Which Stacks Have Editable Files](#which-stacks-have-editable-files). If the
agent can stat the directory but not write it, the deploy fails when the files
are written, and the rollback puts the directory back exactly as it was.

### Limits

Not configurable, and inherited from the import ceilings because a stack
definition is a handful of text files - anything approaching these numbers is a
mistake or an attack, not a config file:

| Limit | Value |
|---|---|
| One file | 8 MiB (`MaxExtraFileBytes`) |
| All files in one request | 64 MiB (`MaxExtraTotalBytes`) |
| Entries in one request (writes **plus** removals) | 2 000 (`MaxExtraFileCount`) |
| Inventory per stack | Also 2 000 entries. Past that the agent stops walking, logs a truncation error and still answers with the partial list, so the response itself carries no truncation flag |

`mode` is an octal string such as `"0644"` (`0755` for a directory by default),
capped at `0777`: a mode that sets setuid, setgid or sticky is refused, since
those bits on a file written from a web request have no legitimate use. The mode
is applied on Linux; on Windows it is effectively ignored, because POSIX
permission bits are not representable there.

A file containing a NUL byte, or that is not valid UTF-8, is reported
`binary: true` with no content and is not offered for editing. The UTF-8 rule is
not decoration: a NUL probe alone lets a UTF-16 asset through, and re-saving it
as UTF-8 corrupts every non-ASCII byte invisibly.

### Writes are transactional, and joined to the deploy rollback

Files are staged **before** the deploy starts. If writing the configuration
fails, or `docker compose up` fails, every write, every created directory
(including the parent directories created implicitly for a nested path), every
removed file and every removed directory is undone - and for a brand-new stack,
the stack directory itself is removed again while it is empty. A failed deploy
leaves the stack directory exactly as it found it, with no half-applied tree that
was never successfully deployed. Removals are renamed aside rather than deleted,
which is what makes restoring a removed directory exact, modes and empty
subdirectories included. The staging area sits *beside* the stack directory, so an
in-flight transaction is invisible to Compose, to the file list and to an export.

Because a changed file rewrites its bytes and therefore its mtime, Compose
recreates the container that mounts it. For that reason the UI sends **only the
files that actually changed**: a file the inventory listed but nobody opened is
never resent, and an untouched file keeps its mtime. Both fields are additive -
the agent writes and deletes exactly the paths you list - so leaving a file out of
a request is what "do not touch it" means. There is no "replace the whole tree"
mode; `extra_files` never means "delete everything else".

Renaming a file is therefore **a removal of the old path plus a write of the new
one**. The editor does this for you when you edit the path of an existing file. If
you script the API and send only the new path, the old copy stays on disk as a
ghost that reappears in the list on the next reconcile, and any bind mount naming
it still resolves.

An agent older than this feature answers `GET .../config` without the `files` or
`capabilities` keys and quietly ignores `extra_files` and `remove_files`, so the
operator's files would vanish with no error at all. That is what
`capabilities: {"extra_files": true}` exists for: a client checks it before
offering the files for editing.

### The engine has to see the files too

Writing a file into the stack directory is only half of a bind mount. Compose
resolves `./nginx/nginx.conf` against the project directory and hands the
resulting **absolute path** to the Docker engine, so the engine must be able to
read that same path. When the agent runs in a container, the managed stack root
has to be mounted at an identical path on the engine - a named volume attached to
the agent alone is not enough.

The symptom of getting this wrong is easy to misread, because Docker does not
complain about a missing bind-mount source: it creates an empty **directory**
there and mounts that. A file mount then fails with
`not a directory: Are you trying to mount a directory onto a file (or
vice-versa)?`, and a directory mount "succeeds" while shadowing whatever the image
shipped. Both mean the engine could not see what the agent wrote, not that the
file is missing. The [path mapping rules](#the-agent-must-be-able-to-read-the-project-directory)
apply in this direction too: the storage root the agent writes (`CONMAN_DATA_DIR`,
default `/var/lib/conman/stacks`) must exist at the same path on the host that
runs the engine.

---

## Stack Import and Export

Stack import (`.zip`, on-host folder, or git repository) and export (zip
download, or push to a git remote) run on the **agent**, so the knobs below are
agent-side even though the dashboard drives them through the server. The routes
are in [API Reference — Import and export](API.md#import-and-export).

### `CONMAN_IMPORT_ROOTS`

```bash
# Linux / containers — colon separated
CONMAN_IMPORT_ROOTS=/srv/deployments:/opt/stacks

# Windows — semicolon separated
CONMAN_IMPORT_ROOTS=D:\deployments;D:\stacks
```

The directories a client may import **from**, and the allow-list for `file://`
git repositories — both cloned **and** pushed to. Split with `filepath.SplitList`,
so the separator is `:` on Linux/containers and `;` on Windows — a `:`-joined list
pasted into a Windows agent parses as one bogus path. Each entry is made absolute
and symlinks are resolved, so an entry cannot be a link out of the intended tree.

| Setting | Effect |
|---|---|
| **Unset, or blank/whitespace** (default) | Only the agent's own stack storage root (`$CONMAN_DATA_DIR/stacks`, `/var/lib/conman/stacks` as root, `~/.config/conman/stacks` otherwise) is importable, and it is the only root a `file://` clone or push target may sit inside. Directory import from anywhere else fails with *"outside the allowed import roots"*. |
| **Set to a path list** | Those roots, **plus nothing implicit** — add the stack storage root too if you want "duplicate this stack" to keep working. |
| **Set to separators only** (e.g. `;;`) | Refused at request time as `CONMAN_IMPORT_ROOTS is set but contains no usable path`, rather than silently falling back to "everything". |

The default is deliberately not "anything on this host": directory import with
no allow-list is a way to copy `/etc` into a stack and then download the stack
back out. The storage root is trusted by default because the agent wrote it
itself, which is what lets an existing stack be re-imported with zero
configuration.

The same roots gate `file://` git repositories in **both** directions: a `file://`
URL to clone, and a `file://` URL to push to, must resolve inside one of them
(`"file:// repository %s is outside the allowed import roots"`). Since an
unconfigured agent still passes its own stack storage root, an unset
`CONMAN_IMPORT_ROOTS` means a `file://` remote has to live inside
`.../conman/stacks` to be reachable at all; the engine refuses `file://` outright
(`"file:// repositories are disabled; only http(s), ssh and git URLs are accepted"`)
when it is handed no roots. Everything else about git URLs is independent of this
variable — `http(s)://`, `ssh://`, `git://` and scp-style `git@host:org/repo.git`
are always available and always subject to the agent's own egress rules.

### Multi-file Compose projects

A project split across `docker-compose.yml` + `docker-compose.override.yml` +
`docker-compose.prod.yml` imports as one stack, with the extra definitions kept
as real Compose `-f` files rather than being merged or flattened. Pick the base
definition in the preview and tick the overrides to carry; the dashboard shows the
exact command that will run so the merge order is visible, because Compose merges
`-f` left to right and later files win.

Whatever you choose is recorded in the stack's `.conman.import.json`, and every
later operation — `up`, `restart`, `down`, and saving the config — uses that same
recorded set. This matters for names Compose would not find on its own: a file
called `prod.yml` is never auto-discovered, so before the set was recorded and
replayed, an imported override sat on disk and was silently not deployed. The
stack that came up was not the stack you imported.

An override that has been deleted since the import is skipped with a warning
rather than failing the deploy, and the file set that was actually applied is
returned in the reconcile response's `compose_files`.

### Import and export take time

A git clone or a large archive runs for minutes, which is normal. The budgets are
set decreasing on purpose so the layer nearest the work reports the failure:

```
browser 180s  >  control plane 165s  >  agent proxy 150s  >  agent git 120s
```

If you front ConMan with your own reverse proxy, its own read/send timeout has to
exceed 180s or it will abort the request first and the dashboard will report a
generic gateway error for an import that the agent is still running happily. The
same applies to any ingress timeout on the download path. Ordinary dashboard calls
keep a 30s budget, so a wedged agent still fails fast everywhere else.

### Export environment policies

Chosen per export (`env=` on the archive endpoints, `include_env` on the git
push). The default is the most conservative because an export is something
operators email around, attach to tickets and push to repositories.

| Policy | `.env` | `.env.example` | Use |
|---|---|---|---|
| `exclude` (default) | Omitted | Generated with the key names and empty values | Sharing a definition |
| `names` | Omitted | Generated with the key names and empty values | Documenting what a stack needs |
| `include` | Copied verbatim | Left as in the source | Migration, when the values must travel |

`exclude` and `names` produce the same archive today — `names` exists so a caller
can state the intent — and both drop comments from the source `.env` when
generating the example, since a comment line can itself carry a value.
`GET .../export/summary` returns `env_keys` (names only, never values) under any
policy, which is how the dashboard lists exactly what an `include` would carry
before confirming it.

Also excluded from every export — **including `include`** — is the agent's own
bookkeeping, classified by `IsInternalStackFile` in `agent/internal/stack/safepath.go`:

| Excluded | Why |
|---|---|
| `.conman.spec.json` | Stores a config hash that is meaningless on another host, and is rewritten by the config editor on every edit |
| `.conman.import.json` | Provenance of *this* host's import (source URL, ref, commit); a private internal record, not part of the stack |
| `*.bak` | Snapshots taken before deploys and replaces — which includes `.env.bak`, a **copy of the previous `.env`**. Shipping it would leak the secret through the very policy written to stop that |
| `*.tmp` | Partial writes |
| Symlinks, `.git`, `node_modules` and other junk paths, `<name>.replacing` | Not part of the definition, or scratch from an interrupted replace |

`include` copies the *current* `.env` verbatim; it deliberately does not revive the
backups, because "include the environment" never means "include every secret this
stack has ever had". `.env.production`, `.env.local` and `.env.example` are **kept**
under every policy — they are real `env_file:` inputs a stack needs to run.

### Import limits

Not configurable, and deliberately small — a stack definition is a handful of
YAML files and a `.env`, so anything approaching these numbers is a mistake or an
attack:

| Limit | Value |
|---|---|
| Entries per archive | 2 000 |
| One extracted file | 8 MiB |
| Total extracted tree | 64 MiB |
| Declared-vs-compressed ratio | 200:1 (a zip bomb, rejected before extraction) |
| Archive upload body | 80 MiB |
| Concurrent pending previews | 32 (`"too many pending imports"`) |

Symlink, device and FIFO archive members are refused rather than sanitised, and
the size caps are re-applied to bytes actually read so a lying header cannot buy
extra disk. Junk paths (`.git`, `node_modules`, `__pycache__`, `.venv`, `venv`,
`.idea`, `.vscode`, `.next`, `.terraform`, `.pytest_cache`, `.mypy_cache`,
`.ruff_cache`, `.DS_Store`, `Thumbs.db`, `desktop.ini`) are skipped; `dist/` and
`vendor/` are **kept**, because for some stacks they are genuine build inputs.

### Preview expiry

A preview is a real extracted tree held under its `import_id` for **30 minutes**
(`StagingTTL`), swept every 5 minutes, and consuming one of the 32 available
slots. Committing consumes it. The registry is in-memory, so **an agent restart
invalidates every outstanding preview** — committing then returns `410 Gone` and
the preview must be re-run. Nothing sensitive is persisted to make that
impossible.

Because the bookkeeping is in-memory while the tree is on disk, the trees cannot
be left behind: dropping or expiring an entry removes everything under its
temporary root (for a git preview that root is the clone, not just the extracted
subdirectory), and `NewStagingStore` sweeps leftover `conman-stack-stage-*` and
`conman-stack-git-*` directories older than `StagingTTL` when the agent starts, so
a crash or an upgrade cannot leave a stack's files — possibly its `.env` — in
`/tmp` forever. Trees newer than that are left alone, since another process may
hold a preview that is still commitable.

### git behaviour and caveats

Cloning and pushing are done by go-git (`agent/internal/stack/gitrepo.go`), which
implements the `http(s)://`, `ssh://` and `git://` transports in pure Go. The one
exception is `file://`: that transport shells out to the real git binary, so the
agent runtime image installs `git` alongside the `docker-cli` it already needs. If
you build your own minimal agent image without it, `file://` imports and pushes
fail with `exec: "git": executable file not found in $PATH` — every other scheme
still works. Practical consequences:

- **Clones are shallow.** The HTTP API always clones at depth 1, single branch,
  submodules not fetched; `CloneTo`'s depth option is capped at 50 for
  programmatic callers. `.git` is deleted from the result: an imported stack is a
  deployment, not a checkout, and carrying history in would put it in the build
  context and in every backup.
- **A `ref` is tried as a branch, then as a tag.** A ref that matches neither
  fails naming the ref, rather than silently importing the default branch.
- **Pushes never touch the live stack directory.** The commit is built in a
  scratch clone, so a failed push cannot leave the running stack holding a
  `.git` tree. Existing remote history is kept and one commit is added; an empty
  remote gets an initial commit, and so does a branch that does not exist yet, so
  pushing to `ref=release/v1` creates that branch (like `git push -u origin`). A
  stack whose files already match the remote is not an error: the endpoint answers
  `200 {"status":"unchanged","commit":""}` and the dashboard says there was nothing
  to publish. A rejected non-fast-forward is reported (`409`) instead of
  overwritten unless `force` is set; because the commit is built on a fresh clone
  of the branch, that only happens if something pushed in between.
- **A push publishes the filtered tree.** `.env`, `*.bak`, `*.tmp`,
  `.conman.spec.json` and `.conman.import.json` are removed before the copy under
  every policy, and the same filter removes them from the remote on the next
  publish. With `include_env` you are publishing the live `.env` to that remote —
  and git history is permanent, so a secret pushed once stays there.
- **Every git operation is bounded by a 120-second timeout**
  (`DefaultGitTimeout`). A timed-out clone returns promptly but the underlying
  goroutine cannot be cancelled; it is left writing into a deleted directory.
- **`file://` is allow-listed for clone *and* push.** `CONMAN_IMPORT_ROOTS`
  restricts which `file://` repositories may be cloned **and** which may be used
  as a push target — `PushDir` runs the same check as `CloneTo`, because pushing
  to an arbitrary host path would overwrite a repository the operator never
  agreed to publish. Since an unconfigured agent only supplies its own stack
  storage root, there is no "any path this user can reach" fallback in either
  direction.
- **ssh host keys are not verified.** `ssh://` remotes authenticate with your
  key and the channel stays encrypted, but there is no host-key pinning and no
  known_hosts: a containerised agent has no interactive way to confirm a
  fingerprint on first contact, so an on-path attacker could impersonate the git
  host. **Prefer `https://` with a scoped, short-lived token.** If you must use
  ssh, restrict the key to the single repository you intend to reach.
- **Credentials are per-request and ephemeral.** `username`/`password` (http
  basic or token — an empty username becomes `git`, which is what GitHub, GitLab
  and Gitea expect for token auth) or `private_key`/`passphrase` (ssh) are read
  from the request body, cleared as soon as the clone returns, never stored,
  never echoed back, and kept out of logs and provenance by `GitAuth.String()`
  and URL redaction. A URL with credentials embedded in it is rejected outright.
  DSA keys are refused; use ed25519 or RSA.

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
