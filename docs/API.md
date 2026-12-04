# API Reference

Base URL: `/api/v1`

## Authentication

All protected endpoints require one of:
- **JWT Token**: `Authorization: Bearer <token>` (obtained from login)
- **API Key**: `X-API-Key: <key>` (generated in profile)
- **Master Key**: `X-Master-Key: <key>` (configured in server env)

Agent endpoints require:
- **Agent Token**: `X-Agent-Token: <token>` (must match server's `AGENT_TOKEN`)

Agent scrape destinations must use HTTP or HTTPS and match the server's
`AGENT_SCRAPE_ALLOWLIST`. HTTPS is certificate-verified; private HTTP requires
the explicit `AGENT_ALLOW_INSECURE_HTTP=true` setting.

JWTs arrive in an `Authorization: Bearer` header or the `?token=` query
parameter — but the query parameter is only honoured on requests whose
`Upgrade: websocket` header marks a genuine WebSocket handshake, because browsers
cannot set headers on a handshake. Any other request must use the header, so
tokens stop leaking into access logs, browser history and `Referer`. (`X-API-Key`
and `X-Master-Key` are separate credential types, checked before the JWT path;
`X-Master-Key` also gates `/metrics` and `/health` detail below.)

Authorization is enforced per route group with Casbin RBAC (`<object>:<action>`,
e.g. `containers:read`, `stacks:write`). Secret-bearing reads use their own
object, `stacks_secrets:read`, which the built-in `viewer` role does not have;
only `admin` is granted it by default.

---

## Auth

### POST /auth/login

Login with email and password. Note: the request field is named `username`
but holds the user's email address.

**Request:**
```json
{
    "username": "admin@example.com",
    "password": "<the ADMIN_PASSWORD set during first startup>"
}
```

**Response (200):**
```json
{
    "access_token": "eyJhbGciOiJIUzI1NiIs...",
    "token_type": "bearer"
}
```

The JWT payload carries `sub` (user ID), `email`, `name`, `role`, and `exp`
(24h). There is no separate `user` object in the response and no refresh
token — decode the JWT client-side if you need those fields. Tokens are verified
with `HS256` only; a token asserting another algorithm (e.g. `none`, `RS256`) is
rejected before its signature is considered.

**Response (429):** this endpoint is rate limited per source IP — roughly one
login every two seconds, with a burst of 10 — and replies with `Retry-After: 30`
and `{"error":"Too many requests"}` once the budget is spent. Unknown accounts
cost the same time as wrong passwords (a bcrypt comparison runs either way), so
timing does not reveal whether an address is registered.

> [!NOTE]
> The limiter keys on the TCP source address and ignores `X-Forwarded-For`,
> because the server has no trusted-proxy list; trusting the header would let an
> attacker start a fresh bucket per request. Behind Kong, nginx, or another
> proxy, all logins share one bucket, so enforce the per-client throttle at the
> proxy.

---

## Health & Monitoring

### GET /api/v1/health

Liveness check, reachable without credentials. The *reason* a subsystem is down
is not: failing checks are reported to loopback callers or requests carrying a
valid `X-Master-Key` only, because those strings used to echo raw database driver
and DSN error text.

**Response (200), authenticated or loopback:**
```json
{
    "status": "healthy",
    "checks": {
        "database": "ok",
        "docker": "ok"
    }
}
```

Status values: `healthy`, `degraded` (Docker unreachable), `unhealthy` (database
down, returns 503). A subsystem that is working always appears in `checks` with
`"ok"`. A failing one is announced only through `status` for anonymous callers —
the entry that explains why is present only for loopback or `X-Master-Key`
requests. Compose/Docker healthchecks running on `localhost` keep the full view.

### GET /metrics

Prometheus-format metrics endpoint. Not public by default: loopback requests and
requests with a valid `X-Master-Key` are served, everything else receives `403`
with `metrics require loopback or X-Master-Key`. Set `METRICS_PUBLIC=true` to
serve it anonymously (a startup warning is logged) — only do that when the port
is not routable, since these series describe your fleet's shape.

Metrics exposed:
- `conman_http_requests_total{method, path, status}`
- `conman_http_request_duration_seconds{method, path}`
- `conman_agents_total{status}`
- `conman_containers_total`
- `conman_report_ingest_total`
- `conman_report_ingest_errors_total`
- `conman_websocket_connections`

---

## Agents (Multi-Host)

### GET /agents

List all registered agents.

**Query Parameters:**
- `tag` -- Filter by tag (e.g., `?tag=production`)
- `runtime` -- Filter by runtime type (e.g., `?runtime=containerd`)

**Response (200):**
```json
[
    {
        "id": "abc-123-...",
        "name": "prod-host-01",
        "host_info": {
            "hostname": "prod-host-01",
            "os": "Ubuntu 22.04",
            "runtime_type": "docker",
            "runtime_version": "26.0.0",
            "cpus": 4,
            "memory_total": 8589934592
        },
        "status": "healthy",
        "runtime_type": "docker",
        "last_heartbeat": "2026-04-08T10:00:00Z",
        "containers": [...],
        "images": [...]
    }
]
```

### GET /agents/{id}

Get a specific agent with full state (containers, images, networks, volumes, metrics).
Agent access tokens and other registration secrets are not returned.

### DELETE /agents/{id}

Remove an agent registration.

### PUT /agents/{id}/tags

Update tags for an agent.

**Request:**
```json
{
    "tags": ["production", "us-east", "gpu"]
}
```

### GET /agents/{id}/containers

List containers on a specific agent.

### GET /agents/{id}/images

List images on a specific agent.

### GET /agents/{id}/networks

List networks on a specific agent.

### GET /agents/{id}/volumes

List volumes on a specific agent.

### GET /agents/{id}/containers/{containerId}/exec

WebSocket endpoint. Proxied interactive terminal to a container on a remote agent.

### GET /agents/{id}/containers/{containerId}/logs

WebSocket endpoint. Proxied log streaming from a container on a remote agent.

### GET /agents/{id}/containers/{containerId}/stats

WebSocket endpoint. Proxied real-time stats from a container on a remote agent.

### POST /agents/{id}/containers/{containerId}/start|stop|restart

Container lifecycle operations proxied to a remote agent.

### POST /agents/{id}/containers/{containerId}/adopt-stack

Reverse-engineers a running standalone container into an idiomatic Compose manifest (`docker-compose.yml`) and environment map (`.env`), persisting it to host storage (`/var/lib/conman/stacks/<name>`).

### DELETE /agents/{id}/containers/{containerId}

Remove a container on a remote agent.

### POST /agents/{id}/images/pull

Pull an image on a remote agent.

### DELETE /agents/{id}/images/{imageId}

Remove an image on a remote agent.

### GET /agents/{id}/system/df

Get disk usage information from a remote agent.

---

## Containers (Local Docker)

### GET /docker/containers

List containers on the local Docker daemon.

### GET /docker/containers/{id}

Inspect a local container.

### POST /docker/containers/{id}/start|stop|pause|unpause|restart

Container lifecycle operations.

### DELETE /docker/containers/{id}

Remove a local container.

### GET /docker/containers/{id}/exec

WebSocket endpoint. Interactive terminal session.

### GET /docker/containers/{id}/logs

WebSocket endpoint. Real-time log streaming.

### GET /docker/containers/{id}/stats

WebSocket endpoint. Real-time CPU/memory/network stats.

### GET /docker/containers/{id}/files

List files inside a container.

### GET /docker/containers/{id}/files/download

Download a file from a container.

---

## Images

### GET /docker/images

List all images.

### GET /docker/images/{id}

Inspect an image.

### POST /docker/images/pull

Pull an image.

**Request:**
```json
{
    "image": "nginx:latest"
}
```

### DELETE /docker/images/{id}

Remove an image.

### GET /docker/images/{id}/check-update

Check if an image has updates available.

### POST /docker/prune/images

Remove unused images.

---

## Networks

### GET /docker/networks

List all networks.

### POST /docker/networks

Create a network.

### DELETE /docker/networks/{id}

Remove a network.

### POST /docker/networks/{id}/duplicate

Duplicate a network configuration.

### POST /docker/networks/{id}/connect

Connect a container to a network.

### POST /docker/networks/{id}/disconnect

Disconnect a container from a network.

---

## Volumes

### GET /docker/volumes

List all volumes.

### POST /docker/volumes

Create a volume.

### DELETE /docker/volumes/{name}

Remove a volume.

### POST /docker/volumes/prune

Remove unused volumes.

### POST /docker/volumes/{name}/browse

Browse volume contents.

---

## Stacks (Docker Compose)

### GET /stacks

List all stacks.

### POST /stacks

Create and deploy a stack.

**Request:**
```json
{
    "name": "my-stack",
    "compose_content": "version: '3'\nservices:\n  web:\n    image: nginx",
    "env_content": ""
}
```

`POST /stacks` returns a `webhook_secret` field once, in this response only
— it is never included in `GET /stacks`, `GET /stacks/{id}`, or any other
read. Save it immediately; regenerate via `POST /stacks/{id}/webhook-secret`
if lost (invalidates the old one).

Stack names must match `^[a-z0-9][a-z0-9_-]{0,62}$` (used as a filesystem
directory component) — anything else is rejected with 400.

### GET /stacks/{id}

Get stack details. The response omits `.env` content.

### GET /stacks/{id}/environment

Retrieve a stack's stored `.env` content. Because these values are routinely
database passwords and API tokens, they are not part of `GET /stacks` or
`GET /stacks/{id}`; this dedicated endpoint carries them and requires the separate
`stacks_secrets:read` permission, which the built-in `viewer` role does not have
(administrators get it by default). Treat the response as secret material.

**Response (200):**
```json
{
    "env_content": "POSTGRES_PASSWORD=...\n"
}
```

### GET /agents/{id}/stacks/{stackName}/config

Get live Compose manifest, `.env` file content, and parsed key-value variables
from the agent host. Requires the `stacks_secrets:read` permission, since the
payload includes the live `.env`.

### POST /agents/{id}/stacks/{stackName}/config

Atomically converges running stack configuration.
Validates Compose YAML syntax, writes timestamped `.bak` file backups, atomically saves updated `docker-compose.yml` and `.env` to persistent storage (`/var/lib/conman/stacks/{stackName}`), and triggers zero-downtime rolling convergence (`docker compose up -d`). Automatically rolls back to the backup if Docker Compose reports a runtime failure.

**Request:**
```json
{
    "name": "my-stack",
    "compose_content": "version: '3.8'\nservices:\n  web:\n    image: nginx:alpine",
    "env_content": "PORT=80\n",
    "target_service": "web"
}
```

### PUT /stacks/{id}

Update a stack's compose configuration.

### POST /stacks/{id}/stop

Stop all services in a stack.

### DELETE /stacks/{id}

Remove a stack and its services.

### POST /stacks/{id}/webhook

Trigger a redeploy from the authenticated dashboard. Requires the same
auth/RBAC/license gate as the rest of `/stacks` — no signature needed.

### POST /stacks/{id}/webhook-secret

Regenerate this stack's webhook secret, invalidating the old one. Returns the
new secret once: `{"webhook_secret": "..."}`.

### POST /webhooks/stacks/{id}

**Public route — no JWT/API key/master key.** For CI/CD pipelines. Requires
an `X-Webhook-Signature: sha256=<hex>` header: HMAC-SHA256 of the raw request
body, keyed with the stack's `webhook_secret`. Missing/malformed header, or a
signature that doesn't match → `401`. A stack with no secret set (shouldn't
happen for anything created after webhook secrets were introduced) → `403`.

