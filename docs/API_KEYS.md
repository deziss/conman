# API Keys and CI/CD Integration

Conman has four distinct credentials. This document is about one of them: the
**user API key**, a long-lived random secret you generate from your profile and
send in the `X-API-Key` header. Everything below is verified against the code;
file:line citations point at the implementation. The full endpoint list lives
in [API.md](API.md) and is not duplicated here.

| Credential | Header | Created by | Documented in |
|---|---|---|---|
| User API key (`cm_…`) | `X-API-Key` | You, from **Profile** or `POST /api/v1/profile/keys` | this file |
| Master key | `X-Master-Key` | Operator, via the `MASTER_API_KEY` env var | [SECURITY.md](SECURITY.md#authentication) |
| Human session JWT | `Authorization: Bearer` | `POST /api/v1/auth/login` | [API.md](API.md#auth) |
| Agent shared secret | `X-Agent-Token` | Operator, via `AGENT_TOKEN` / `CONMAN_SERVER_TOKEN` | [CONFIGURATION.md](CONFIGURATION.md) |

None of these are interchangeable. A `cm_` API key sent as
`Authorization: Bearer` is rejected — the Bearer path only parses HS256 JWTs
(`backend/internal/middleware/auth.go:62-96`), so a key string fails with
`401 {"error":"Invalid token"}`.

---

## What the credential is

An API key is a 64-character hex string with a `cm_` prefix (`cm_` + 32 random
bytes, `crypto/rand`), generated in `GenerateAPIKey`
(`backend/internal/api/user.go:183-235`; the string is built at line 210). The
server stores it in the `api_keys` table together with its owner, the owner's
role at creation time, an optional expiry, and a last-used timestamp
(`backend/internal/models/models.go:25-34`).

On every request the `AuthMiddleware` checks, in this order
(`backend/internal/middleware/auth.go:27-118`):

1. `X-Master-Key` — constant-time compare against `MASTER_API_KEY`; grants
   admin (auth.go:32-38).
2. `X-API-Key` — exact lookup of the key row; the request then runs with the
   **owning user's role and permissions**, re-read from the joined user record
   (`keyModel.User.Role`, auth.go:41-57, role inherited at auth.go:56). If the key's `ExpiresAt` has
   passed, the request fails `401 {"error":"API key has expired"}`
   (auth.go:45-47). A successful check updates `last_used_at` asynchronously
   (auth.go:50-52).
3. `Authorization: Bearer <JWT>` — the human-session fallback (auth.go:62-118).
   An unknown or deleted `X-API-Key` value does not fail by itself; the
   middleware falls through to the JWT check, and a request carrying only a bad
   key ends at `401 {"error":"Authorization required"}` (auth.go:83).

Note what this means in practice: a `cm_` key is *not* scoped. It carries
whatever the creating user could do at request time (a `Role` column exists on
the key row, `models.go:31`, but the middleware inherits the live user role,
auth.go:56). There are no per-key permission scopes anywhere in the code,
despite the word "Scoped" in the SECURITY.md credentials table — treat that
word as "attached to a user account", not "permission-restricted".

### Licence gate (this matters before you build a pipeline)

Creating, listing and revoking keys is a **paid feature**: the three
`/api/v1/profile/keys*` routes sit behind `RequireFeature("api")`
(`backend/cmd/server/main.go:321-329`), and only the Pro and Enterprise plans
include the `api` entitlement (`backend/internal/api/license.go:288,312`; the
Community plan ships `alerts, trivy, com0_alerts` only, license.go:264). On an
unlicensed (Community) server all three routes answer:

```
403 {"error":"Feature 'api' is not available on your community plan","license_required":true,"feature":"api"}
```

Verified live against a running Community instance (see
[Pipeline section](#what-failures-look-like)). Importantly, the gate is on key
*management*, not on key *use*: validation of an existing `X-API-Key` happens
in `AuthMiddleware` with no licence check, so keys already in the database keep
working if a licence lapses. If you are on Community and need CI/CD, use the
zero-credential route instead: the stack webhook
`POST /api/v1/webhooks/stacks/{id}`, which authenticates with an HMAC-SHA256
signature per stack secret, not with an API key (`main.go:284`,
`backend/internal/api/stacks.go`; see [API.md](API.md#post-webhooksstacksid)).

---

## Where to create a key

### From the dashboard

1. Sign in at the server's web UI (default `http://<host>:5173` for
   `docker-compose.simple.yml`, which sets `PORT=5173`; a bare binary defaults
   to port 8000, `backend/internal/config/config.go:42`).
2. Open **Profile** in the sidebar (`frontend/src/components/Sidebar.tsx:95`,
   route `/profile` in `frontend/src/App.tsx:99`).
3. Enter a key name — the page's own placeholder suggests "CI/CD Runner" — and
   press **Generate Key** (`frontend/src/pages/Profile.tsx`).

The dashboard form sends only a name, so dashboard keys never expire. Use the
API directly if you want an expiry (below). Copy the key the moment it is
created: the full value is returned exactly once
(`backend/internal/api/user.go:230-234`) and every later listing exposes only
the first 11 characters as `key_prefix` (`user.go:53-58,250-253`); the `Key`
field is `json:"-"` on the model (`models.go:27`).

### From the API

With a session JWT (from `POST /api/v1/auth/login`; the `username` field
carries the e-mail — see [API.md](API.md#post-authlogin)):

```bash
TOKEN=$(curl -s -X POST "$CONMAN_URL/api/v1/auth/login" \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin@example.com","password":"…"}' | jq -r .access_token)

curl -s -X POST "$CONMAN_URL/api/v1/profile/keys" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"ci-pipeline","expires_in_days":90}'
```

Request body: `name` (required, `user.go:195-198`) and `expires_in_days`
(optional; negative is rejected, `0` or omitted means never expires,
`user.go:41,199-202,213-215`). Response `201` includes the full `key` once. The
same endpoints accept `X-Master-Key` instead of a JWT; on a licensed server any
authenticated admin works. On a Community server they answer `403
license_required` regardless of who asks.

---

## Every place the key is accepted

**One header, one format. Nothing else.**

| Surface | Accepted? |
|---|---|
| `X-API-Key: cm_<64 hex>` on any protected `/api/v1/*` route | Yes — the only path (`backend/internal/middleware/auth.go:41`) |
| `Authorization: Bearer cm_…` | No — JWT-only parser (auth.go:62-96) |
| `?token=` query parameter | No — query tokens are JWT-only and restricted to `Upgrade: websocket` handshakes (auth.go:73-79) |
| `GET /metrics` | Not applicable — served to loopback callers or a valid `X-Master-Key` only (`backend/cmd/server/main.go:527-535`) |
| Agent endpoints (`AgentAuthMiddleware` group, `main.go:295-299`) | No — those take only the agent PSK (auth.go:123-146); the agent's own listener independently checks `X-Agent-Token` or a Bearer PSK (`agent/internal/agent/security.go:148-167`) |
| Stack webhook `POST /api/v1/webhooks/stacks/{id}` | Not applicable — public route, authenticated by `X-Webhook-Signature: sha256=<hmac>` (`main.go:284`, `api/stacks.go`) |

Example:

```bash
curl -s -H "X-API-Key: $CONMAN_API_KEY" "$CONMAN_URL/api/v1/docker/containers"
```

What the key can do: everything the owning user's role allows, including the
same RBAC (`RequirePermission`, auth.go:155-186) and licence-feature checks
that apply to that user's session.

---

## Expiration, rotation, revocation

- **Expiration** is real: `expires_in_days` at creation (`user.go:213-215`),
  enforced per request with `401 "API key has expired"` (`auth.go:45-47`).
  Keys created without one never expire, and the dashboard form sends no
  expiry at all (`frontend/src/pages/Profile.tsx:36` posts only `name`).
- **Rotation** has no dedicated endpoint. Rotate by generating a replacement
  key (`POST /api/v1/profile/keys`), swapping it in your CI secret store, then
  deleting the old one.
- **Revocation** is immediate: `DELETE /api/v1/profile/keys/{id}` hard-deletes
  the row (`user.go:259-284`), so the next request's lookup fails and the key
  stops authenticating. Users can only revoke their own keys (`user.go:273`).
- **Last used** is tracked best-effort (`auth.go:50-52`, `models.go:32`) —
  useful for confirming a pipeline is actually using the key you think it is.
  Key creation/revocation also lands in the audit log, which is
  Enterprise-only (`main.go:420-424`).
- **No scopes and no per-key rate limit.** The login endpoint is rate limited
  per IP (`main.go:280-283`), which throttles the JWT re-login a pipeline
  might do; plain `X-API-Key` calls are not rate limited.

---

## Environment variables and where secrets live

A `cm_` API key has no environment variable — it exists only in the database
and wherever you paste it. The related secrets the server itself uses:

| Variable | Component | Where set | Notes |
|---|---|---|---|
| `MASTER_API_KEY` | backend | server env / `.env` (`docker-compose.simple.yml:39`) | Break-glass admin; boot fails on unset/placeholder (`backend/internal/config/config.go:121-124`); `.env.example:30` keeps it blank |
| `SECRET_KEY` | backend | same (`docker-compose.simple.yml:31`) | JWT signing key; boot fails on unset/placeholder (`config.go:117-120`) |
| `AGENT_TOKEN` | backend | `.env` | Agent PSK; under 32 chars the agent routes stay disabled (`config.go:96-98,129-131`) |
| `CONMAN_SERVER_TOKEN` | local-agent | agent env / package config | Must equal the server's `AGENT_TOKEN` ([CONFIGURATION.md](CONFIGURATION.md)) |
| `LICENCIA_API_KEY`, `COM0_API_KEY` | backend | `.env` | Keys conman presents to *other* services (licensing server via `x-api-key`, `backend/internal/license/licencia_client.go:399`; com0 gateway). Unrelated to conman's own API keys |

The frontend never handles an API key: the SPA calls `/api/v1` with its
session JWT (`frontend/src/services/api.ts:4`), the dev-server proxy forwards
it (`frontend/vite.config.ts:17-19`), and a generated key only transit the
`POST /profile/keys` response. There is no frontend-side key injection to
configure.

---

## Security guidance

Consistent with [SECURITY.md](SECURITY.md#authentication):

- Treat a `cm_` key as a password-equivalent, permanent credential. It is
  stored in plaintext in the API keys table (`models.go:27` hides it from JSON,
  not from the database), so anyone with DB read access holds every key.
- Put keys only in your CI platform's secret store, never in repo files or
  logs. The examples below reference the key only through `secrets.*` /
  masked variables inside curl headers.
- Prefer a dedicated low-privilege machine user to own CI keys once RBAC is
  available; on any plan a key inherits its creator's live role, so an
  admin-created key is an admin credential.
- Set `expires_in_days` for non-human keys (the dashboard cannot), and revoke
  immediately when a pipeline is retired (`DELETE …/profile/keys/{id}`).
- Never use `MASTER_API_KEY` in CI; it bypasses the user model entirely and is
  the documented break-glass path.
- If a key leaks, deleting it is sufficient — every request re-queries the key
  row (`auth.go:44`) and nothing is cached.

---

## Integrating conman into a CI/CD pipeline

### Prerequisites checklist

1. A conman server reachable from your runners (`$CONMAN_URL`, e.g.
   `https://conman.internal.example`), licensed at **Pro or above** for API
   keys — key management returns `403 license_required` on Community (see the
   licence gate above).
2. An account for the pipeline (the admin, or a dedicated user once RBAC is
   available).
3. Create the key once, from a workstation — not from CI:

   ```bash
   export CONMAN_URL=https://conman.internal.example
   TOKEN=$(curl -s -X POST "$CONMAN_URL/api/v1/auth/login" \
     -H 'Content-Type: application/json' \
     -d '{"username":"ci@example.com","password":"…"}' | jq -r .access_token)
   curl -s -X POST "$CONMAN_URL/api/v1/profile/keys" \
     -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{"name":"gh-actions","expires_in_days":180}' | jq -r .key
   ```

   Copy the printed `cm_…` value into your CI secret store immediately; it is
   not recoverable afterwards.

### GitHub Actions (primary example)

Matches the conventions of this repo's own workflows — least-privilege
`permissions:`, credentials only via `secrets.*`, `SCREAMING_SNAKE_CASE` env
keys (`.github/workflows/ci.yml:3-5`).

1. In the consuming repository: **Settings → Secrets and variables → Actions**.
   Add `CONMAN_API_URL` (repository variable or inline literal) and
   `CONMAN_API_KEY` (secret) with the value from step 3 above.
2. Add a deploy job to the workflow:

```yaml
name: Deploy to conman

permissions:
  contents: read

on:
  workflow_dispatch:

jobs:
  deploy:
    name: Conman stack deploy
    runs-on: ubuntu-latest
    env:
      CONMAN_URL: ${{ vars.CONMAN_API_URL }}
    steps:
      - name: API smoke test
        run: |
          set -euo pipefail
          code=$(curl -sS -o /dev/null -w '%{http_code}' \
            -H "X-API-Key: ${{ secrets.CONMAN_API_KEY }}" \
            "$CONMAN_URL/api/v1/docker/containers")
          echo "smoke test HTTP $code"
          [ "$code" = "200" ] || { echo "::error::conman smoke test failed"; exit 1; }

      - name: Redeploy stack 7
        run: |
          set -euo pipefail
          curl -sS -f -X POST \
            -H "X-API-Key: ${{ secrets.CONMAN_API_KEY }}" \
            "$CONMAN_URL/api/v1/stacks/7/webhook"
```

3. For rotation, keep two secrets (`CONMAN_API_KEY`, `CONMAN_API_KEY_OLD`)
   during a switchover window and delete the old key server-side after one
   clean run.

`/api/v1/docker/containers` is a cheap authenticated read (confirmed `200` on
the running stack when authenticated); `/api/v1/health` is public and proves nothing about
the key. Point the real step at whatever endpoint your pipeline needs — the
catalog is in [API.md](API.md); stack operations also run through the
agent-proxied routes `/api/v1/agents/{id}/stacks/...`.

A login-based variant (no API key, works on Community) is a poor fit for CI:
the JWT expires in 24 h and `/auth/login` is rate limited to roughly one login
every two seconds per source IP (`main.go:280-283`), so shared runners
compete for one budget. Use the API key, or the webhook below.

### Any CI (GitLab CI, Jenkins, …)

Same three ingredients: an injected secret, one header, status-code checking.

```yaml
# GitLab CI example (.gitlab-ci.yml)
deploy:
  script:
    - 'curl -sS -f -H "X-API-Key: $CONMAN_API_KEY" "$CONMAN_URL/api/v1/docker/containers" > /dev/null'
    - 'curl -sS -f -X POST -H "X-API-Key: $CONMAN_API_KEY" "$CONMAN_URL/api/v1/stacks/7/webhook"'
```

Define `CONMAN_API_KEY` in the platform's masked-variables store and
`CONMAN_URL` as a plain variable. `curl -f` fails the job on any non-2xx,
which is what a pipeline should gate on.

If you are on Community (no `api` feature), replace both calls with the
signature-authenticated stack webhook, which needs no API key at all:

```bash
SIG=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$CONMAN_WEBHOOK_SECRET" | sed 's/^.* //')
curl -sS -f -X POST -H "X-Webhook-Signature: sha256=$SIG" \
  "$CONMAN_URL/api/v1/webhooks/stacks/7"
```

(`BODY` is the raw request body, empty for a bare redeploy; the secret comes
from stack creation or `POST /api/v1/stacks/{id}/webhook-secret`. Details in
[API.md](API.md#post-webhooksstacksid).)

### What failures look like

Verified responses from a live server, plus the code path for each:

| Response | Meaning | Fix |
|---|---|---|
| `401 {"error":"Authorization required"}` | Header missing or misspelled, or the key is unknown/deleted — any of these falls through to the JWT check and finds nothing (`auth.go:41-57,83`; verified) | Check the header is literally `X-API-Key`; confirm the key still exists on the Profile page |
| `401 {"error":"API key has expired"}` | Key is past its `expires_in_days` (`auth.go:45-47`) | Issue a replacement key, update the CI secret |
| `401 {"error":"Invalid token"}` | The key was sent as `Authorization: Bearer` | Use `X-API-Key` |
| `403 {"error":"Feature 'api' is not available on your community plan","license_required":true,"feature":"api"}` on `/profile/keys*` | Server plan lacks the `api` feature (`main.go:324`, `api/license.go:267,288`; verified) | Activate a Pro/Enterprise licence from **Settings → License**, or use the stack webhook |
| `403 Forbidden` on a data route | The key's owner lacks the route's RBAC permission (`auth.go:155-186`) | Fix the owner's role, not the key |
| TLS/proxy `403` or dropped header | Reverse proxy dropping underscore headers (nginx `underscores_in_headers`) | Allow `_` headers at the proxy |

---

## See also

- [API.md](API.md) — full REST reference, auth summary, error shapes
- [SECURITY.md](SECURITY.md) — credential table, secret handling, fail-closed startup
- [CONFIGURATION.md](CONFIGURATION.md) — every environment variable
- [INSTALLATION.md](INSTALLATION.md) — running the server the key points at
