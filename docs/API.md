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
`X-Master-Key` also gates `/metrics` and `/health` detail below.) See
[API Keys and CI/CD Integration](API_KEYS.md) for key creation, scopes and
pipeline setup.

Authorization is enforced per route group with Casbin RBAC (`<object>:<action>`,
e.g. `containers:read`, `stacks:write`). Secret-bearing reads use their own
object, `stacks_secrets:read`, which the built-in `viewer` role does not have;
only `admin` is granted it by default.

Licence features are enforced on top of RBAC, on the agent-proxied stack routes
(`/api/v1/agents/{id}/stacks/...`) as well as on the DB-backed `/stacks` routes,
so a plan without the `stacks` feature cannot reach stack deployment through the
proxy. The same applies to the paid container capabilities: `volume_sizes`
gates both `system/df` routes, `file_download` gates container/volume file
downloads (local and proxied), and `live_tuning` gates container limit updates
(`POST .../containers/.../update`, local and proxied). See
[Error Responses](#error-responses) for the `403` shape.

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

### GET /api/v1/version

Build version, reachable without credentials — an air-gapped operator needs to
confirm what is deployed before authenticating, and an audit needs to match a
running container to a release tag. Returns `Cache-Control: no-store`.

```json
{
    "app": "conman-server",
    "version": "1.7.0"
}
```

`version` is the `ldflags`-injected build version and is `dev` for an unstamped
build. Nothing else is exposed: no host details, paths, or runtime versions.

**Response: `200`**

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
        "agent_version": "1.7.0",
        "last_heartbeat": "2026-04-08T10:00:00Z",
        "containers": [...],
        "images": [...]
    }
]
```

`agent_version` is the ConMan build the agent reported when it registered, which
is how you inventory a fleet for an upgrade. It is omitted when empty, so agents
registered before it was recorded show nothing until they next register.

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

Get disk usage information from a remote agent. Requires the `volume_sizes`
license feature — Community gets `403 {"license_required":true,"feature":"volume_sizes"}`
so the expensive du/inspect scan never runs on an unlicensed plan (the Volumes
page skips this call and hides its SIZE column without the entitlement).

Despite the name this is not a fast read: the agent walks every volume on disk,
so it is proxied on the long-timeout client alongside stack import/export rather
than with the 30s status calls. A large host can take minutes, and cutting it
short is indistinguishable to the operator from having no sizes at all.

The `build_cache` entries and `build_cache_size` are the runtime's build cache.
On containerd they come from BuildKit through `buildctl`, so they are empty when
the agent has neither the binary nor the `BUILDKIT_SOCKET` socket; every other
field of the report is unaffected.

Stack import and export are also proxied per agent — `POST
/agents/{id}/stacks/import/...` and `/agents/{id}/stacks/{stackName}/export/...`.
They live with the rest of the stack documentation in
[Import and export](#import-and-export).

### POST /agents/{id}/system/build-cache/prune

Clear unused build cache on a remote agent. Gated on `containers:write`, the same
group as the system-wide prune, because it still deletes host state even though it
touches no images, containers or volumes.

Returns the agent's report:

```json
{ "caches_deleted": ["abc123", "def456"], "space_reclaimed": 2097152 }
```

`space_reclaimed` is bytes. Only *unused* cache is removed — in-use records are
kept, so a build running on the host at that moment keeps its layers. Docker and
Podman prune through their own APIs; containerd prunes the BuildKit cache with
`buildctl` against the host `buildkitd` socket, which the agent container needs
mounted (`/run/buildkit/buildkitd.sock`, path overridable with `BUILDKIT_SOCKET`)
and the `buildctl` binary, which the agent image ships. A host where either is
missing reports the `buildcache.prune` capability as unsupported with the reason
naming what is absent, and answers `501` with the standard capability body; the
dashboard disables the button rather than showing a failure.

---

## Namespaces (Workloads)

Scopes group containers across hosts by Kubernetes namespace, Swarm stack, conman replica group, Podman pod, compose project, containerd namespace, or standalone host. Every route requires a valid JWT, the `workloads` feature (granted on every tier, Community included), and the `workloads:read` permission (viewer, operator and admin). Pass scope keys URL-encoded in the `key` query parameter. Key forms: `k8s/<cluster>/<namespace>`, `swarm/<clusterId>/<stack|_services>`, `conman/<namespace>`, `podman/<hostId>/<pod>`, `compose/<hostId>/<project>`, `containerd/<hostId>/<namespace>`, `standalone/<hostId>`.

Sandboxes and pause or infra containers are not listed. Freshness (`fresh`) is true when every contributing host reported within the last 2 minutes. Views are cached for about 3 seconds. Restart and OOM counts cover the last hour; `crashloop` means three or more `die` events for one container within 10 minutes.

### GET /scopes

Query: `kind` (optional, exact match), `host` (optional agent id).

```json
{"scopes": [{
  "key": "k8s/prod/payments", "kind": "k8s", "cluster": "prod", "name": "payments",
  "hosts": [{"id": "h1", "name": "node-a"}],
  "containers": {"running": 3, "total": 4},
  "pods": 2, "workloads": 1,
  "restarts_1h": 1, "ooms_1h": 0, "crashloop": false,
  "last_event_at": "2026-12-11T12:00:00Z", "fresh": true
}]}
```

`cluster` is the agent's `CLUSTER_NAME` for `k8s` scopes and the swarm cluster id for `swarm` scopes, empty otherwise. A Swarm worker cannot read the cluster id, so the server resolves it from the member list a manager reports; a worker no manager lists appears under `swarm/<hostId>/<stack>`, with the host id as `cluster`. `last_event_at` is null when a scope has no stored events.

### GET /scopes/detail?key=

```json
{"scope": { "...as above..." },
 "workloads": [{
   "name": "api", "kind": "Deployment", "inferred": true, "owner_kind": "kubelet",
   "desired": null, "running": 2,
   "pods": [{"name": "api-7f9c6d8b5-x2k4q", "uid": "u1", "namespace": "payments",
             "host_id": "h1", "host_name": "node-a", "state": "SANDBOX_READY", "restarts": 0,
             "labels": {"pod-template-hash": "7f9c6d8b5"},
             "containers": [{"...container..."}]}],
   "containers": []
 }]}
```

A container is `{"id","name","host_id","host_name","state","status","image","restart_count","namespace","ownership":{"kind","scope","workload","workload_kind","inferred","pod"},"crashloop"}`. Pod containers appear under `pods[].containers`; other containers under `containers`. `desired` is the replica target of a Swarm service and is null for every other workload. In a `swarm/<clusterId>/<stack>` scope each service is a workload named after the service with `kind: "service"`, and it appears even when no container of it runs on any host. Returns `404` for an unknown key.

### GET /scopes/events?key=&pod=&container=&action=&since=&limit=

Newest first. `key` is required. `since` is RFC 3339. `limit` defaults to 200 and is capped at 1000 (values above the cap or below 1 are `400`). `container` matches a container name or id.

```json
{"events": [{"id": 42, "ts": "2026-12-11T11:58:00Z", "host_id": "h1", "host_name": "node-a",
  "scope_key": "k8s/prod/payments", "workload": "api", "pod": "api-7f9c6d8b5-x2k4q",
  "container_id": "3f2a...", "container_name": "app", "runtime_ns": "k8s.io",
  "action": "die", "exit_code": 137, "reason": "", "source": "runtime"}]}