```bash
SECRET="<webhook_secret from stack creation>"
BODY=""
SIG=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$SECRET" | sed 's/^.* //')
curl -X POST -H "X-Webhook-Signature: sha256=$SIG" \
  https://your-server/api/v1/webhooks/stacks/1
```

---

## Historical Metrics

### GET /metrics/containers/{containerId}

Query historical metrics for a container.

**Query Parameters:**
- `from` -- Start time (RFC3339, e.g., `2026-04-08T00:00:00Z`)
- `to` -- End time (RFC3339)
- `limit` -- Max results (default 1000)
- `agent_id` -- Filter by agent

**Response (200):**
```json
[
    {
        "time": "2026-04-08T10:05:00Z",
        "agent_id": "abc-123",
        "container_id": "def-456",
        "container_name": "nginx",
        "cpu_percent": 2.5,
        "memory_usage": 52428800,
        "memory_percent": 1.2,
        "network_rx": 1024000,
        "network_tx": 512000,
        "pids": 5
    }
]
```

### GET /agents/{id}/metrics

Query historical metrics for all containers on an agent. Same query parameters as above.

---

## Alerts

Rule and channel `config` blobs routinely hold webhook URLs, signing secrets and
API keys, so they never round-trip through these endpoints in the clear. Every
read replaces a secret-bearing value with the literal string `<redacted>` —
detection is by key name (`token`, `secret`, `password`, `credential`, `key`,
`authorization`, `cookie`, `auth`, `url`, `endpoint`, and their nested
equivalents), applied recursively. On `PUT`, sending `<redacted>` back for such a
key leaves the stored value untouched; any other value replaces it. So the edit
flow is: read, change the fields you care about, put the whole object back — no
need to retype secrets you did not mean to change.

