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
    -> Backend (receives reports via WebSocket, stores in AgentState)
    -> Frontend (fetches from /api/v1/agents/{id}/*)
```

### Key Pattern: Agent-Based Endpoints
The frontend primarily uses agent-based API endpoints (`/api/v1/agents/{id}/...`), NOT the local Docker endpoints (`/api/v1/docker/...`). When adding features that need computed/enriched data:
- The agent sends raw `protocol.*` types via reports
- The backend `GetAgent*` handlers in `agents.go` must transform/enrich data before returning to the frontend
- See `GetAgentImages` and `GetAgentContainers` for examples of merging metrics and computing status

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
- `internal/metrics/` - Metrics storage (time-series)
- `pkg/protocol/types.go` - Shared types between agent and backend (Container, Image, ContainerMetrics, etc.)

### Agent (`agent/`)
- `cmd/agent/` - Entry point
- `internal/agent/api.go` - Agent HTTP API handlers
- `internal/agent/collector.go` - Collects containers, images, networks, volumes from runtime
- `internal/runtime/runtime.go` - Runtime interface (abstraction over Docker/Podman/containerd)
- `internal/runtime/docker.go` - Docker/Podman implementation

### Frontend (`frontend/`)
- `src/pages/` - Page components (Containers, Images, Networks, Volumes, Stacks, Dashboard, etc.)
- `src/components/` - Reusable components (InspectModal, Terminal, FileBrowser, etc.)
- `src/contexts/` - React contexts (Auth, Host, Theme, Settings, Cache)
- `src/services/api.ts` - Axios HTTP client
- `src/layouts/DashboardLayout.tsx` - Main layout with sidebar

## Licensing System

Conman sells its paid tiers through **Licencia** (`LICENCIA_URL`/`LICENCIA_API_KEY`, default tenant slug `deziss`), not Keygen.sh. The integration lives in `backend/internal/license/`: `licencia_client.go` owns the wire contract and crypto, `service.go` owns state transitions.

### Tiers

Licencia returns a *plan slug* (`pro`, `conman-enterprise`, or a custom name such as `conman-owner`) plus feature booleans and numeric limits. `tierForPlanSlug` maps the slug onto one of three internal capability tiers for display; the plan's own entitlements decide what actually works. An unknown-but-paid slug maps to `enterprise` capability on purpose, so renaming a plan in Licencia can never silently downgrade a customer.

| Tier | Max Hosts | Feature Codes |
|---|---|---|
| `community` | 1 | `alerts`, `trivy`, `com0_alerts` |
| `pro` | 10 | community + `stacks`, `multi_host`, `update_check`, `api` |
| `enterprise` | unlimited | all pro features + `rbac`, `audit_logs`, `air_gapped` |

`DefaultFeatures` is only the fallback: Licencia plan entitlements always override it, and the community baseline is always kept so a paid plan can never be worse than Community because someone unchecked a feature in the plan editor. An absent numeric limit means **unlimited**, not zero - Licencia omits null limits, so Enterprise legitimately arrives with no `max_hosts` key. `health_recovery` and `sso` are reserved codes enforced by nothing yet (no auto-heal evaluator, no OIDC/SAML login); do not sell them - a plan that grants them must set them `false`. `max_hosts` is the only enforced limit; `max_users`/`com0_messages` are display/billing metadata, so don't describe them as limits in UI copy. See `DefaultFeatures`/`DefaultMaxHosts` in `internal/models/license.go` and `licencia/conman-features.json` / `licencia/conman-plans.json` (the Licencia payloads, both already applied to the live ConMan product).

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
agentHandler := api.NewAgentHandler(db, metricsStore, licenseService, activityService)
// Protected routes:
r.Use(middleware.NewLicenseMiddleware(licenseService))
// Feature-gated route groups:
r.Group(func(r chi.Router) {
    r.Use(middleware.RequireFeature("stacks"))
    // stacks routes...
})
r.Route("/activities", func(r chi.Router) {
    r.Use(middleware.RequireFeature("audit_logs"))
    // activity log routes...
})
r.Route("/profile/keys", func(r chi.Router) {
    r.Use(middleware.RequireFeature("api"))
    // self-service API key routes...
})
```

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
- Default admin credentials: `admin@example.com` / `admin` (configurable via `ADMIN_EMAIL`/`ADMIN_PASSWORD`; re-applied on every server restart).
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

CI (`.github/workflows/ci.yml`) runs all of the above — backend/agent (`go vet` + `go test`) and frontend (`tsc --noEmit` + `vitest run`) — on every push/PR to `main`.

**Use `tsc -b`, never `tsc --noEmit`.** The root `tsconfig.json` is solution-style (`"files": []` plus `references`), and `--noEmit` does not follow project references — it type-checks nothing and always exits 0. Only `tsc -b` actually builds `tsconfig.app.json`. CI's "Type check" step and the `build` script (`tsc && vite build`) both still use the `--noEmit` form, so they pass unconditionally; that is how a set of type-only imports that blanked the app in dev reached `main` (fixed in 1.2.0). `tsc -b` currently reports 132 errors (77 × TS6133 unused locals under `noUnusedLocals`, plus ~13 genuine type errors) — clear those before switching CI over.