```

`source` is `runtime` (engine or containerd event), or `report` (a restart derived from a `RestartCount` increase in an agent report).

### GET /agents/{id}/containers/{containerId}/runtime-events?limit=

Same event shape, for one container on one host. Same `limit` rules.

### WS /scopes/events/stream?key=&token=

Browsers cannot set headers on the handshake, so authenticate with `?token=`. Text frames:

- `{"type":"event","event":{...}}`, one per new event for the scope, in stored order.
- `{"type":"error","message":"..."}`, then the server closes. Sent for a missing `key` or when the live stream is unavailable.

Events are delivered from the shared event table, so a subscriber on one backend instance receives events written by another. A slow client drops events rather than stalling others.

### WS /scopes/logs?key=&workload=&pod=&container=&hosts=&tail=&since=&grep=&streams=&token=

Consolidated live logs for a scope (or a workload, pod or container inside it), merged across hosts by timestamp. Requires the `log_aggregation` feature (Pro and Enterprise; a Community licence gets `403` with `"license_required":true,"feature":"log_aggregation"`) and the `containers:read` permission. Authenticate with `?token=`.

Query parameters (validated before the upgrade; a bad value is `400`, an unknown scope is `404`):

- `key` (required): scope key, as returned by `GET /scopes`.
- `workload`, `pod`, `container`: optional exact-name filters inside the scope.
- `hosts`: comma-separated agent ids. Empty means every host in the scope.
- `tail`: lines per container to replay on connect, 1 to 5000, default 100.
- `since`: RFC3339 timestamp or unix seconds; replayed lines are not older than this.
- `grep`: Go regular expression matched against the message, at most 512 characters. Applied on the server.
- `streams`: `stdout`, `stderr`, or both (default both). Applied on the server.

Server frames are text JSON:

- `{"type":"sources","containers":[{"id","name","pod","workload","host_id","host_name","color"}]}`: the membership, resent when it changes. `color` is 0 to 11 and stable per container for the life of the view.
- `{"type":"lines","lines":[{"c","t","s","m","late"?}]}`: `c` is the container id, `t` the timestamp as the agent reported it, `s` the stream, `m` the message. `late:true` marks a line that arrived after its slot in the merge had been released; it is delivered, not dropped. Lines are released about 300 ms behind real time so that agents delivering slightly late still interleave in order.
- `{"type":"dropped","c","n"}`: `n` lines for that container were discarded by the agent under load.
- `{"type":"status","agent","state","message"}`: per agent, `state` is `connected`, `unreachable`, `error` or `closed`. Push-only agents (no scrape URL) report `unreachable`. Per-container problems (for example `501` when the runtime has no log source) arrive as `error` status frames naming the container.
- `{"type":"skew","agent","ms"}`: the agent's newest timestamps are more than 2 s away from the server clock. Lines are still ordered using the measured offset.
- `{"type":"error","message"}`, then the server closes. Sent when the hub limit is reached (`LOG_FANOUT_MAX_HUBS`) or when this view fell behind and was disconnected. A slow client loses its place rather than slowing the other viewers of the same filter.

Viewers that ask for the same filter share one hub: one agent connection per agent (at most 200 containers per connection), a ring buffer of `LOG_FANOUT_BUFFER_LINES` lines, and a membership refresh every 5 s from the Namespaces read model. A hub with no viewers keeps its agent connections for `LOG_FANOUT_IDLE_TTL` and then closes them. Hubs live on one backend instance; a viewer that reconnects may land on another instance and gets that instance's buffer. Logs are not persisted.

Agents must be reachable from the backend (`scrape` or `hybrid` mode). Agents registered in `local` mode are read through the backend's own Docker client.

### GET /scopes/kubectl-hints?key=&pod=&workload=

`key` is required; `pod` and `workload` are optional. Only `k8s` scopes produce hints; other scopes return an empty list. Names that are not DNS-1123 labels are omitted from the commands. The workload kind is taken from the current view, so rollout and scale hints appear only for Deployments, StatefulSets and DaemonSets.

```json
{"hints": [{"label": "List pods", "command": "kubectl get pods -n payments -o wide"}]}
```

## Docker Swarm (`/api/v1/swarm`)

Feature `swarm` (Pro and Enterprise). Reads need `swarm:read` (viewer and up), writes need `swarm:write` (operator and up). Services are reported by manager nodes only; each call is sent to the first reachable manager of the cluster, in host-id order. A manager is reachable when it has a scrape URL and reported within the last two minutes. A transport failure moves on to the next manager; any HTTP reply from a manager is returned as is.

Errors are `{"error": "..."}` JSON when the backend refuses a request, and otherwise the manager's own status and body, which may be JSON or plain text.

### GET /swarm/clusters

```json
{"clusters": [{
  "cluster_id": "k3x9...",
  "managers": [{"host_id": "m1", "host_name": "mgr-1", "reachable": true}],
  "services": [{"id": "s1", "name": "shop_web", "stack": "shop", "mode": "replicated",
                "desired": 3, "running": 2, "image": "nginx:1.27",
                "update_state": "", "update_message": "", "created_at": "...", "updated_at": "...",
                "labels": {"team": "shop"}, "scope_key": "swarm/k3x9.../shop"}]
}]}
```

`labels` is omitted when the service has none. Clusters are grouped by the exact `cluster_id` the managers report, so two managers of one swarm produce one cluster. `mode` is `replicated`, `global`, `replicated-job` or `global-job`. `scope_key` is the namespace the service's containers appear under, on managers and on workers the managers list. Managers report the swarm's node list (id, hostname, role, state) with each report; the server uses the freshest manager's list to place a worker's containers in the cluster's namespace, and events are tagged with the same scope.

### GET /swarm/clusters/{clusterId}/services/{serviceId}/tasks

```json
{"tasks": [{"id": "t1", "slot": 1, "node_id": "n1", "state": "running", "desired_state": "running",
            "container_id": "c1", "message": "started", "error": "", "updated_at": "..."}]}