### GET /alerts/rules

List all alert rules, with secret-bearing `config` values replaced by `<redacted>`.

### POST /alerts/rules

Create an alert rule.

**Request:**
```json
{
    "name": "Agent Offline Alert",
    "type": "agent_offline",
    "config": "{\"timeout_minutes\": 5}",
    "enabled": true
}
```

### PUT /alerts/rules/{id}

Update an alert rule. A `config` value sent as `<redacted>` keeps the stored
secret; any other value overwrites it.

### DELETE /alerts/rules/{id}

Delete an alert rule and its events.

### GET /alerts/channels

List notification channels, with secret-bearing `config` values (webhook URLs,
tokens, API keys) replaced by `<redacted>`.

### POST /alerts/channels

Create a notification channel.

**Request:**
```json
{
    "name": "Slack Alerts",
    "type": "webhook",
    "config": "{\"url\": \"https://hooks.slack.com/services/...\", \"headers\": {}}"
}
```

`type` may be `webhook` (default) or `com0`. A Com0 channel needs the
`com0_alerts` entitlement; without it this endpoint answers `403` with
`"license_required": true` rather than creating a channel that could never send.

**Request (Com0):**
```json
{
    "name": "On-call WhatsApp",
    "type": "com0",
    "config": "{\"channel\": \"WHATSAPP\", \"to\": \"+15551234567\", \"endpoint\": \"\", \"api_key\": \"\"}"
}
```

