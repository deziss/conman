# Conman - Multi-Host Container Management Platform

## Project Overview

Conman is a web-based container management platform for monitoring and managing Docker/Podman/containerd containers across multiple hosts. It consists of three components:

- **Backend** (`backend/`) - Go REST API server (Chi router, GORM, SQLite/PostgreSQL)
- **Agent** (`agent/`) - Lightweight Go binary deployed on each monitored host
- **Frontend** (`frontend/`) - React 19 SPA (TypeScript, Vite, Tailwind CSS)

## Build & Run

```bash
# Full stack (docker compose)
docker compose -f docker-compose.simple.yml up --build -d

# Backend only
cd backend && go build -o conman-server ./cmd/server

# Agent only
cd agent && CGO_ENABLED=0 go build -o conman-agent ./cmd/agent

# Frontend dev
cd frontend && npm install --legacy-peer-deps && npm run dev

# Frontend build
cd frontend && npm run build
```

## Architecture

### Data Flow
```
Container Runtime (Docker/Podman/containerd)
    -> Agent (collects containers, images, metrics, networks, volumes)
    -> Backend (receives reports via HTTP POST /api/v1/agents/{id}/report, stores in AgentState, derives history into internal/tsdb)
    -> Frontend (fetches from /api/v1/agents/{id}/*)
```

Reports are an agent **push** over HTTP, not a WebSocket. The pull side is narrower: the event poller (`api/event_poller.go`) asks scrape/hybrid agents for `GET /api/events` every 5s, and after a mutation the backend pulls a fresh full report with `POST /api/refresh` (see "Reports / history" below). WebSockets remain for exec, logs and live stats.

### Key Pattern: Agent-Based Endpoints
The frontend primarily uses agent-based API endpoints (`/api/v1/agents/{id}/...`), NOT the local Docker endpoints (`/api/v1/docker/...`). When adding features that need computed/enriched data:
- The agent sends raw `protocol.*` types via reports
- The backend `GetAgent*` handlers in `agents.go` must transform/enrich data before returning to the frontend
- See `GetAgentImages` and `GetAgentContainers` for examples of merging metrics and computing status

### Stack Import / Export: preview, then commit
Import is deliberately two calls (`agent/internal/agent/api_import_export.go`): a preview endpoint stages and describes a source and returns `{import_id, preview, expires_in}`, and `POST /api/stacks/import/commit` is the only call that writes to managed storage. Do not collapse them — the dry run is the feature.

- Preview ids live in `StagingStore` (in-memory, 30-minute TTL, 32 max). An agent restart clears them, so a commit can legitimately fail with `410 Gone`; the client re-runs the preview rather than the code persisting staging state.
- `CommitImport` re-roots the tree at the **base compose file's own directory** (Docker resolves relative build contexts/`env_file`/volumes against the base file, not the project root) and always writes it as `docker-compose.yml`. Files above that directory are reported in `ImportResult.OutsideSourceRoot`, never relocated. Replacing a stack is staged through `<dir>.replacing` with rollback, so a mid-way failure leaves the working stack intact.
- Sources: `.zip` upload (extension checked, `tar` unsupported), on-host directory, git clone. `CONMAN_IMPORT_ROOTS` (a `filepath.SplitList` list) gates directory imports **and** `file://` git URLs in both directions — `CloneTo` and `PushDir` both call `validateLocalGitURL`, because a `file://` push is a write into a repository on the agent's host. Unset means *only the agent's stack storage root*, not "anything on the host". Never widen that default.
- All untrusted paths go through `SafeRelativePath`/`ResolveContained` **before** any syscall, and archive entries are validated before extraction. Symlink/special-file members are refused, not sanitised. Junk paths are skipped via `IsJunkPath` — note `dist/` and `vendor/` map to `false` on purpose, they are real build inputs.
- git is go-git, which implements `http(s)://`, `ssh://` and `git://` in pure Go. **`file://` shells out to the real `git` binary**, which is why the agent's runtime image installs `git` next to `docker-cli` — do not drop it from the Dockerfile without expecting `file://` import/export to fail with `exec: "git": executable file not found in $PATH`. Unit tests cannot catch that, because the developer's machine has git. `CloneTo` is shallow/single-branch and deletes `.git`; `PushDir` commits in a scratch clone so the live stack directory never gains a `.git`, keeps remote history, and creates a `ref` (branch) that does not exist yet. ssh host keys are **not** verified (no interactive way to confirm a fingerprint) — that is a known caveat, not an oversight.
- Credentials (`GitAuth`) exist only for the duration of one request: they are zeroed right after the clone, never persisted, never returned, and `GitAuth.String()`/`redactURL` keep them out of logs and out of `.conman.import.json`. Do not add them to a stored model.
- Export excludes `.env` unless the caller asks (`EnvExportExclude` default, `Names` = generated `.env.example`, `Include` = verbatim), and the git export filters the tree *before* copying it. `IsInternalStackFile` (`safepath.go`) is the single definition of agent bookkeeping — `*.bak`, `*.tmp`, `.conman.spec.json`, `.conman.import.json` — and **every** path out of a stack directory must consult it: `exportedFileNames` (zip), `replaceWorkingTree` (git) and `copyStackTree` (replace). `CreateStackBackup` snapshots `.env` as `.env.bak` before deploys, so missing one of these filters publishes the previous secrets while looking compliant. These stay excluded even under `Include`; `.env.production`/`.env.example` are real `env_file:` inputs and must survive.
- Errors that a client must react to are sentinels matched with `errors.Is` in `writeStackError`, not substrings: `ErrRefNotFound`/`ErrInvalidGitURL` → `400`, `ErrNonFastForward` → `409`. A push with no changes is a *success*: `stack.ErrNothingToPush` becomes `200 {"status":"unchanged","commit":""}`, never a 5xx.
- Staging trees must never outlive their entry. `stagingEntry.remove()` deletes `cleanupRoot` (which for a git preview is the temp root holding the whole clone), not just `dir`, and `NewStagingStore` sweeps older-than-TTL `conman-stack-stage-*` / `conman-stack-git-*` from `TMPDIR` at startup because the registry is in-memory.
- On the server side all seven operations are proxied under `/api/v1/agents/{id}/stacks/...` in `agent_proxy.go`, registered in `agents.go` on `stacks:write`.