```

### POST /swarm/clusters/{clusterId}/services/{serviceId}/scale

Body `{"replicas": N}`, `0..1000`. Replicated services only: a global or job service answers `400`. The agent updates the service with the version it read, and retries up to three times when another writer changed the service first; after that it answers `409`. Writes an audit row.

### POST /swarm/clusters/{clusterId}/services/{serviceId}/restart

Forces every task to be replaced (the service's `ForceUpdate` counter is incremented). Writes an audit row.

### POST /swarm/clusters/{clusterId}/services/{serviceId}/rollback

Asks the Swarm daemon to roll the service back to its previous spec. Writes an audit row.

### WS /swarm/clusters/{clusterId}/services/{serviceId}/logs?tail=&since=&token=

Text frames of log lines in the same `<rfc3339> <line>` form as container logs; `tail` defaults to `100`. The stream is relayed from the first manager that accepts it.

Service changes are recorded as runtime events with `source: "swarm"` (listed under `/scopes/events`). The action is `task_running` when a service's running count rises, `task_shutdown` when it falls with its desired count, and `task_failed` when it falls while the desired count holds. One manager per cluster writes these events, so repeated reports do not duplicate them.
## Reports and History

Per-agent history and reports. Times are RFC3339 UTC in responses; `t` fields are
Unix seconds.

**Range parameters (all endpoints in this section):**
- `range` -- one of `1h`, `3h`, `6h`, `12h`, `24h`, `7d`, `30d`. Default `24h`.
- `from` and `to` -- RFC3339 instants, as an alternative to `range`.

A request gets `400 {"error": "..."}` when `to` is not after `from`, a time cannot
be parsed, or the span exceeds 400 days. Every response echoes `from`, `to` and
`step` (seconds between points; `0` for snapshot reports).

**Access:**
- `GET /agents/{id}/history` requires the `reports:read` permission and no licence
  feature, so it is available on every tier.
- The `/reports/*` endpoints require the `reports:read` permission and the licence
  feature `reports` (Pro and above). Community receives
  `403 {"license_required":true,"feature":"reports"}`.

The three list reports (`/reports/images`, `/reports/containers`,
`/reports/volumes`) also accept `format=csv`, which returns `text/csv` as an
attachment with one row per container, image event or volume.

### GET /agents/{id}/history

Time series for the agent: container counts by state, image, volume and network
totals, Docker disk usage, and host CPU, memory, network and disk rates.

**Query Parameters:** `range` or `from`/`to`.

**Response (200):**
```json
{
    "from": "2026-04-07T10:00:00Z",
    "to": "2026-04-08T10:00:00Z",
    "step": 300,
    "source": "5m",
    "series": {
        "containers": [{"t": 1700000000, "total": 10, "running": 7, "stopped": 2, "paused": 0, "restarting": 1, "unhealthy": 0}],
        "images": [{"t": 1700000000, "count": 40, "size": 123, "unused_count": 12, "unused_size": 45, "dangling_count": 3, "dangling_size": 9}],
        "volumes": [{"t": 1700000000, "count": 8, "size": 1234, "unused_count": 2}],
        "networks": [{"t": 1700000000, "count": 5}],
        "disk": [{"t": 1700000000, "host_used": 1, "host_total": 2, "host_percent": 50.0, "images": 1, "containers": 1, "volumes": 1, "build_cache": 1}],
        "host": [{"t": 1700000000, "cpu_percent": 12.5, "memory_percent": 40.1, "memory_used": 1, "net_rx_rate": 100.0, "net_tx_rate": 50.0, "disk_read_rate": 0, "disk_write_rate": 0, "gpu_util": null, "gpu_memory_used": null}]
    }
}
```

`source` is the tier the data was read from: `raw`, `5m` or `1h`. Sizes are in
bytes and rates in bytes per second. The `gpu_*` fields are `null` when the host
has no GPU. Any series may be an empty array.

### GET /agents/{id}/reports/images

Image activity and disk usage over the range. Licence feature `reports`.

**Response (200), trimmed:**
```json
{
    "from": "2026-04-07T10:00:00Z",
    "to": "2026-04-08T10:00:00Z",
    "step": 0,
    "supported": {"build_cache": true, "disk_usage": true},
    "summary": {
        "built_count": 3, "built_size": 1, "pulled_count": 2, "loaded_count": 0,
        "removed_count": 4, "removed_size": 1, "prune_runs": 1, "prune_reclaimed": 1,
        "images_count": 40, "images_size": 1, "images_unique_size": 1, "layers_size": 1,
        "unused_count": 12, "unused_size": 1, "dangling_count": 3, "dangling_size": 1
    },
    "build_cache": {"total_size": 1, "in_use_size": 1, "reclaimable_size": 1, "records": 10},
    "events": [{"time": "2026-04-08T09:00:00Z", "image_id": "sha256:...", "ref": "app:1.2", "action": "pulled", "size": 1, "reclaimed": 0}],
    "unused": [{"id": "sha256:...", "ref": "app:0.9", "size": 1, "created": 1700000000, "dangling": false}]
}
```

`action` is one of `built`, `pulled`, `loaded`, `removed` or `pruned`. The
`build_cache` object is also returned with its created, reused, removed and pruned
counters, which are omitted here. Use `format=csv` to export the event list.

### GET /agents/{id}/reports/containers

Per-container uptime, restarts, warnings and resource statistics over the range.
Licence feature `reports`.

**Response (200), trimmed:**
```json
{
    "from": "2026-04-07T10:00:00Z",
    "to": "2026-04-08T10:00:00Z",
    "step": 0,
    "containers": [{
        "id": "3f2a...",
        "name": "nginx",
        "image": "nginx:1.27",
        "state": "running",
        "health": "healthy",
        "started_at": 1700000000,
        "uptime_seconds": 3600,
        "uptime_percent": 99.5,
        "restarts": 2,
        "restart_count_total": 5,
        "warnings": [{"level": "warning", "code": "restarting", "message": "container restarted 2 times in the range"}],
        "events": {"oom": 0, "crashes": 1, "unhealthy": 0, "restarts": 2, "kills": 0},
        "cpu_percent": {"avg": 1.0, "min": 0.1, "max": 5.0},
        "memory_bytes": {"avg": 1, "min": 1, "max": 1},
        "memory_percent": {"avg": 1.0, "min": 1.0, "max": 1.0},
        "disk_read_rate": {"avg": 0, "min": 0, "max": 0},
        "disk_write_rate": {"avg": 0, "min": 0, "max": 0},
        "net_rx_rate": {"avg": 0, "min": 0, "max": 0},
        "net_tx_rate": {"avg": 0, "min": 0, "max": 0},
        "gpu_percent": null,
        "gpu_memory_bytes": null,
        "size_rw": 0,
        "samples": 360
    }]
}
```

`warnings[].level` is `error` or `warning`. `warnings[].code` is one of `unhealthy`,
`restarting`, `exited_nonzero`, `oom_killed`, `restart_loop`, `high_memory` or
`high_cpu`. Each statistic is an `{avg, min, max}` object, or `null` when the
container has no samples in the range.

### GET /agents/{id}/reports/containers/{cid}/series

Raw or rolled-up points for one container, for charting. Licence feature `reports`.

**Response (200), trimmed:**
```json
{
    "from": "2026-04-07T10:00:00Z",
    "to": "2026-04-08T10:00:00Z",
    "step": 60,
    "source": "raw",
    "points": [{"t": 1700000000, "cpu_percent": 1.0, "memory_bytes": 1, "memory_percent": 1.0, "net_rx_rate": 0, "net_tx_rate": 0, "disk_read_rate": 0, "disk_write_rate": 0, "gpu_percent": null, "gpu_memory_bytes": null}]
}
```

### GET /agents/{id}/reports/volumes

Volume count, total size, growth and usage over the range. Licence feature `reports`.

**Response (200), trimmed:**
```json
{
    "from": "2026-04-07T10:00:00Z",
    "to": "2026-04-08T10:00:00Z",
    "step": 0,
    "supported": {"sizes": true},
    "summary": {"count": 8, "total_size": 1, "unused_count": 2, "unused_size": 1},
    "volumes": [{
        "name": "pgdata",
        "driver": "local",
        "mountpoint": "/var/lib/docker/volumes/pgdata/_data",
        "size": 1,
        "size_start": 1,
        "growth": 0,
        "ref_count": 1,
        "used_by": [{"id": "3f2a...", "name": "db", "state": "running"}],
        "unused": false
    }]
}
```

`size` is `-1` when the size is unknown.

### Current state after proxied mutations

The `POST` operations that change an agent's Docker state are proxied to the agent
and now refresh that agent's stored state before the response is returned. This
covers container start, stop, restart, remove and update; image pull and remove;
volume and network create and remove; the prune endpoints, system prune and build
cache prune; and
network connect and duplicate. Clients that list containers, images, volumes or
networks right after one of these calls see the change immediately. No client
change is needed.

---

## Replica groups (`/api/v1/replica-groups`)

Feature `replica_groups` (Pro and Enterprise). Reads need `replicagroups:read` (viewer and up), writes need `replicagroups:write` (operator and up). A replica group keeps N copies of one container on the hosts you choose. It is not a scheduler: there is no service discovery, no load balancing, and no cross-host failover. A replica on an unreachable host is reported and left alone, not moved.

Every replica carries the labels `io.conman.namespace`, `io.conman.replicagroup`, `io.conman.replica` (its index) and `io.conman.generation`, and is named `<namespace>-<group>-<index>`. Its Namespaces scope is `conman/<namespace>`, and its workload is the group, with kind `replica_group`.

A background controller reconciles every group every 15 seconds, and only the holder of the `replica-controller` lease acts. It also reconciles within about two seconds after a replica container dies, is killed, runs out of memory or is removed, so a crashed replica does not wait for the next tick. Before it creates a replica it makes sure the host has the template image, pulling it if it is missing. Each action is written to `/scopes/events` with `source: "replica_controller"` and action `replica_create`, `replica_start`, `replica_remove`, `replica_pull` or `replica_failed`. The controller does nothing when the licence does not grant `replica_groups`.

### Group fields

`name` and `namespace` match `^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$`. `namespace` defaults to `default`. The name is unique within a namespace and cannot be changed after create.

```json
{
  "name": "web", "namespace": "shop",
  "template": {
    "image": "nginx:1.27", "cmd": [], "env": ["MODE=prod"],
    "ports": [{"container_port": 80, "host_port": 0, "protocol": "tcp"}],
    "volumes": ["/srv/web:/usr/share/nginx/html:ro"],
    "labels": {"team": "shop"},
    "resources": {"cpus": 0.5, "memory_mb": 256},
    "restart_policy": "unless-stopped", "network": ""
  },
  "placement": {"host_ids": ["h1", "h2"], "strategy": "spread"},
  "desired": 2,
  "update": {"max_unavailable": 1, "pause_seconds": 0}
}
```

- `template.image` is required. `env` entries are `KEY=VALUE`. `ports` are 1-65535 with `host_port` 0 meaning any free port. `protocol` is `tcp` or `udp`. `volumes` use docker syntax `src:dst[:ro|rw]`, with an absolute destination. Label keys starting with `io.conman.` are rejected. `restart_policy` is `no`, `on-failure`, `always` or `unless-stopped` (the default).
- `placement.host_ids` is one or more agent ids. `strategy` is `spread` (fewest replicas of the group, ties to the earlier host) or `pack` (the first host in the list).
- `desired` is 0-100. `update.max_unavailable` is at least 1 (default 1) and bounds how many replicas may be not running during a rolling replacement. `update.pause_seconds` is at least 0.
- `paused` is read-only here. Use `/pause` and `/resume`.

### GroupView

Every route that returns a group returns a GroupView: the group fields above, plus `id`, `generation`, `paused`, `created_by`, `created_at` and `updated_at`, and a `status` object.

```json
{
  "id": 3, "name": "web", "namespace": "shop", "template": {"...": "..."},
  "placement": {"host_ids": ["h1", "h2"], "strategy": "spread"},
  "desired": 2, "update": {"max_unavailable": 1, "pause_seconds": 0},
  "paused": false, "generation": 2, "created_by": "admin@example.com",
  "created_at": "2026-12-11T12:00:00Z", "updated_at": "2026-12-11T12:05:00Z",
  "status": {
    "running": 2, "ready": 1, "updated": 2,
    "replicas": [
      {"index": 0, "agent_id": "h1", "host_name": "web-1", "container_id": "9f2c...", "state": "running", "generation": 2, "restart_count": 0},
      {"index": 1, "agent_id": "h2", "host_name": "web-2", "container_id": "1ab3...", "state": "running", "generation": 1, "restart_count": 1}
    ],
    "scope_key": "conman/shop",
    "controller": {"holder": "web-1-4242-7c1d9e0a", "live": true, "last_reconcile_at": "2026-12-11T12:05:10Z"}
  }
}
```

- `running` counts replicas whose state is `running`. `updated` counts replicas at the group's current generation. `ready` counts replicas that are both running and at the current generation.
- `replicas` lists every container of the group, sorted by index, with its `state` as the runtime reports it.
- `controller.holder` is the instance holding the lease, and `live` says whether that lease is current. `last_reconcile_at` is known only to the instance that holds the lease, so it is `null` when the holder is another instance.

### Routes

| Method and path | Body | Response |
|---|---|---|
| `GET /replica-groups` | | `200 {"groups": [GroupView]}`, unfiltered |
| `POST /replica-groups` | group fields (no id or generation) | `201 GroupView` |
| `GET /replica-groups/{id}` | | `200 GroupView` |
| `PUT /replica-groups/{id}` | `{template, placement, update, desired}` | `200 GroupView`. A change to `template` or `placement` bumps `generation`, and the controller rolls the replicas. A change to `desired` or `update` does not |
| `POST /replica-groups/{id}/scale` | `{"replicas": N}` | `200 GroupView`. `N` is 0-100 |
| `POST /replica-groups/{id}/restart` | none | `200 GroupView`. Bumps `generation`, so every replica is replaced in turn within `max_unavailable` |
| `POST /replica-groups/{id}/pause` | none | `200 GroupView`. The controller takes no action while paused |
| `POST /replica-groups/{id}/resume` | none | `200 GroupView` |
| `DELETE /replica-groups/{id}?containers=keep\|remove` | none | `200 {"deleted": true, "containers": "keep"\|"remove", "left": [container ids]}` |
| `POST /replica-groups/validate` | group fields, optional `id` of the group being edited | `200 {"ok": bool, "errors": [FieldError]}`. Nothing is written |

`scale` checks only the count and the fixed host port rule, so a scale-down is not blocked by an unrelated problem in the group.

### Delete

`DELETE` first pauses the group, so the controller cannot recreate anything while containers are removed.

- `containers=remove` (the default) removes the replicas on reachable hosts. Replicas on unreachable hosts are left, and their ids are listed in `left`. If any removal fails, the response is `502` with a message, the group stays paused, and the delete can be retried.
- `containers=keep` deletes the group and leaves every container running. All of them are listed in `left`. The containers keep their `io.conman.*` labels and show up under `conman/<namespace>` with no group to reconcile them.

### Errors

Validation problems return `400` with a summary and one entry per field:

```json
{
  "error": "invalid replica group",
  "errors": [
    {"field": "template.ports[0].host_port", "message": "fixed host port 8080 needs one host per replica: desired 3 exceeds the 2 hosts in placement"},
    {"field": "placement.host_ids[1]", "message": "host h2 cannot create containers: this host does not report the container.create capability"}
  ]
}
```

- `field` is a dotted path into the group. Indexes appear in brackets, as in `template.ports[1].host_port`.
- Checked on create, update and validate: `name` and `namespace` format; `template.image` required; `template.env[i]` as `KEY=VALUE`; port ranges and protocol; `template.volumes[i]`; `template.labels.<key>` for reserved keys; `template.resources.*` not negative; `template.restart_policy`; `placement.host_ids` non-empty, known to the server, unique, and each with `container.create`; `placement.strategy`; `desired` 0-100; `update.max_unavailable` at least 1; `update.pause_seconds` at least 0.
- Fixed host ports (`host_port` other than 0): one replica per host, so `desired` may not exceed the number of hosts in placement. A fixed port also may not clash with another group that has replicas on the same host.
- A containerd host without nerdctl takes only host networking and no published ports. Each such host in placement is reported under `template.ports` or `template.network`.
- A duplicate name returns `409` with the same `error` and `errors` shape, with `field: "name"`.
- `POST /validate` returns `200` with `ok: false` for the same problems. Pass the group's `id` to exclude the group itself from the duplicate check.
- An unknown id returns `404 {"error": "replica group not found"}`. A non-numeric id returns `400`.
- A missing or non-Pro licence returns `403 {"license_required": true, "feature": "replica_groups"}`.

### Limitations

- A crashed replica is restarted as soon as the controller sees the container's `die` event, subject to the restart backoff (10 s, doubling to a 5 min cap). The backoff is not timed: a restart held back by it happens on the next event or the 15-second tick after it ends.
- The 15-second tick is still the fallback. An event the controller never receives, such as one for a container that had no group labels when it was reported, is caught by the tick.
- Before creating a replica the controller pulls the template image exactly as written (tag or digest) if the host does not already have it. An image the host already has is never pulled, so a registry outage does not block it and a mutable tag is not moved under running replicas. A host that does not report `image.pull` is not asked to pull, and the create is attempted with whatever image it has.
- A failed pull is reported as `replica_failed` (`image pull failed for <image>: ...`), and no replica of that image is created on that host until a backoff of 10 s, doubling to 5 min, has passed. A missing replica goes to another host of the placement meanwhile. A rolling replacement pulls before it removes the old replica, so a pull that fails leaves the old replica running.
- A fixed host port that another workload already holds on a host fails at the agent. It is reported as `replica_failed`, not caught at validation time.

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

Download a file from a container. Requires the `file_download` license feature
(Pro and above) on this route, its agent-proxied twin
`GET /agents/{id}/containers/{containerId}/files/download`, and the volume
download that rides the same proxied route; Community gets
`403 {"license_required":true,"feature":"file_download"}`. File *upload* is not
licence-gated — only `containers:write` RBAC applies.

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

### POST /agents/{id}/stacks

Deploy a stack on an agent host. Proxies to `POST /api/stacks` on the agent,
which writes the compose manifest and `.env` and runs `docker compose up -d`;
`200` carries `{"status":"deployed","output":"<compose output>"}` and `500`
reports a compose failure. Requires `stacks:write` and the `stacks` licence
feature.

This is the route that understands custom files. The DB-backed `POST /stacks`
documented above carries only the compose/env pair and ignores these fields.

**Request:**
```json
{
    "name": "web",
    "compose_content": "services:\n  web:\n    image: nginx:alpine\n    volumes:\n      - ./nginx/nginx.conf:/etc/nginx/nginx.conf:ro\n",
    "env_content": "",
    "extra_files": [
        { "path": "nginx/nginx.conf", "content": "worker_processes 4;\n", "mode": "0644" },
        { "path": "certs", "dir": true },
        { "path": "seed/dump.sql", "content_b64": "LS0gcm9vdA==" }
    ],
    "remove_files": ["old-nginx.conf"]
}
```

`extra_files` and `remove_files` are both optional, and an empty or omitted one
changes nothing: the agent writes and deletes exactly the paths it is given.

| Field | Meaning |
|---|---|
| `extra_files[].path` | Slash-separated, **relative to the stack directory**, so a bind mount of `./nginx/nginx.conf` is `nginx/nginx.conf` here. Confined to that directory: `..` traversal, absolute paths, drive-qualified paths and NUL bytes are `400`. |
| `extra_files[].content` | File contents, written as UTF-8 bytes. |
| `extra_files[].content_b64` | Base64 contents, for bytes that must not be reinterpreted. At most one of `content`, `content_b64` and `dir` may be set. |
| `extra_files[].dir` | `true` creates a directory instead of a file. To create a directory and files inside it, send the files too; each entry is one path, and parent directories are created as needed. |
| `extra_files[].mode` | Octal string, e.g. `"0644"`. A missing leading `0` is accepted. Defaults are `0644` for files and `0755` for directories. Capped at `0777`: a mode that sets setuid, setgid or sticky is refused with `400`. |
| `remove_files` | Stack-relative paths to delete before the deploy, files or directories. |

Writes and removals are applied as one transaction that is undone in full if the
manifest write or `docker compose up` fails, so a rejected request
(`400 Invalid file changes: ...`) leaves nothing behind. See
[Custom Files and Directories in a Stack](CONFIGURATION.md#custom-files-and-directories-in-a-stack)
for the limits, the exclusions, and why a rename has to appear in both lists.

### GET /agents/{id}/stacks/{stackName}/config

Get live Compose manifest, `.env` file content, parsed key-value variables
and the stack's custom-file inventory from the agent host. Requires the
`stacks_secrets:read` permission, since the payload includes the live `.env`.

The agent can serve this for any stack whose **files it can read**: stack
directories it recorded itself, and native `docker compose up` projects located
through the engine's `com.docker.compose.project.working_dir` label. A
containerised agent that has not been bind-mounted onto the project directory
answers `404` naming the path it cannot read rather than reporting the stack as
missing — see [Which Stacks Have Editable Files](CONFIGURATION.md#which-stacks-have-editable-files).

**Response (200):**
```json
{
    "name": "web",
    "compose_content": "services:\n  web:\n    image: nginx:alpine\n",
    "env_content": "PORT=80\n",
    "parsed_env": { "PORT": "80" },
    "directory": "/var/lib/conman/stacks/web",
    "spec": { "name": "web", "origin": "managed", "config_hash": "9f3c1a4e", "updated_at": "2026-06-01T09:12:03Z", "directory": "/var/lib/conman/stacks/web" },
    "files": [
        { "path": "nginx", "dir": true, "mode": "-rwxr-xr-x", "modified_at": "2026-06-01T09:12:03Z" },
        { "path": "nginx/nginx.conf", "size": 19, "mode": "-rw-r--r--", "modified_at": "2026-06-01T09:12:03Z" }
    ],
    "capabilities": { "extra_files": true }
}
```

`files` is the stack's custom-file inventory: every path in the stack directory
that is neither engine-owned nor excluded junk, directories included, sorted
directories-first. It may be `[]`. `dir` is `true` for a directory, which carries
no `size`. `mode` is the nine permission bits rendered as ten characters, and the
leading character is always `-` even for a directory because only the mode bits
are rendered. `modified_at` is UTC in `2006-01-02T15:04:05Z` form. **Contents are
deliberately not here**: a stack may carry an 8 MiB SQL seed, so the client
fetches one file only when the operator opens it, from
[GET .../config/file](#get-agentsidstacksstacknameconfigfile).

`capabilities.extra_files` is the version probe. An agent older than this
feature answers without either key and **silently ignores** `extra_files` and
`remove_files`, which would drop the operator's files without an error; a client
must therefore check the flag before offering to edit them.

### POST /agents/{id}/stacks/{stackName}/config

Atomically converges running stack configuration.
Validates Compose YAML syntax, writes timestamped `.bak` file backups, atomically saves updated `docker-compose.yml` and `.env` to persistent storage (`/var/lib/conman/stacks/{stackName}`), and triggers zero-downtime rolling convergence (`docker compose up -d`). Automatically rolls back to the backup if Docker Compose reports a runtime failure.

**Request:**
```json
{
    "name": "my-stack",
    "compose_content": "version: '3.8'\nservices:\n  web:\n    image: nginx:alpine",
    "env_content": "PORT=80\n",
    "target_service": "web",
    "extra_files": [
        { "path": "nginx/nginx.conf", "content": "worker_processes 4;\n" },
        { "path": "certs/ca.pem", "content_b64": "Q0EtQllURVMK", "mode": "0600" }
    ],
    "remove_files": ["nginx/old.conf", "legacy-seed"]
}
```

`extra_files` and `remove_files` are the same fields, with the same validation,
limits and rollback behaviour as in
[POST /agents/{id}/stacks](#post-agentsidstacks); `remove_files` entries may name
a directory. They are additive: the agent writes and deletes exactly the paths
listed and touches nothing else, so a file that is not mentioned stays on disk
byte-for-byte with its mtime intact. A rename must be sent as a removal of the
old path **and** a write of the new one; sending only the new path leaves the old
copy behind.

An invalid `target_service` is `400`, before anything is written. A compose YAML
validation error, or any rejection in the file transaction, answers `422` with an
object carrying `error` and `result`, where `result` is the partial
`ReconcileResult` or `null` when the failure happened before one existed. The file
changes are rolled back before that response is written. `PUT` is accepted as a
synonym of `POST`.

### GET /agents/{id}/stacks/{stackName}/config/file

Read one custom file from the stack directory, for the editor to show lazily.
Requires `stacks_secrets:read`, since a stack's custom files routinely hold
certificate keys. The `path` query parameter is required and is stack-relative;
the `name` the agent needs is taken from `{stackName}`.

`200` response:
```json
{ "path": "nginx/nginx.conf", "content": "worker_processes 4;\n", "binary": false, "size": 20 }
```

`path` echoes what the caller sent, so a client can match the response to the row
it clicked, and `size` is the on-disk size, not the length of what was returned.
For a file containing a NUL byte or that is not valid UTF-8, `binary` is `true`
and `content` is empty; the bytes are withheld rather than mangled. Valid UTF-8
is required in addition to the NUL probe because re-saving a UTF-16 asset as
UTF-8 corrupts every non-ASCII byte invisibly.

Status codes:

- `400` - the path escapes the stack directory, is absolute or drive-qualified,
  contains a NUL, names an engine-owned file (`.env`, `docker-compose.yml`,
  `docker-compose.yaml`, `compose.yml`, `compose.yaml`, `.conman.spec.json`,
  `.conman.import.json`), names an excluded path (`.git`, `node_modules`,
  `__pycache__`, `.DS_Store`, `*.bak`, `*.tmp`, and friends), or the target is a
  directory, a symlink, missing, or larger than 8 MiB. A missing or invalid stack
  name and a missing `path` are `400` too.
- `404` - the stack directory could not be resolved, including the usual case of
  a containerised agent that has not been mounted onto it.
- `405` - any method other than `GET`.

### Import and export

Every route below is proxied to the agent on the target host and requires
`stacks:write` **and** the `stacks` licence feature; on a plan without it they
answer `403 {"license_required":true,"feature":"stacks"}`. The agent-side
endpoints they forward to are documented in
[Agent Direct API](#agent-direct-api-apistacks).

Import is two-step: a preview call returns an `import_id` plus a description of
what the import would do, and the commit call applies it. **Nothing touches
managed storage until the commit.** A preview is valid for 30 minutes and can be
committed once; an expired or already-used id returns `410 Gone` and the preview
has to be re-run.

The optional fields `name`, `compose_file`, `extra_compose_files`, `include_env`
and `replace` are understood by every call in this family (for the archive
preview they are query parameters, since the body is the upload), including the
commit; where a value is given on both calls, the one on the commit is what is
applied.

#### POST /agents/{id}/stacks/import/archive

Preview an uploaded archive. `multipart/form-data` with a single file field
named `file`; the filename must end in `.zip` — `tar`, `tar.gz` and other
archives are rejected with `400`. Tuning goes in the **query string**, not the
body:

| Query parameter | Meaning |
|---|---|
| `name` | Stack name to suggest. Otherwise the wrapper directory, else the compose filename. Normalised to a valid Compose project name. |
| `compose_file` | Which compose definition to use, as a source-relative path, when the tree holds more than one. |
| `include_env=true` | Adopt the source's `.env`. Default false, which drops it and warns. |
| `replace=true` | Permit overwriting an existing managed stack of the same name. |
| `extra_compose_files` | Comma-separated additional definitions, applied with `-f` after the base file. |

Uploads are capped at 80 MiB, and the extracted tree at 2 000 entries / 8 MiB
per file / 64 MiB total / 200:1 expansion ratio. Path traversal, absolute paths,
drive letters and symlink or special-file members are refused rather than
sanitised.

#### POST /agents/{id}/stacks/import/directory

Preview a directory that already exists on the agent's host.

**Request:**
```json
{
    "directory": "/srv/deployments/web",
    "name": "web",
    "compose_file": "docker-compose.yml",
    "include_env": false,
    "replace": false
}
```

`directory` is required; the rest are optional. The path must fall inside the
agent's `CONMAN_IMPORT_ROOTS` allow-list — when that variable is unset, only the
agent's own stack storage root qualifies, which is what makes "duplicate this
stack" work with no configuration. Anywhere else is `400`.

#### POST /agents/{id}/stacks/import/git

Preview a git repository. The clone runs on the agent host.

**Request:**
```json
{
    "url": "https://github.com/acme/stack.git",
    "ref": "1.4.0",
    "subdir": "deploy",
    "name": "web",
    "compose_file": "docker-compose.yml",
    "include_env": false,
    "replace": false,
    "username": "git",
    "password": "<token or password>",
    "private_key": "-----BEGIN OPENSSH PRIVATE KEY-----\n...",
    "passphrase": "<if the key is encrypted>"
}
```

Only `url` is required. `ref` may name a branch or a tag (tried in that order);
`subdir` imports a subdirectory of the repository instead of its root. When
`name` is omitted the stack is named after the repository. Accepted URL schemes
are `http(s)://`, `ssh://`, `git://` and scp-style `git@host:org/repo.git`;
`file://` is accepted only when the path is inside the agent's allow-listed import
roots (its own stack storage root when `CONMAN_IMPORT_ROOTS` is unset). A URL
with credentials embedded in it is rejected — supply them as fields. ssh needs a
`private_key` (username/password over ssh is not supported); DSA keys are
refused. Clones are shallow and single-branch, submodules are not fetched, `.git`
is removed from the result, and the operation is bounded by a 120-second timeout.

`username`, `password`, `private_key` and `passphrase` are used for this one
request only: they are cleared as soon as the clone returns, are never persisted,
and never appear in a response.

**Response from any of the three preview endpoints (200):**
```json
{
    "import_id": "9f3c1e...32 hex chars...",
    "expires_in": 1800,
    "preview": {
        "source_kind": "git",
        "suggested_name": "web",
        "root_prefix": "stack-main",
        "compose_candidates": ["docker-compose.yml", "docker-compose.prod.yml"],
        "base_file": "docker-compose.yml",
        "env_file": ".env",
        "env_example_file": ".env.example",
        "files": [{ "path": "app/Dockerfile", "size": 412 }],
        "total_bytes": 20480,
        "services": ["db", "web"],
        "warnings": ["2 compose definitions found; using docker-compose.yml. Pick another if this is not the one you meant."],
        "refused": ["app/link: symlinks are not imported"],
        "ref": "1.4.0",
        "commit": "4f2a..."
    }
}
```

`files` is relative to `root_prefix` when one was stripped. `env_file` is present
only when the environment was adopted. `ref` and `commit` are set for git
imports. A source with no compose definition in it is `400`, naming the filenames
it looked for.

#### POST /agents/{id}/stacks/import/commit

Apply a previewed import. Nothing else in the flow writes to managed storage.

**Request:**
```json
{
    "import_id": "9f3c1e...",
    "name": "web",
    "compose_file": "docker-compose.yml",
    "extra_compose_files": ["docker-compose.prod.yml"],
    "include_env": false,
    "replace": false
}
```

`import_id` is required; the other fields may refine the preview before it is
applied. The tree is re-rooted at the base compose file's own directory, because
Docker resolves relative build contexts, `env_file` and volume paths against the
base file rather than the project root — so files *above* that directory are not
imported and are reported in `warning` / `outside_source_root` instead of being
silently relocated. The base definition is written as `docker-compose.yml` and
`.conman.import.json` records the provenance (source kind, ref, commit, original
base filename, extra `-f` files). An existing stack of the same name is
`409 Conflict` unless `replace` is set, and a replacement backs up the previous
tree first.

`extra_compose_files` is not just recorded — every later operation on that stack
(`up`, `restart`, `down`, and config reconcile) passes the merge set to Compose in
the order stored in the sidecar, base file first. Compose merges `-f` arguments
left to right with later files winning, so the order the import recorded is the
order that deploys, and the `prod.yml`-style override you imported is actually
applied rather than left on disk unused. An override listed in the sidecar that
has since been deleted is skipped with a warning rather than failing the deploy;
the surviving file set is reported in the reconcile response's `compose_files`
field, so what was applied is inspectable rather than assumed.

**Response (201):**
```json
{
    "status": "imported",
    "stack": {
        "name": "web",
        "directory": "/var/lib/conman/stacks/web",
        "compose_file": "/var/lib/conman/stacks/web/docker-compose.yml",
        "env_included": false,
        "files": ["app/Dockerfile"],
        "outside_source_root": ["../shared/config/nginx.conf"]
    },
    "backup": true,
    "message": "Imported. Deploy it to start the services.",
    "warning": "1 file(s) above the compose file's directory were not imported: ../shared/config/nginx.conf"
}
```

`backup` reports whether a pre-existing stack was snapshotted before being
replaced; `warning` is present only when files could not be carried. `stack` also
echoes the applied `preview` and the stack's `spec`. Committing does not deploy
the stack.

#### GET /agents/{id}/stacks/{stackName}/export/summary

Describe a prospective export so the caller can warn about secrets before
producing one.

**Query parameters:** `env` — `exclude` (default), `names`, or `include`.

**Response (200):**
```json
{
    "files": ["docker-compose.yml", "app/Dockerfile"],
    "total_bytes": 20480,
    "env_included": false,
    "env_keys": ["POSTGRES_PASSWORD", "SESSION_SECRET"]
}
```

`files` is what the archive would contain, so it already reflects the policy.
`env_keys` lists the variable *names* present in the stack's `.env` under any
policy — never the values — precisely so an `include` export can show what it is
about to carry. Agent bookkeeping — `.conman.spec.json`, `.conman.import.json` and
any `*.bak` or `*.tmp` copy of them, which includes the `.env.bak` snapshot ConMan
takes before each deploy — is excluded from every export, along with symlinks and
VCS and dependency directories. Those exclusions hold even under `env=include`.

#### GET /agents/{id}/stacks/{stackName}/export/archive

Stream the stack as a zip download. Same `env` parameter as the summary. The
response is `application/zip` with
`Content-Disposition: attachment; filename="<stackName>.zip"`.

Under `exclude`, `.env` is omitted entirely; under `names`, `.env` is replaced by
a generated `.env.example` containing the key names with empty values (source
comments are dropped, since a comment can itself carry a value); under `include`,
`.env` is copied verbatim.

#### POST /agents/{id}/stacks/{stackName}/export/git

Push the stack directory to a git remote.

**Request:**
```json
{
    "name": "web",
    "url": "https://github.com/acme/conman-stacks.git",
    "ref": "main",
    "message": "Publish web stack",
    "author": "Ops",
    "email": "ops@example.com",
    "force": false,
    "include_env": false,
    "username": "git",
    "password": "<token or password>",
    "private_key": "",
    "passphrase": ""
}
```

`name` and `url` are required. `name` is what the agent resolves, so it must
match the `{stackName}` in the path — the proxy forwards the body untouched and
does not inject the path segment. `ref` defaults to `main`; `message`, `author`
and `email` default to `Update stack from ConMan` and `ConMan <conman@localhost>`.
`include_env` defaults to `false` and filters the tree *before* it is copied, so a
push cannot publish the environment by accident.

The commit is built in a scratch clone, never in the stack directory, so the live
stack never gains a `.git`. If the remote branch exists its history is kept and
one commit is added on top; an empty remote gets an initial commit, and so does a
branch that does not exist yet — pushing to `ref=release/v1` creates that branch.
`force` is `false` by default and a rejected non-fast-forward is reported (`409`)
rather than overwritten.

A `file://` push target is checked against the same allow-listed import roots as a
clone, and for the same reason: a push writes into the repository on the agent's
host, so it must be a destination the operator agreed to publish. Outside those
roots the push fails with *"outside the allowed import roots"* (`400`). Prefer
`http(s)://` with a scoped token. See
[git behaviour and caveats](CONFIGURATION.md#git-behaviour-and-caveats).

**Response (200):**
```json
{ "status": "pushed", "commit": "4f2a1c..." }
```

When the remote already matches the stack there is nothing to publish, and that is
a success rather than a failure — the same `200` with an empty commit:
```json
{ "status": "unchanged", "commit": "" }
```
The UI reports "nothing to publish" instead of an error. Note that `.env`, `*.bak`
and the agent's own bookkeeping files are filtered out of the tree either way.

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

## Agent Direct API (`/api/stacks`)

Agents expose the same stack import/export operations on their own listener
(`SCRAPE_PORT`, default `5073`), authenticated with `X-Agent-Token` like every
other agent route. `/api/v1/agents/{id}/stacks/...` forwards to these; the paths
below are what actually run on the host, and are useful when scripting an agent
directly. Request and response shapes are identical to the proxied routes
documented in [Import and export](#import-and-export), with two differences:
there is no `{id}`, and the stack name is a `name` query parameter rather than a
path segment.

| Method | Path | Purpose |
|---|---|---|
| `POST` | `/api/stacks/import/archive` | Preview a `.zip` upload (field `file`; tuning via query: `name`, `compose_file`, `include_env`, `replace`, `extra_compose_files`) |
| `POST` | `/api/stacks/import/directory` | Preview an on-host directory |
| `POST` | `/api/stacks/import/git` | Preview a git clone |
| `POST` | `/api/stacks/import/commit` | Apply a previewed import — `201` |
| `GET` | `/api/stacks/export/summary?name=X&env=…` | Describe a prospective export |
| `GET` | `/api/stacks/export/archive?name=X&env=…` | Stream the stack as a zip download |
| `POST` | `/api/stacks/export/git` | Push the stack directory to a remote |
| `GET` | `/api/stacks/config/file?name=X&path=REL` | Read one custom file from the stack directory |
| `POST` | `/api/stacks/scale?name=X` | Set one service's replica count. Body `{"service":"web","replicas":3}`; returns `200 {"service","replicas"}` |


The config and deploy routes sit on the same listener under the same rule
(`GET`/`POST`/`PUT /api/stacks/config` and `POST /api/stacks`), with the stack name
in the query string or the body, and accept the `extra_files` / `remove_files`
fields documented in [POST /agents/{id}/stacks](#post-agentsidstacks).


`/api/stacks/scale` persists the count in `conman.scale.override.yml` in the stack
directory and converges that one service, so later `up` and restart calls keep it.
It returns `400` when the service is unknown, the count is outside `0`–`100`, or the
service pins `container_name` or publishes a fixed host port (remove the host port to
scale it). It returns `501` with `compose.scale` in the body when the host has no
compose path (for containerd, no host `nerdctl`).

`env` accepts `exclude` (default) and `names`; `include` (or the alias
`values`) copies `.env` verbatim, and `example` is accepted as an alias of
`names`. An unrecognised value falls back to `exclude` rather than failing.

`POST /api/stacks/export/git` names the stack in the body's `name` field, not the
query string.

Status codes for this family are chosen so a client can react without parsing
text:

- `400` — the request itself is wrong: no archive or a non-`.zip` filename, a
  missing `directory`/`import_id`, a directory outside the import roots, a
  `file://` repository outside those roots (clone or push), an oversize tree, a
  `ref` that exists on neither as a branch nor as a tag, a git URL in a scheme
  go-git cannot use, a name that cannot be normalised into a valid project name, a
  source with no compose definition.
- `404` — no such stack directory.
- `409` — a stack of that name already exists (retry with `replace`), or the remote
  rejected a non-fast-forward push (retry with `force`, or publish from a branch
  that descends from the remote's).
- `410` — the `import_id` expired or was already committed; re-run the preview.
- `500` — everything else, including rejections raised deep in the engine whose
  message does not match `writeStackError`'s rules: an archive entry that escapes
  the destination, a clone timeout, and a base compose file that fails validation.
  (A remote that cannot be read answers `404`, because its message contains "not
  found".) A push that found nothing to commit is *not* an error — it answers
  `200 {"status":"unchanged"}`. The engine's own message is always the response
  body, so read it rather than the code.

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

Docker disk usage. Requires the `volume_sizes` license feature, like its
agent-proxied twin `GET /agents/{id}/system/df`.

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
- `403` -- Forbidden (insufficient permissions, a licence-gated feature on a plan that lacks it, or `/metrics` from a non-loopback caller without `X-Master-Key`). A licence gate answers `{"error":"...","license_required":true,"feature":"<code>"}`.
- `404` -- Not found
- `409` -- Conflict (a stack of that name already exists; stack import commit)
- `410` -- Gone (a stack import preview expired or was already committed)
- `429` -- Rate limited (`POST /auth/login`, per source IP; response carries `Retry-After: 30`)
- `500` -- Internal server error
- `502` -- Bad gateway (agent unreachable)
- `503` -- Service unavailable (health check failed)