- `channel` is one of Com0's uppercase delivery channels: `EMAIL`, `SMS`,
  `WHATSAPP`, `RCS`, `VOICE`, `PUSH`, `INSTAGRAM`, `MESSENGER`, `TELEGRAM`,
  `LINE`, `X_DM`, `DISCORD`, `SLACK_DM`. It is normalised to uppercase before
  sending, and an unsupported value is rejected locally with Com0's own
  explanation instead of being sent and failing remotely.
- `endpoint` and `api_key` are optional. Empty means "use the server's
  `COM0_API_URL` / `COM0_API_KEY`". A per-channel `endpoint` may change the path
  but not the scheme or host of `COM0_API_URL`, because the bearer token travels
  with the request.

### PUT /alerts/channels/{id}

Update a notification channel. As with rules, a `config` value sent as
`<redacted>` keeps the stored secret. Turning an existing channel into a Com0
channel, or changing a Com0 channel's `config`, requires `com0_alerts`; renaming
such a channel stays allowed without it.

### DELETE /alerts/channels/{id}

Delete a notification channel.

### GET /alerts/events

List fired alert events.

**Query Parameters:**
- `agent_id` -- Filter by agent
- `resolved` -- Filter by resolution status (`true` or `false`)

### POST /alerts/channels/{id}/test

Send a test message through a configured channel. Com0's `201` means the message
was **queued**, not delivered; delivery outcomes arrive later via the webhook.

### GET /com0/deliveries

Verified Com0 delivery callbacks, newest first (last 100). Includes
`"configured": false` when `COM0_WEBHOOK_SECRET` is unset, so the UI can explain
an empty list instead of implying alerts were never sent.

**Response:**
```json
{
  "deliveries": [
    {"MessageID": "01H...", "DeliveryID": "01H...", "Topic": "message.delivery",
     "Status": "DELIVERED", "Channel": "SMS", "To": "+15551234567",
     "ReceivedAt": "2026-12-04T16:20:10Z"}
  ],
  "configured": true
}
```

### POST /api/v1/webhooks/com0

Com0's delivery callback. Unauthenticated by session and authenticated instead by
`Com0-Signature: t=<unix ts>,v1=<hex hmac_sha256(t + "." + rawBody)>`, checked
over the raw body within a five minute window. The route is **not mounted at all**
unless `COM0_WEBHOOK_SECRET` is configured. A valid signature with an unparseable
body is acknowledged rather than refused, so Com0 does not retry it forever.

---

## License

Licencia-backed licensing. Reads are available to any authenticated role; writes
require `license:write` (admin).

### GET /license

Current licence state: `tier`, `valid`, `max_hosts`, `current_hosts`, `features`,
`expiry`, `grace_period`, `grace_period_end`, `last_validated`, `error`,
`license_key_masked`, plus Licencia detail: `plan_slug`, `product_slug`,
`license_type`, `offline_lease`, `lease_expires_at`, `check_in_interval_hours`,
`grace_period_hours`, `activations_used`, `activations_max`, `seat_blocked`,
`limits`, `max_users`.