### Stack scale (`POST /api/stacks/scale`)
- Body `{"service","replicas"}` (0..100). The count is written to `conman.scale.override.yml` in the stack directory, which `stack.ResolveComposeFiles` appends last, so every `up`, `restart`, reconcile and `down` keeps it, including `up -d --remove-orphans`.
- `ValidateScaleTarget` rejects a service with `container_name` or a fixed host port (`"8080:80"`, `published:`) with `ErrScaleInvalid`, which maps to 400. Random host ports are fine.
- `ComposeRunner.Scale` restores the previous override file if compose fails. The file is real compose input: exports keep it, and `IsInternalStackFile` does not treat it as bookkeeping.
- Scaling a stack through the server proxy needs `compose.scale` on the host: `docker compose` or `podman` (docker CLI), or `nerdctl compose` on containerd.

### Namespaces (scopes) and runtime events
- `backend/internal/workloads/` owns the read model. `scope.go` `Classify` assigns each container exactly one primary scope by precedence, first match wins: k8s/<cluster>/<ns>, swarm/<clusterID>/<stack>, conman/<ns>, podman/<host>/<pod>, compose/<host>/<project>, containerd/<host>/<ns>, standalone/<host>. Compose and containerd keys include the host on purpose, so same-named projects on different hosts never merge. `ownership.go` derives ownership on the server; protocol carries raw facts only. `readmodel.go` reads `agent_snapshots` on Postgres (shared across backend instances, 3s cache) and in-memory state on SQLite (ADR 0001).
- `backend/internal/events/` stores `runtime_events` through a buffered writer. Events are tagged with scope, workload and pod at ingest from the container's current labels. Retention is `EVENTS_RETENTION` (7d). Live streaming uses cursors, with Postgres `LISTEN/NOTIFY` across instances and a 2s poll fallback. This is separate from the Enterprise `activities` audit log; do not merge them.
- `backend/internal/lease/` holds `controller_leases` with fencing tokens. Any background controller that writes to agents must hold a lease, because `docker-compose.scaled.yml` runs several backends.
- Consolidated logs: agent `WS /api/logs/multi` (≤200 targets, add/remove control frames, 2000 lines/s/container cap) → `backend/internal/logfanout` hubs (one per scope+filters, k-way merge with 300ms watermark, ring buffer, idle TTL; per instance, never shared) → browser `WS /api/v1/scopes/logs`, gated by `log_aggregation` (Pro+) and `containers:read`. Frontend `components/workloads/ScopeLogViewer.tsx`.
- Swarm services: any Docker **manager** agent reports `AgentReport.Services` (`agent/internal/runtime/swarm.go`, capability `swarm.services`, manager-only; Podman and containerd report it unsupported). `backend/internal/api/swarm.go` dedupes clusters by `ClusterID`, routes writes (`/api/v1/swarm/clusters/{clusterId}/services/{serviceId}/scale|restart|rollback`, logs WS) to any reachable manager with failover, and elects one reporter per cluster for `source: swarm` runtime events. Gated by `swarm` (Pro+); Casbin `swarm` read for viewer, write for operator. Worker hosts reach their cluster scope through the manager's node list (next bullet). Never run `docker swarm init` on a developer's own daemon to test this.
- Swarm worker placement: a worker cannot read the cluster ID from its own daemon, but it does know its node ID (`HostInfo.Swarm.NodeID`), and a manager reports the swarm's member list as `AgentReport.SwarmNodes` (raw `protocol.SwarmNode`: id, hostname, role, state). `workloads.SwarmNodeClusters` (`workloads/swarmnodes.go`) turns the managers' reports into a node-to-cluster index, and `Classify` uses it (`Input.SwarmClusters`) so a worker's containers land in `swarm/<clusterID>/<stack>` with the managers' services. Order: the cluster ID the host reports itself, then the index by node ID (falling back to the `com.docker.swarm.node.id` task label when the host reports no node ID), then `swarm/<hostId>/<stack>` for a worker no manager lists. Per cluster only the freshest manager's list is used, so a removed node drops out as soon as a fresher manager reports without it, while a manager that went quiet keeps its last list (workers do not flap to host scopes during an outage). Both read paths build the same index: `Build` from the in-memory registry on SQLite and from `agent_snapshots` on Postgres (`snapshotDoc.SwarmNodes` mirrors the `swarm_nodes` tag of `AgentState`). Event tagging uses `AgentHandler.swarmNodeClustersLocked`, a 5s cache over this instance's in-memory agents, dropped by `applyReport` when membership changes; on a multi-instance deployment it only sees the managers that instance holds, so events from a worker whose manager reports elsewhere can still be tagged with the host scope, and events stored before the manager's node list arrived keep their old scope. Managers on an older agent send no node list, so their workers stay host-scoped until upgraded.
- Replica groups: `backend/internal/replicas/` (pure `planner.go`, `validate.go`, `controller.go`, plus `trigger.go` for events and `pull.go` for images) with `models.ReplicaGroup` and `api/replica_groups.go` (`/api/v1/replica-groups*`, gated `replica_groups` Pro+, Casbin `replicagroups`). The controller holds the `replica-controller` lease, reconciles every 15s from the workloads read model, and acts only on containers labelled `io.conman.replicagroup` + `io.conman.namespace` of a stored group; every action is a `replica_controller` runtime event. `POST /validate` takes an optional `id` so an edit does not flag its own name as a duplicate. It keeps copies running and is not a scheduler: never add service discovery, load balancing or cross-host failover without a plan.
  - **Events wake it early, the tick stays.** `Run` subscribes to `events.Stream` (`StreamSource`), which on Postgres carries every instance's events. A `die`, `kill`, `stop`, `oom` or `destroy` for a `conman/<ns>` scope with a workload (and not the controller's own `source`) starts a 1.5s window; the burst is one pass over only the groups it named, and no sooner than one window after the last. Standbys ignore events, and an event pass takes the lease and re-fences like a tick. The 15s tick is the fallback for dropped events, unlabelled containers and backoffs that elapse between events. Passes never overlap (`passMu`).
  - **An event pass never trusts a stale snapshot.** Agents report every ~10s, so the stored snapshot can show a dead replica as running, or a removed one as present. The event pass first calls `AgentClient.Refresh` (the agent's `POST /api/refresh`, the call `proxyMutation` makes) for each host named by the events, then re-reads the fleet until that host's `LastReport` is newer than the refresh began (Postgres writes snapshots asynchronously; `FreshWait` 2s). A host that fails or never catches up is held: it is set unreachable for the pass, so the planner neither creates nor removes there. Any pass also holds a host the controller changed within `MutationSettle` (12s) whose newest report predates that change, which is what stops a second pass from creating a duplicate while the first one's replica is not in any report yet. Crash backoff (`restarts`) is unchanged and applies to event passes.
  - **Images are pulled before create.** For each create the controller asks `HasImage` (agent `GET /api/images/inspect`, local only) and, if absent, `Pull` (agent `POST /api/images/pull`, exactly the template's tag or digest reference) once per (host, image) per pass, writing a `replica_pull` event. A host without `image.pull` is not asked and the create is attempted anyway. A failed pull is a `replica_failed`, skips creates for that image on that host with the 10s-to-5m `Backoff`, and the planner skips the host (`Host.PullBlocked`) meanwhile. Pulls run for the whole batch before any remove, so a rolling replacement never takes the old replica down for a create that cannot start, and the lease is renewed while a pull runs. `Pull` reads the whole progress stream because a failed pull is an error object inside a 200 response. The agent's pull route falls back to a blocking `PullImage` when the runtime cannot stream (containerd), instead of a 501.
- API: `/api/v1/scopes*`, gated by `workloads` (every tier) and `workloads:read`. Frontend: `pages/Namespaces.tsx`, `pages/NamespaceDetails.tsx`, `components/workloads/*`; cross-host container route `/hosts/:agentId/containers/:id`.

### Reports / history

Agents report; the backend derives history from those reports. Per-agent samples and events go through `tsdb.Deriver` into a `tsdb.Store` (`METRICS_BACKEND`: `sql`, the default, or `clickhouse`). Invariants that are easy to break and not obvious from the code:

- **Write workers are sharded by agent ID.** `AgentHandler.writeQueues` is one queue per worker and `shardFor` hashes the agent ID, so all of one agent's reports *and* events land on the same worker in arrival order. The `Deriver` keeps per-agent baselines (previous counters, image set, build cache) and needs that order. Do not replace it with one shared queue, and do not write history from any other goroutine; events enter through `ingestEvent` on the same shard.
- **Replays produce no diffs.** A report whose timestamp is older than the newest one already seen for that agent (the agent's buffer flushing after an outage) is written at its own timestamp but updates no baseline and yields no built/removed/build-cache diffs. Timestamps more than a minute ahead of the backend clock are clamped.
- **`DiskUsage` is one-shot.** The agent attaches `AgentReport.DiskUsage` only to the first report after each `DISK_USAGE_INTERVAL` poll (`agentExtras.diskPending`). `nil` means "not refreshed this time", never "no volumes / no build cache". The backend keeps the last non-nil value in `AgentState.DiskUsage`; `GPUs` are replaced on every report. Runtimes without `system df` (containerd, Podman CLI) never send it.
- **`proxyMutation` refreshes state before responding.** Every mutating agent proxy in `agent_proxy.go` (container/image/volume/network/stack operations and all five prunes) must use `proxyMutation`, not `proxyRequest`. It proxies into a buffered response and, on a 2xx, calls the agent's `POST /api/refresh` (10s budget), feeds the result through `applyReport`, then writes the response. Without it the dashboard shows the pre-mutation inventory for up to about 20s (agent collect tick plus push tick). Long stack operations use `proxyLongMutation`, which refreshes in the background. Refresh failures are only logged. `applyReport` is the single state-apply path for pushes and refreshes. On the frontend, call `invalidateHost(hostId)` from `CacheContext` after a mutation and refetch with `forceRefresh`.
- **"Built" images are a heuristic.** `diffImages` calls a newly appeared image `built` when it has no `RepoDigests` and no pull/load event for it was seen in the last 15 minutes (`recentWindow`); with `RepoDigests` it is `pulled`. It is inferred from the inventory diff, not reported by the runtime, so do not present it as exact.
- **Licence and RBAC split.** `/reports/*` sits behind `RequireFeature("reports")` plus `reports:read` (Pro and above). `GET /agents/{id}/history` is deliberately **not** feature-gated, only `reports:read`, because dashboard history is a Community feature. Both are registered in `registerReportRoutes`. The `reports` resource is in the viewer bootstrap policy in `authz/casbin.go`, which runs on every start, so existing installs pick it up.
- **Rollups are written by Go on every SQL backend, including Timescale.** `sqlstore/rollup.go` fills `*_5m`/`*_1h` and enforces retention under `pg_try_advisory_lock`; `runHistoryMaintenance` runs it at boot and every 5 minutes. Timescale only adds hypertables, and, when `timescaledb.license = 'timescale'`, compression and retention policies; the Apache `-oss` build keeps the Go retention. There are no continuous aggregates because the rollup tables must stay plain tables with the same columns on every backend. ClickHouse uses materialized views and `TTL` instead. `PlanFor` picks the source: raw up to 6h, 5m up to 7d, else 1h.
- **Per-container GPU attribution** maps `nvidia-smi` compute-process PIDs to containers via the runtime's `ContainerTop` (host PIDs), trying containers that requested GPUs (inspect cache) first and a rate-limited full scan for the rest. That is why the agent needs GPU device access but not `pid: host`, and why containerd and Podman CLI only get host-level GPU.
- **Protocol additions are `omitempty` raw facts** so old agents and new backends interoperate in both directions; derived values (rates, warnings, uptime) are computed in the backend.
- **Tests.** `tsdb/storetest` always runs against SQLite; it runs against PostgreSQL, Timescale and ClickHouse only when `CONMAN_TEST_PG_DSN`, `CONMAN_TEST_TIMESCALE_DSN` or `CONMAN_TEST_CLICKHOUSE_DSN` is set.

### Authentication
- JWT-based auth via `POST /api/v1/auth/login` with `{"username": "...", "password": "..."}`
- Agent auth via PSK token (`X-Agent-Token` header)
- RBAC via Casbin (`internal/authz/`)

## Project Structure

### Backend (`backend/`)
- `cmd/server/main.go` - Entry point, route registration
- `internal/api/agents.go` - Agent management, container/image endpoints with enrichment
- `internal/api/containers.go` - Local Docker container operations
- `internal/api/docker.go` - Local Docker image/system operations
- `internal/api/auth.go` - Authentication
- `internal/models/models.go` - Response models for local Docker endpoints
- `internal/service/stats_collector.go` - Local container stats collection
- `internal/service/registry.go` - Image update checking
- `internal/middleware/` - Auth, RBAC middleware
- `internal/config/` - App configuration
- `internal/tsdb/` - Agent history store (replaced `internal/metrics/`): `store.go` (`Store` interface), `derive.go` (`Deriver`: rates, image built/pulled/removed and build-cache diffs), `types.go` (`Batch`, row types, `Retention`, `PlanFor`), `sqlstore/` (SQLite/PostgreSQL/Timescale through GORM: `store.go`, `series.go`, `rollup.go`, `timescale.go`), `chstore/` (ClickHouse), `open/` (factory driven by `METRICS_BACKEND`/`METRICS_DATABASE_DSN`), `storetest/` (the contract suite every backend must pass)
- `internal/api/reports.go` - `GET /agents/{id}/history` and `/agents/{id}/reports/{images,containers,volumes}` (+ `containers/{cid}/series`), range parsing, "warnings now", CSV export
- `pkg/protocol/types.go` - Shared types between agent and backend (Container, Image, ContainerMetrics, etc.)

### Agent (`agent/`)
- `cmd/agent/` - Entry point
- `internal/agent/api.go` - Agent HTTP API handlers
- `internal/agent/api_import_export.go` - Stack import/export handlers (`/api/stacks/import/*`, `/api/stacks/export/*`), `writeStackError` status mapping, `importRoots()` (`CONMAN_IMPORT_ROOTS`)
- `internal/agent/collector.go` - Collects containers, images, networks, volumes from runtime
- `internal/agent/api_refresh.go` - `POST /api/refresh`: runs one collection synchronously and returns the full report (the backend calls it after a mutation)
- `internal/agent/inspect_cache.go` - Per-container inspect facts (restart count, exit code, OOM, health, GPU request), refreshed on first sight, `Status` change, event, or `INSPECT_INTERVAL`
- `internal/agent/disk_usage.go` - `system df` poller (`DISK_USAGE_INTERVAL`) and `mapDiskUsage` (volume/image/container sizes, build cache)
- `internal/agent/gpu_collect.go`, `internal/agent/agent_extras.go` - NVIDIA collection glue (`COLLECT_GPU`) and the state that attaches GPUs and the pending `DiskUsage` to each report
- `internal/gpu/` - `nvidia-smi` runner and parsers (host devices, compute processes, PID to container attribution); CGO-free on purpose
- `internal/stack/` - Managed stack storage and the import/export engine:
  - `storage.go` - `Storage{BaseDir}` (stacks live under `CONMAN_DATA_DIR/stacks`), `ValidStackName`, registry
  - `safepath.go` - Import limits (`MaxArchiveEntries`/`MaxArchiveFileBytes`/`MaxArchiveTotalBytes`/`MaxArchiveRatio`), junk filtering (`IsJunkPath`), internal bookkeeping (`IsInternalStackFile`), `IsComposeFileName`, `NormalizeProjectName`, `SafeRelativePath`, `EnsureContained`, `ResolveContained`
  - `importer.go` - `ImportFile`/`ImportPreview`/`ImportOptions`/`ImportResult`, `stageFromZip`, `stageFromDir`, `commonRoot`, `composeCandidates`, `buildPreview`, `ComposeServiceNames`
  - `import_commit.go` - `(*Storage).CommitImport`, `ImportMeta` + `.conman.import.json` (`ImportMetaFileName`, `WriteImportMeta`, `ReadImportMeta`)
  - `gitrepo.go` - go-git (`file://` needs the `git` binary the agent image installs): `GitAuth`, `ValidateGitURL`, `ValidatePrivateKey`, `CloneTo`, `PushDir`, `DefaultGitTimeout`, sentinels `ErrNothingToPush`/`ErrNonFastForward`/`ErrRefNotFound`/`ErrInvalidGitURL`
  - `staging_store.go` - `StagingStore` preview registry, `StagingTTL` = 30 min, `stagingEntry.remove()` + `sweepOrphans()` so clone roots cannot leak
  - `source.go` - Exported `Source` façade: `StageZip`/`StageDirectory`/`LoadStaged`/`Preview`
  - `export.go` - `ExportOptions`, `EnvExportExclude|Names|Include`, `WriteExportArchive`, `SummarizeExport`, `RenderEnvExample`, `exportedFileNames` (applies `IsInternalStackFile`)
  - `reconciler.go` - Zero-downtime convergence, `CreateStackBackup` (snapshots `.env` → `.env.bak`, which is why export must filter `*.bak`)
- `internal/runtime/runtime.go` - Runtime interface (abstraction over Docker/Podman/containerd)
- `internal/runtime/docker.go` - Docker/Podman implementation
- `internal/runtime/containerd_*.go` - containerd provider split by concern (provider/namespaces, inventory, lifecycle, logs, stats, exec, events, cri, caps); `internal/runtime/logparse/` - CRI, json-file and raw parsers with a rotation-aware follower; `internal/logdriver/` - the `conman-agent log-driver` binary log driver (`hostbin.go` stages a containerized agent's binary into `CONMAN_AGENT_HOST_BIN_DIR`); containerd Phase 2 adds `containerd_files.go`, `containerd_volumes.go`, `containerd_networks.go`, `containerd_df.go`, `containerd_create.go`, `containerd_images.go`, `nerdctl.go` (host nerdctl argv), `scale.go` (replica override) and `compose.go` (docker, podman and nerdctl compose runners)

**Runtime capability is not uniform, and the docs must not imply it is.** Verified by reading the providers:

- **Docker** — full support.
- **Podman** — full support *over its API socket* (the default; `NewPodmanProvider(socket, false)` delegates to `DockerProvider`). With `RUNTIME_USE_CLI=true` it is a degraded last resort: `ListContainers`, `InspectContainer`, `ListImages`, `ListNetworks`, `ListVolumes` return "not yet implemented" errors, so the dashboard renders empty, and logs / exec / file ops / per-container stats / disk usage / events return `ErrNotSupported`. Only start/stop/restart/kill/remove/pull/network-create work.
- **containerd** — native gRPC (`containerd/v2` client) for inventory across the watched namespaces (`CONTAINERD_NAMESPACES`, `?ns=` pins one), start/stop/restart/kill/pause/update/remove/top, exec (TTY and one-shot), cgroup-based stats, logs (CRI `log_path`, nerdctl json-file, conman's `binary://` log driver), and events. CRI sandboxes are hidden from the container list and reported as `Pods` (`kind: "cri"`). `K8S_CONTAINER_OPS=observe` and `K8S_PROTECTED_NAMESPACES` restrict kubelet-owned containers. Containerd Phase 2 (v1.8.0) adds these, with host binaries where noted: `ContainerCreate` (host `nerdctl run -d`, else host-network only); `ListContainerFiles`/`DownloadContainerFile`/`UploadToContainer` (running containers only, through `/proc/<pid>/root` with `securejoin.OpenInRoot`, falling back to `ls`/`tar` in the container); nerdctl-layout volumes (`NERDCTL_DATA_ROOT`); CNI conflist networks (`CNI_CONF_DIR`, created with `nerdctl network create` or a written bridge conflist); `SystemDiskUsage`; `PruneImages` and `PruneContainers`; and compose plus scale through `nerdctl compose`. Still `ErrNotSupported`: network connect (needs a re-create), volume browse, stack adopt and swarm (Swarm services are Docker-manager only). nerdctl must be installed on the agent host, never bundled. Callers must read the per-key `Capabilities()` map, not assume.
- **Image update checks** compare the local repo digests with the registry manifest digest (`runtime/registry_auth.go`: `CheckRegistryUpdate`, `ImageUpdateFromDigests`). Podman API mode, containerd and Docker share that decision. Registry credentials come from `DOCKER_CONFIG/config.json` (default `/root/.docker/config.json`); credHelpers are not read. Podman CLI mode cannot inspect images, so it reports not-supported.

`README.md` carries the per-operation matrix and `docs/SECURITY.md` the limitations table — keep all three in sync when the runtime layer changes. The air-gapped/multi-runtime positioning depends on these being accurate, not aspirational.

### Frontend (`frontend/`)
- `src/pages/` - Page components (Containers, Images, Networks, Volumes, Stacks, Dashboard, etc.)
- `src/components/` - Reusable components (InspectModal, Terminal, FileBrowser, etc.)
- `src/components/stacks/` - `StackConfigEditorModal`, `ImportStackModal` (zip / folder / git tabs → preview → deploy), `ExportStackModal` (zip download or git push, with the environment policy and its secrets confirmation)
- `src/contexts/` - React contexts (Auth, Host, Theme, Settings, Cache)
- `src/pages/Reports.tsx` + `src/components/reports/` (Images | Containers | Volumes tabs, CSV export; gated by `hasFeature('reports')`), `src/components/dashboard/HistoryPanel.tsx` (dashboard history, all tiers), `src/hooks/useTimeRange.ts` + `src/components/ui/TimeRangePicker.tsx` (range kept in the URL), `src/services/reports.ts`
- `src/services/api.ts` - Axios HTTP client
- `src/layouts/DashboardLayout.tsx` - Main layout with sidebar

## Licensing System

Conman sells its paid tiers through **Licencia** (`LICENCIA_URL`/`LICENCIA_API_KEY`, default tenant slug `deziss`), not Keygen.sh. The integration lives in `backend/internal/license/`: `licencia_client.go` owns the wire contract and crypto, `service.go` owns state transitions.

### Tiers

Licencia returns a *plan slug* (`pro`, `conman-enterprise`, or a custom name such as `conman-owner`) plus feature booleans and numeric limits. `tierForPlanSlug` maps the slug onto one of three internal capability tiers for display; the plan's own entitlements decide what actually works. An unknown-but-paid slug maps to `enterprise` capability on purpose, so renaming a plan in Licencia can never silently downgrade a customer.

| Tier | Max Hosts | Feature Codes |
|---|---|---|
| `community` | 1 | `alerts`, `trivy`, `com0_alerts`, `workloads` |
| `pro` | 10 | community + `stacks`, `multi_host`, `update_check`, `api`, `log_aggregation`, `swarm`, `replica_groups`, `reports` |
| `enterprise` | unlimited | all pro features + `rbac`, `audit_logs`, `air_gapped` |

`DefaultFeatures` is only the fallback: Licencia plan entitlements always override it, and the community baseline is always kept so a paid plan can never be worse than Community because someone unchecked a feature in the plan editor. An absent numeric limit means **unlimited**, not zero - Licencia omits null limits, so Enterprise legitimately arrives with no `max_hosts` key.

Only these codes gate behaviour: `stacks`, `trivy`, `com0_alerts`, `api`, `rbac`, `audit_logs`, `update_check`, `workloads`, `log_aggregation`, `swarm`, `replica_groups`, `reports` (see `middleware.RequireFeature` call sites in `cmd/server/main.go`, `api/stacks.go`, `api/agents.go`, `api/reports.go`, `api/scanner.go`, plus `api/alerts.go` for Com0). Everything else in `AllFeatureCodes` is metadata the UI renders and nothing enforces:


- `multi_host` — the real gate is the `max_hosts` limit via `LicenseState.CanAddHost`; the boolean is inert.
- `alerts` — webhook alerts work on every tier; Community includes it in `DefaultFeatures`.
- `air_gapped` — read by no code path, so it is display-only despite being listed in `DefaultFeatures(TierEnterprise)`. Offline operation works on all three editions. Do not sell it as a gate until something enforces it.
- `health_recovery`, `sso` — reserved; no auto-heal evaluator and no OIDC/SAML login exist. Never add them to `DefaultFeatures` or to a plan's sellable benefits; a plan that lists them must set them `false`.

`max_hosts` is the only enforced limit; `max_users`/`com0_messages` are display/billing metadata, so don't describe them as limits in UI copy. See `DefaultFeatures`/`DefaultMaxHosts` in `internal/models/license.go` and `licencia/conman-features.json` / `licencia/conman-plans.json` (the Licencia payloads, both already applied to the live ConMan product).

**Licencia upload files are not interchangeable.** The app's *Import Features* dialog wants `conman-features.json`; the per-plan *Import Plan Entitlements* dialog wants one plan's flat rows, which `python licencia/gen-plan-imports.py` derives into `conman-plan-<slug>-entitlements.json`. `conman-plans.json` is the multi-plan source of truth and belongs to `apply-licencia-catalogue.ps1` only - the dialog rejects it. Uploads resolve `featureKey` server-side (no `featureId` in these files) and upsert without deleting, so removing an entitlement still means the script. Both import endpoints take the licence API key via `x-api-key`. `docs/CONFIGURATION.md` has the table.

**Licencia being unreachable is not a licence verdict.** `503 + Retry-After`, `5xx`, `429`, transport failures and unverifiable responses are retried and then frozen in a grace window (Licencia's `onlineGracePeriod`, clamped to 24 h - 14 d). So is a `401` on the *server's own* API key: the customer did nothing wrong. `MAX_ACTIVATIONS_REACHED` keeps the tier and sets `seat_blocked`, which the dashboard resolves with Reclaim Seat. Only a real verdict - `valid:false`, `REVOKED`, `EXPIRED`, `NOT_FOUND` - demotes to Community.

**Offline is not free.** With `LICENCIA_URL` unset, entitlements are served only from a lease that was previously verified with Licencia, is unexpired, and is bound to this machine's hardware id. The previous behaviour (any non-empty `LICENSE_KEY` = Pro) made every paid feature free.

**Responses are authenticated.** `Licencia-Signature` (RFC 9421, Ed25519) is verified against the tenant JWKS, over a `Digest` recomputed from the bytes actually received, and the offline lease is verified against a key looked up by `kid` in that pinned set. `LICENCIA_REQUIRE_SIGNED_RESPONSE` defaults to `true`; an unsigned `{"valid":true}` is exactly what a MITM can forge, so verification-off must stay a test-harness option.

Two different feature-gating patterns are in play:

- **Route-level features** (`stacks`, `audit_logs`, `api`, `trivy`, `update_check`) use `middleware.RequireFeature(code)` wrapping a whole route group - 403 with `{"license_required":true,"feature":"..."}` when unavailable.
- **Body-level features** cannot be route-gated. `com0_alerts` is checked inside `CreateChannel`/`UpdateChannel`/`TestChannel`, because the channel type lives in the request body and gating the whole `/alerts/channels` group would take webhook delivery away from plans entitled to it.
- **`rbac` is enforced inline inside `middleware.RequirePermission`**, not via `RequireFeature`. Without the `rbac` feature, `RequirePermission` only lets the `admin` role through (regardless of Casbin policy) - Community/Pro effectively have a single implicit admin role, and multi-role RBAC (viewer/operator/custom) only activates on Enterprise. See `internal/middleware/auth_test.go`.
- `sso` has no gated code yet - no OIDC/SSO integration exists in this repo. When it's built, gate it with `middleware.RequireFeature("sso")` the same way `stacks` is gated today.

### Backend Components

- `internal/models/license.go` - `LicenseCache` DB model (singleton row, ID=1) with plan/lease/seat columns; `DefaultFeatures`/`DefaultMaxHosts` fallback mapping; `AllFeatureCodes` is the authoritative feature list
- `internal/license/licencia_client.go` - Licencia v1 client: `POST /licenses/validate` (+ `reactivate`, `deactivate`), the anonymous `POST /licenses/actions/validate-key` seat read (proof of possession `sha256(key)[:8]` hex, never consumes a seat), JWKS fetch/pin, response signature verification, `APIError` with `IsTransient`/`IsSeatExhausted`
- `internal/license/service.go` - `LicenseService`: state transitions (validate/grace/seat-blocked/offline lease), grace and cadence derived from what Licencia publishes, plan-slug and entitlement resolution
- `internal/license/fingerprint.go` - machine fingerprint (SHA256 of hostname + MAC), overridable with `LICENCIA_HARDWARE_ID` for containers whose identity changes on restart
- `internal/api/license.go` - `GET /license`, `POST /license/activate|deactivate|validate|reactivate`, `GET /license/seat`, `GET /license/plans` (live catalogue from `GET /api/v1/plans`, bundled fallback, 15-minute cache)
- `internal/middleware/license.go` - `RequireFeature(code)` middleware; returns `403 {"license_required":true}` when feature unavailable
- `internal/middleware/auth.go` - `RequirePermission(obj, act)` - Casbin RBAC check gated by the `rbac` license feature (see above)

`internal/license/live_test.go` exercises the real service when `LICENCIA_LIVE_URL`, `LICENCIA_LIVE_API_KEY` and `LICENCIA_LIVE_KEY` are set. It takes and releases the seat, so it is skipped in normal runs.

### Wiring in main.go

```go
licenseService := license.NewLicenseService(db)
go licenseService.Start(ctx)
agentHandler := api.NewAgentHandler(db, historyStore, licenseService, activityService)
// Protected routes:
r.Use(middleware.NewLicenseMiddleware(licenseService))
// Feature-gated route groups:
r.Group(func(r chi.Router) {
    r.Use(middleware.RequireFeature("stacks"))
    // stacks routes...
})
// The api package cannot import middleware (import cycle), so handlers take the
// injector as an optional trailing argument. Pass it to every handler that owns
// a feature-gated route group — stack, scanner, and agent:
stackHandler.RegisterRoutes(r, mw.RequirePermission, middleware.RequireFeature)
agentHandler.RegisterRoutes(r, mw.RequirePermission, middleware.RequireFeature)
r.Route("/activities", func(r chi.Router) {
    r.Use(middleware.RequireFeature("audit_logs"))
    // activity log routes...
})
r.Route("/profile/keys", func(r chi.Router) {
    r.Use(middleware.RequireFeature("api"))
    // self-service API key routes...
})
```

`AgentHandler.RegisterRoutes`'s `requireFeature` matters: gating only the DB-backed `/api/v1/stacks` routes left the agent-proxied `/api/v1/agents/{id}/stacks/...` group reachable on a Community licence, since the proxy reaches the same capability by another path. All three proxied stack groups now run under `stackFeature("stacks")`. Any new proxied stack route belongs in those groups — adding it outside them silently reopens the hole.

### Configuration

```bash
LICENSE_KEY=                      # Licencia license key (empty = Community)
LICENCIA_URL=                     # Licencia server URL (empty = offline: verified lease only)
LICENCIA_API_KEY=                 # API key with license:validate scope on the Licencia server
LICENCIA_TENANT_SLUG=deziss       # whose signing keys verify responses (the vendor, not "conman")
LICENCIA_REQUIRE_SIGNED_RESPONSE=true
LICENCIA_HARDWARE_ID=             # pin seat identity when hostname/MAC change on restart
```

## Notifications (Com0)

`internal/com0/` is the client for **Com0** (`COM0_API_URL`, default `https://com0.deziss.com`), the notification gateway fronting SMS, WhatsApp, Email, RCS, Voice, Push, Telegram, LINE, X DM, Discord DM, Slack DM, Instagram and Messenger. Alerts deliver through it when a channel's `type` is `com0`; that channel needs the `com0_alerts` entitlement.

- `com0.go` - channel vocabulary (uppercase; `IN_APP` is excluded because Com0 accepts it but has no dispatcher), `Send` with an `Idempotency-Key` derived from rule+agent+firing so a restart cannot double-message, failure classification (`403` permanent policy gate, `429` warmup/quota and retryable, `5xx`/transport retryable), and `VerifyWebhook`/`SignWebhook` for `Com0-Signature: t=<ts>,v1=<hmac_sha256(ts+"."+rawBody)>`.
- `resolver.go` - per-channel endpoint policy: an `endpoint` may change the path but never the scheme/host of `COM0_API_URL`, because the bearer token travels with the request and editing one channel must not be able to exfiltrate it.
- `internal/api/com0_webhook.go` - the delivery receiver. Com0's API-key surface has **no message read or status endpoint**, so the send response plus the signed webhook are the only delivery truth; events are stored in `Com0Delivery` keyed by delivery id (replays update, never grow), and terminal failures are written back to the channel row. The route is mounted only when `COM0_WEBHOOK_SECRET` is set. Registering the webhook with Com0 is a JWT control-plane operation, so it stays an operator step.
- `models.AlertChannel` carries `last_ok`/`last_error`/`last_sent_at`/`retry_pending` so the UI can explain a failed alert instead of dropping a status code into a log line.

### Frontend

- `src/types/license.ts` — `LicenseTier`, `LicenseInfo`, tier/feature label maps
- `src/contexts/LicenseContext.tsx` — `useLicense()` hook: `hasFeature()`, `isProOrAbove`, `activateLicense()`, etc.
- `src/components/settings/LicenseSettings.tsx` — Settings > License tab
- `src/components/ui/UpgradePrompt.tsx` — Gate component for feature pages
- Feature-gated pages: `if (!hasFeature('stacks')) return <UpgradePrompt />`

## Important Conventions

- `protocol.*` types in `pkg/protocol/types.go` are the wire format between agent and backend. Do not add computed fields (like `status`) to them.
- Create response structs (e.g., `AgentImageResponse`, `AgentContainerResponse`) in `agents.go` for enriched API responses.
- Frontend expects specific JSON field names - check the TypeScript interfaces in page components before modifying backend responses.
- The `docker-compose.simple.yml` is the primary (and only) compose file — `docker-compose.yml` was removed (stale, pointed at the wrong ports, and was what `docker compose up` picked with no `-f` flag). Use `.scaled.yml` for the Postgres + Kong horizontal-scaling setup.
- There are **no default admin credentials**. `ensureInitialAdmin` (`cmd/server/main.go`) creates `ADMIN_EMAIL` with `ADMIN_PASSWORD` only when the database has no admin yet, and `config.IsStrongInitialAdminPassword` rejects anything shorter than 16 characters, longer than 72 (bcrypt truncates), or using fewer than three character classes — so a fresh install with a weak/missing `ADMIN_PASSWORD` fails to boot rather than shipping a guessable login. It is bootstrap-only: if an admin already exists the function returns early and **never resets that password on restart**. Password recovery is therefore an SQL/DB operation, not "set the env var and restart".
- `SECRET_KEY` and `MASTER_API_KEY` have **no usable default** — the server calls `log.Fatal` at boot if either is unset or a known placeholder value (`your-secret-key-here`, `change-me-in-production`, etc. — see `internal/config/config.go`). Compose files require them via `${VAR:?...}`; the systemd package auto-generates real random values into `/etc/conman/server.env` on first install.
- `POST /auth/login` takes `{"username": "...", "password": "..."}` (the `username` field holds the user's email) and returns `{"access_token": "...", "token_type": "bearer"}` — no `user` object in the response, no refresh token.
- Casbin's `internal/authz/model.conf` is embedded into the binary at build time (`//go:embed`) — it is not read from disk at runtime, so the server no longer needs to be launched from the repo root for RBAC to work.

## Testing

```bash
# Backend (unit tests cover middleware/authz/license, RBAC + license gating, Casbin bootstrap policy)
cd backend && go vet ./... && go test ./...

# Agent
cd agent && go vet ./... && go test ./...

# Frontend
cd frontend && npx tsc -b && npm test   # npm test runs `vitest run`

# API smoke test
curl -s http://localhost:5173/api/v1/health
```

CI (`.github/workflows/ci.yml`) runs all of the above — backend/agent (`go vet` + `go test`) and frontend (`tsc -b` + `vitest run`) — on every push/PR to `main`. The `containerd-integration` job also installs host nerdctl + CNI plugins on the runner and runs the containerd and nerdctl integration tests as root against the runner's own containerd, in the `conman-test` namespace only. The `k8s-integration` job installs a pinned single-node k3s, deploys `agent/internal/runtime/testdata/k8s-it.yaml` into `conman-it`, and runs `TestK8sContainerdIntegration` against its containerd socket (`k8s.io` namespace only). The `swarm-integration` job runs `docker swarm init` on the runner's own daemon (never on a developer's) and runs `TestSwarmServicesIntegration` (`RUN_SWARM_INTEGRATION_TESTS=1`) against that single-node manager, creating only `conman-it-*` services. The `replica-e2e` job runs a real agent in scrape mode on the runner's private address and drives `TestReplicaControllerE2E` (`RUN_REPLICA_E2E=1`) through the backend's real replica controller and HTTP agent client, creating only `conman-it-*` containers. The `backend-postgres-multi` job runs the `TestPG*` multi-instance tests (lease fencing, replica controller leadership, the shared read model, LISTEN/NOTIFY across instances) against a real PostgreSQL 16 server; locally they skip unless `CONMAN_TEST_PG_DSN` is set.

**README screenshots are generated, not hand-captured.** `docs/images/{dashboard,containers,hosts,namespaces}.png` come from `frontend/e2e/readme-screens.spec.ts`, which drives a production build against the fake fleet in `frontend/e2e/fixtures/readme.ts` (prod-web-01 and friends, ghcr.io/acme images, 10.0.x.x addresses, admin@example.com; nothing from a real host). To refresh them after a UI change or a version bump:

```bash
cd frontend && npx playwright install chromium   # once; no --with-deps needed locally
npm run screens:readme                            # writes ../docs/images/*.png (3200x2000: 1600x1000 at 2x, dark)
```

It is its own Playwright project (`readme-screens`), so `npm run test:visual` (the `chromium` project) never runs it locally; the `ui-visual` workflow runs both and uploads the README shots as the `readme-screens` artifact. Set `README_SCREENS_DIR` to write somewhere else. Look at every PNG before committing: the dashboard shot is viewport-only, so what sits above the fold is what the README shows, and long image names truncate with an ellipsis by design. Bump the "Screenshots below are from vX.Y.Z" caption in `README.md` when you regenerate.

**Use `tsc -b`, never `tsc --noEmit`.** The root `tsconfig.json` is solution-style (`"files": []` plus `references`), and `--noEmit` does not follow project references, so it type-checks nothing and always exits 0. CI's "Type check" step and the `build` script both use `tsc -b`, which is clean today; keep it that way.