`valid` means "ConMan may run", not "a licence is present": the Community tier is
also `valid: true`. Feature availability is carried by `features`, and the reason
for a problem by `error`.

### POST /license/activate

Activate a licence key.

**Request:** `{"license_key": "LIC-XXXX-XXXX-XXXX-XXXX"}`

On failure the response is `403` with a machine-readable `code` and, where the
state itself matters, the current licence state in `license` so the dashboard does
not display a tier the customer never lost:

| `code` | Meaning | Typical remedy |
|---|---|---|
| `SEAT_LIMIT_REACHED` | Licence valid, all activations in use | Release another machine or call `/license/reactivate` |
| `LICENCIA_RESPONSE_UNTRUSTED` | Response signature or lease failed to verify | Check `LICENCIA_TENANT_SLUG` and the network path |
| `LICENCIA_API_KEY_REJECTED` | The server's own API key was refused | Fix `LICENCIA_API_KEY`; the customer is unaffected |
| `LICENCIA_UNREACHABLE` | No answer from Licencia | None; entitlements stay active through the grace window |
| `LICENSE_REVOKED` / `LICENSE_EXPIRED` / `LICENSE_NOT_FOUND` | Verdict about the key | Renew or reissue the licence |

An empty `license_key` is a normal `400`, like any other malformed request.

### POST /license/reactivate

Re-claims this machine's seat after a rebuild or reinstall. Only the seat changes;
the licence and its entitlements come back from Licencia with the revalidation.

### POST /license/seat

`GET /license/seat` reads licence validity and activation usage through Licencia's
anonymous `validate-key` route, which **does not consume a seat**, so the
dashboard can poll it.

### POST /license/deactivate

Releases this machine's seat on Licencia and returns to Community.

### GET /license/plans

The public plan catalogue. When Licencia is reachable this is built live from
`GET /api/v1/plans` (`"source": "licencia"`), so a price or feature change in the
Licencia app shows up without a ConMan release; otherwise the bundled catalogue
is served (`"source": "bundled"`). Cached for fifteen minutes.

---

## Users

### GET /users

List all users. Requires `admin` role.

### POST /users

Create a user. Requires `admin` role.

**Request:**
```json
{
    "email": "operator@example.com",
    "password": "secure-password",
    "full_name": "Jane Ops",
    "role": "operator"
}
```

Roles: `admin`, `operator`, `viewer`

### PUT /users/{id}

Update a user.

---

## Profile (Self-Service)

**Requires the `api` license feature (Pro+Enterprise)** — Community gets
`403 {"license_required":true,"feature":"api"}` on all three routes.

### GET /profile/keys

List your API keys. Each entry has a `key_prefix` (first 11 chars) for
display — the full key is never returned here.

### POST /profile/keys

Generate a new API key.

**Request:**
```json
{
    "name": "ci-pipeline",
    "expires_in_days": 90
}
```

`expires_in_days` is optional (0 or omitted = never expires). The response
includes the full `key` exactly once — it is not recoverable after this call.

### DELETE /profile/keys/{id}

Revoke (permanently delete) an API key. Scoped to your own keys only.

---

## Activities (Audit Log)

**Requires the `audit_logs` license feature (Enterprise only)** — Pro/Community
get `403 {"license_required":true,"feature":"audit_logs"}` on both routes.

Both routes additionally require the `activities:read` permission, which the
bootstrap policies grant to `admin` only. The audit trail records logins with
source IPs, API-key creation/revocation and configuration changes, so `viewer`,
`operator` and API-key callers get `403` even on an Enterprise license. Grant
`activities:read` to another role in the Casbin policy table to open it up.

### GET /activities

List system activity events (container lifecycle, OOM kills, user actions).

### GET /activities/stats

Aggregate activity counts.

---

## System

### GET /docker/system/info

Docker daemon information.

### GET /docker/system/df

Docker disk usage.

### GET /docker/system/stats

System resource usage (CPU, memory, disk).

### POST /docker/prune/containers

Remove stopped containers.

---

## Error Responses

All errors return JSON:

```json
{
    "error": "Description of the error"
}
```

Common status codes:
- `400` -- Bad request (invalid input)
- `401` -- Unauthorized (missing or invalid token)
- `403` -- Forbidden (insufficient permissions, or `/metrics` from a non-loopback caller without `X-Master-Key`)
- `404` -- Not found
- `429` -- Rate limited (`POST /auth/login`, per source IP; response carries `Retry-After: 30`)
- `500` -- Internal server error
- `502` -- Bad gateway (agent unreachable)
- `503` -- Service unavailable (health check failed)
