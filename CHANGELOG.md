# Changelog

All notable changes to the Conman project are documented in this file.

## [Unreleased]

### Added (air-gapped scanning, version reporting, and a security doc)

- **Vulnerability scanning works with no network.** Setting `CONMAN_TRIVY_OFFLINE=true` makes Trivy run with `--skip-db-update --skip-java-db-update --offline-scan` (and `--skip-update` on the long-lived `conman-trivy` server container), so a scan on a disconnected host uses the database already in its cache volume instead of trying to download it, hanging until the 3-minute scan timeout, and reporting a failure. Previously *every* scan attempted that download, which meant the flagship air-gapped use case did not work. Applies to all three server-side execution paths (managed Trivy container, on-demand `docker run`, native CLI) and to the agent's own scans via its own `CONMAN_TRIVY_OFFLINE`. Default is `false` — the honest trade-off is that offline results are only as fresh as the last seeded DB, so the seeding procedure is documented in `docs/SECURITY.md#scanning-without-a-network`. Helpers `trivyImageArgs` (server) and `trivyScanArgs` (agent) are unit-tested, including that the online path gains no offline flags and the image reference stays last.
- **`GET /api/v1/version` (public, unauthenticated).** `release.yml` already said "the VERSION build arg stamps `buildinfo.Version`, so `/api/v1/version` and the agent registration payload report the real version" — but the route never existed, only the registration half was true. It now exists and reports only `{"app","version"}` — no host details, paths, or runtime versions — with `Cache-Control: no-store`. On an air-gapped fleet this is how you confirm what is actually deployed before authenticating, and how a supply-chain audit matches a running container to a release tag.
- **Agent version is recorded per host.** The registration payload already carried `version` and the server discarded it, so fleet upgrades had no way to answer "which hosts are still on 1.4.0" short of SSH. `models.Agent.AgentVersion` is now persisted on register/re-register/placeholder adoption and exposed as `agent_version` in the agent list and snapshots, and the authenticated agent `GET /api/info` reports it too. `GET /health` deliberately stays minimal — a security test already pins that invariant, because the scrape listener can face a network segment and an unauthenticated endpoint is not where a build version belongs. New column, added by the startup `AutoMigrate`; existing rows report empty until each agent re-registers.
- **`docs/SECURITY.md`** — the trust document the positioning needs, written from the code rather than from intentions. It covers the threat model, who dials whom, authentication, RBAC's actual scope, a complete enumeration of outbound destinations with a `--network none` recipe for proving it, secrets at rest, the Docker socket's privilege reality, audit-log limits, hardening defaults, offline scanning, build provenance, and disclosure. The parts a reader would otherwise be burned by are stated as gaps with better wording to use publicly.
- **`docs/BENCHMARKS.md`** — real measurements, including the ones that do not flatter us. On the same engine and the same laptop, Portainer CE's control plane idles at **19.9 MiB against ConMan's 35-37 MiB**, so the conventional "lightweight alternative" claim is false as written and is not made. Per-host agent cost is a wash (20 MiB either way), which is the number that actually scales: a 20-host fleet is ~440 MiB versus ~420 MiB. The API burst (480 authenticated requests, 0 errors, ConMan p95 26.9 ms under load, ~0.3 s restart-to-serving) is published *with* its three confounders — Portainer was reached over TLS because current releases dropped the `--http` flag, and the two endpoints do different amounts of work — so the ~4x throughput difference is explicitly disclaimed rather than quoted. Everything is reproducible from four `docker` commands, and the missing measurements (multi-host fleet, Podman/containerd hosts, days-long memory growth, non-WSL2 engines) are listed as missing.
- **A comparison against Portainer CE and Komodo in the README**, checked against each project's own repository rather than from memory: licence, engines, Kubernetes support, offline behaviour, where RBAC/SSO sit, and stack import. Every claim about a competitor is the kind a reader can verify in one click, the section ends by saying which of the three to pick for which problem, and it closes by listing what ConMan does *not* have. **Arcane is deliberately absent** — it could not be located on GitHub at the time of writing, and an entry that cannot be checked is worse than no entry.
- **The air-gap claim is now backed by a transcript, not an assertion.** Running the release image with `--network none`, no licence and no socket starts cleanly, serves `GET /api/v1/health` with `200`, logs zero `dial tcp` / `no such host` / `i/o timeout` lines, and resolves licensing locally to Community mode without retrying a remote validation. `docs/SECURITY.md` records the observed result next to the command that reproduces it, and the egress table now states that registry probes are strictly request-driven — the only caller of `CheckImageUpdate` is a request handler, and the sole long-running ticker in `main.go` deletes old metric rows from the local database.

### Added (systemd hardening)

- **Both packaged systemd units are hardened, and verified.** `packaging/systemd/conman-agent.service` previously had *no* hardening directives at all; `conman-server.service` had four (`NoNewPrivileges`, `ProtectSystem=strict`, `ReadWritePaths`, `ProtectHome`). Both now set `NoNewPrivileges=true`, `ProtectSystem=strict` with an explicit `ReadWritePaths`, `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6`, `RestrictSUIDSGID=true`, `RestrictRealtime=true`, `LockPersonality=true`, and journal-only logging. Validated with `systemd-analyze verify` on Fedora 41 in a container (stub binaries and the `conman`/`docker` users created so the parser gets that far): both units emit **zero** diagnostics. The check was proved to have teeth by a negative control — the same unit with one misspelled directive and one invalid value produces exactly two `Unknown key` / `Failed to parse` errors, so a clean run means something.
- **The units document the hardening that was rejected.** Each file lists the stronger directives deliberately *not* enabled and why: `RestrictNamespaces` breaks Podman CLI mode, `PrivateDevices` hides device nodes some runtimes stat, `ProtectHome` would hide the agent's own storage root the moment anyone runs it rootless (`ResolveStorageDir()` returns `~/.config/conman/stacks` for non-root UIDs, `agent/internal/stack/storage.go`), and `PrivateTmp` would silently change compose build contexts and staged imports. `ReadWritePaths` on the agent includes `/tmp` because `StagingStore` and git clones use `os.MkdirTemp` — a first attempt to redirect that via `Environment=TMPDIR` plus `ExecStartPre=mkdir` was dropped as needless startup coupling for no real security gain. Unverified hardening fails in production instead of in review, so the rejections are written down rather than quietly omitted.

### Changed

- **Trying ConMan no longer requires cloning the repository.** `docker-compose.quickstart.yml` runs the published GHCR images, so evaluating it is four exported secrets, one `curl`, and one `docker compose up -d`. The existing `docker-compose.simple.yml` needs a `git clone`, a full image build, and a manual `docker network create local_stack_backend` first, because it declares that network `external:` for the optional split-backend layout and Compose never creates external networks — `up` aborts with "network ... is declared external but could not be found". Neither of those is wrong for its own purpose, so the quickstart is a separate file rather than a change to the simple one: it has no external network, no Postgres sidecar, and no build args. Verified end to end against `ghcr.io/deziss/conman-server:latest` + `ghcr.io/deziss/conman-agent:latest`: server reaches `healthy`, `GET /api/v1/health` reports `{"database":"ok","docker":"ok"}`, login as the seeded administrator returns a token, and `GET /api/v1/agents` lists the bundled agent as `healthy` on the `docker` runtime. It also fails closed — with `ADMIN_PASSWORD` unset, Compose exits 1 with "required variable ADMIN_PASSWORD is missing a value" instead of seeding an empty-password admin.
- **The arm64 image claim was corrected to match reality.** `docs/INSTALLATION.md` and `docs/SECURITY.md` both said the GHCR images "are published for `linux/amd64` and `linux/arm64`", but the multi-arch build was only merged *after* `v1.5.0` was tagged, so every tag published so far is amd64-only. They now say multi-arch applies from the next release, tell you how to check a tag (`docker buildx imagetools inspect ... | grep -i architecture`), and note that an amd64-only tag still runs on ARM when binfmt/QEMU is registered. `docs/INSTALLATION.md` also had a stray paragraph inserted *inside* the system-requirements table, splitting it in two; the row order is repaired.
- **The README stops overstating runtime parity.** "Three runtimes, one UI" became an explicit per-operation matrix: Docker and Podman-over-its-API-socket are fully managed; raw `containerd` is **monitor-only** (start/stop/logs/exec/file ops/networks/volumes all return `ErrNotSupported`, and compose needs `nerdctl`); Podman's `RUNTIME_USE_CLI=true` is a degraded last resort that cannot list or inspect containers at all, so the dashboard comes up empty; image update checks are Docker-only. Verified by reading `agent/internal/runtime/{containerd,podman}.go` rather than by assumption.
- **The "no telemetry" claim is now precise.** ConMan makes no outbound call until you configure one, but `COM0_API_URL` defaults to `https://com0.deziss.com` and `licencia.deziss.com` is a built-in fallback, so "no external dependencies" was too broad. Both clients refuse to operate without their keys, and every destination is listed in `docs/SECURITY.md#egress-exactly-what-talks-to-what`, which the README now links.

- **Release images are multi-architecture and carry provenance.** `release.yml` now builds `linux/amd64` + `linux/arm64` for both images (via `setup-qemu-action`) and attaches SLSA provenance and SBOM attestations (`provenance: true`, `sbom: true`), so `docker buildx imagetools inspect` reports the originating commit and package inventory, and ARM hosts pull a native image instead of emulating. Verified locally before enabling: the arm64 server image — a statically linked CGO/SQLite build — boots and serves `/api/v1/health` and `/api/v1/version` reporting `aarch64`. **Cosign/Sigstore signing is still not done**, so `docs/SECURITY.md` continues to say "not signed" rather than implying otherwise. Releases are slower than single-arch builds because the arm64 leg is emulated.

### Added (Stack import / export)

Stacks can now be brought in from an archive, a directory, or a repository, and taken back out again as an archive or a git push. The design point is that nothing is deployed by submitting: every import is **preview first, commit second**, so an operator sees the file list, the compose definition that will be used, the services it declares and the warnings before a byte lands in managed storage. Portainer, Dockge and Coolify deploy on submit, which is how a wrong compose file is discovered by the deploy failing. The engine lives in `agent/internal/stack/`; the agent serves it on its own `/api/*` surface and the server proxies it.

- **Three import sources, one preview.** `agent/internal/stack/importer.go` stages a `.zip` upload (`stageFromZip`), an on-host directory (`stageFromDir`) or a git clone, and `buildPreview` reports `suggested_name`, `compose_candidates`, `base_file`, `files`, `total_bytes`, `services`, `warnings` and `refused`. `compose_candidates` is ordered by `docker compose`'s own resolution priority (`compose.yaml`, `compose.yml`, `docker-compose.yaml`, `docker-compose.yml`), so the stack ConMan runs is the stack `docker compose up` would have run; a single wrapper directory (`conman-main/` from a GitHub source archive) is detected and stripped. Only `.zip` archives are accepted — not `tar`, not `tar.gz` — and the extension is checked before the archive is opened.
- **Commit re-roots the tree at the base compose file.** `(*Storage).CommitImport` (`agent/internal/stack/import_commit.go`) writes the base definition as `docker-compose.yml` and copies the rest relative to *the base file's own directory*, because Docker resolves build contexts, `env_file` and relative volume paths against the base file, not the project root. Files *above* that directory (a monorepo reaching `../shared`) cannot exist in a self-contained stack, so they are listed in `outside_source_root` and surfaced as a warning instead of being silently relocated. The base definition is validated before anything is moved, an existing stack of the same name is refused unless `replace` is set, the previous tree is held aside as `<name>.replacing` until the new one is complete (so a mid-way failure rolls back rather than leaving a half-written stack), and a `.conman.import.json` sidecar (`ImportMetaFileName`) records provenance — source kind, ref, commit, the original base filename, and any extra `-f` files. Provenance is deliberately separate from `.conman.spec.json`, which the config editor rewrites on every edit.
- **git through go-git.** `agent/internal/stack/gitrepo.go` uses go-git v5.18.0: `CloneTo` does a shallow single-branch clone (depth 1, capped at 50), tries the ref as a branch then as a tag, resolves `subdir`, records the commit SHA and **deletes `.git` from the result** — an imported stack is a deployment, not a checkout, and repository history and hooks have no business being in a build context or in every backup. Submodules are not fetched. `PushDir` commits in a *scratch clone*, so the live stack directory never gains a `.git` even if the push fails; it keeps the remote's history and adds one commit, and bootstraps the first commit on an empty remote **or onto a branch that does not exist yet** (so pushing to `release/v1` creates that branch, like `git push -u origin release/v1`). `DefaultGitTimeout` is 120 s.
- **The agent image installs `git` at runtime.** go-git implements the `http(s)://`, `ssh://` and `git://` transports itself, but its `file://` transport shells out to the real `git upload-pack` / `git receive-pack`. Without the binary, pointing ConMan at a repository on the agent's own host failed with `exec: "git": executable file not found in $PATH` — so the runtime stage now installs `git` next to the `docker-cli` it already needed for compose. Unit tests could not catch this, because the developer's machine has git; it was found by running the import against a real repository inside the container.
- Credentials (`GitAuth`: http basic/token, or ssh key + passphrase) are accepted only on the call that needs them, erased immediately after the clone, never written to disk, never echoed back; `GitAuth.String()` and `redactURL` keep them out of logs and out of the provenance sidecar, and a URL carrying embedded credentials is rejected outright.
- **Path safety is enforced before any write.** `agent/internal/stack/safepath.go` rejects absolute paths, drive letters, `..` segments, empty segments, embedded NULs and backslash-smuggled separators (`SafeRelativePath`), re-checks containment against a root's *resolved* path so the root itself cannot be a symlink (`ResolveContained`), and filters junk (`.git`, `node_modules`, `__pycache__`, `.venv`, `.idea`, `.vscode`, `.next`, `.terraform`, `*cache*`, `.DS_Store`, `Thumbs.db`) while deliberately *keeping* `dist/` and `vendor/`, which are genuine build inputs for some stacks. Archive entries are validated before extraction; symlink, device and FIFO members are refused rather than sanitised; and the limits are small on purpose — 2 000 entries, 8 MiB per file, 64 MiB total, and a 200:1 declared-uncompressed-to-compressed ratio, which is what a zip bomb looks like before any disk has been spent. The same limits are re-checked against bytes actually read, so a lying header cannot buy extra disk.
- **Previews expire.** `agent/internal/stack/staging_store.go` keeps extracted-but-uncommitted trees under an opaque `import_id` for `StagingTTL` = 30 minutes, at most 32 of them, swept every 5 minutes; committing drops the tree so one preview cannot be applied twice. The registry is in-memory, so an agent restart clears it — a stale id cannot commit a tree nobody has looked at, and nothing sensitive is persisted. Committing a previewed import returns `410 Gone` once its preview has expired. Because bookkeeping is in-memory, a crash or an upgrade left the staging tree behind on disk with nothing left to remove it (and a git preview *is* a full clone), so `NewStagingStore` sweeps leftover `conman-stack-stage-*` / `conman-stack-git-*` directories older than `StagingTTL` at startup — anything newer is left alone, since a second process may hold a preview that is still commitable. Dropping or expiring an entry now removes its whole `cleanupRoot`, not just the staged tree, for the same reason: the clone sitting beside it used to leak.
- **Export, with the environment as the whole point of the dialog.** `agent/internal/stack/export.go` streams a stack directory as a zip (`Content-Disposition: attachment; filename="<name>.zip"`) and can push it to a remote. `.env` is **never** included unless explicitly asked: an export is something operators email around, attach to tickets and check into repositories. `GET /api/stacks/export/summary` reports `files`, `total_bytes`, `env_included` and `env_keys` first, so the UI can name the exact variables an "include" would carry instead of making the operator guess; `exclude` (default) and `names` both ship a generated names-only `.env.example` with empty values, and `include` copies `.env` verbatim. Comments are dropped from the generated example because `# staging password is hunter2` is itself a leak. Agent bookkeeping is excluded by `IsInternalStackFile` (see *Security* below) — as are symlinks, junk paths and any `<name>.replacing` tree. Exporting to git filters the tree through the same policy *before* the copy, so "push to my repo" cannot publish secrets by default.
- **Seven agent endpoints.** Registered in `agent/internal/agent/agent.go` beside the other stack routes and served from `agent/internal/agent/api_import_export.go`: `POST /api/stacks/import/archive|directory|git|commit`, `GET /api/stacks/export/summary`, `GET /api/stacks/export/archive`, `POST /api/stacks/export/git`. They sit behind the same `X-Agent-Token` gate as every other agent route. `writeStackError` maps the engine's failures onto statuses where the distinction is actionable — a bad request (including a ref that does not exist and a git URL go-git cannot use) is `400`, an existing stack or a refused non-fast-forward push is `409` (so the UI can offer *replace* / *force* instead of showing a wall of text), a missing stack is `404`, an expired preview is `410` — and leaves the rest `500`; the engine's message is always the body, so clients read that rather than the code. Those cases are `stack.ErrRefNotFound`, `stack.ErrInvalidGitURL` and `stack.ErrNonFastForward`, matched with `errors.Is` rather than by substring, so an unrelated failure whose text happens to contain "invalid" cannot be mislabelled. A push where nothing changed is **not** an error: `POST /api/stacks/export/git` answers `200 {"status":"unchanged","commit":""}` (versus `{"status":"pushed","commit":"<sha>"}`), because "the repo already matches this stack" is a successful answer to "publish this stack" and the UI says so instead of raising an alarm.
- **`CONMAN_IMPORT_ROOTS` decides what the agent may read from disk.** A `filepath.SplitList` path list (`;` on Windows, `:` in Linux containers) of directories a client may import from. When it is unset the only importable directory is the agent's own stack storage root, which makes "duplicate this stack" work with zero configuration while refusing every other directory — the default cannot safely be "anything on this host", because that turns directory import into a way to copy `/etc` into a stack and download it back. Anything outside the roots is refused with a message naming the variable. The same roots gate `file://` git repositories in both directions — a `file://` repository cannot be cloned *or* pushed to unless it sits inside them, so neither import nor export can reach a repository on the agent's host that the operator has not allow-listed. See `docs/CONFIGURATION.md`.
- **Dashboard.** **Import** sits next to *New Stack* on the Stacks page (`frontend/src/components/stacks/ImportStackModal.tsx`) with Zip archive / Folder on host / Git repository tabs, then preview, then Deploy; a `409` offers *replace* in place rather than making the operator start the preview again. Each stack gets an **Export** action in both the grid and table views (`frontend/src/components/stacks/ExportStackModal.tsx`) for a zip download or a git push, with the environment policy chosen per export and `include` requiring a second, explicit confirmation that lists the variable names. Design input came from Portainer, Dockge and Coolify; their behaviour is not claimed as ours.
- Documentation: `docs/API.md` documents all seven agent endpoints and their proxied equivalents, `docs/CONFIGURATION.md` gains a *Stack Import and Export* section, and `CLAUDE.md` records the new modules and the two-step flow.

### Changed

- **The agent-proxied stack routes are licence-gated, and on Community they now answer `403`.** `AgentHandler.RegisterRoutes` takes an optional `requireFeature` injector (the `api` package cannot import `middleware` — import cycle), and `backend/cmd/server/main.go` passes `middleware.RequireFeature`. All three proxied groups — `GET /api/v1/agents/{id}/stacks`, `GET/POST/PUT /api/v1/agents/{id}/stacks/{stackName}/config`, and the whole write group including `up`, `restart`, `DELETE`, the four import routes and the three export routes — are now wrapped in `RequireFeature("stacks")`. Previously only the DB-backed `/api/v1/stacks` routes were gated, so a Community licence reached the same capability through the proxy while the UI hid the page. On a plan without the `stacks` feature these endpoints return `403 {"license_required":true,"feature":"stacks"}`. **Anything scripted against `/api/v1/agents/{id}/stacks/...` on Community stops working; on Pro and Enterprise nothing changes.**
- **Stack import and export sit on `stacks:write`, not `stacks:read`.** Previewing writes nothing, but it reads caller-supplied sources — an archive, a directory path, a remote repository — and an export can carry the stack's environment, so read-only roles cannot use either direction.
- **The agent module is pinned back to Go 1.24, so its container image builds again.** Adding git support pulled in go-git v5.19.4 and current `golang.org/x/*`, which raised the module's language requirement to Go 1.26 and broke the `golang:1.24-alpine` build with `go.mod requires go >= 1.26.0; GOTOOLCHAIN=local` — a transitive dependency upgrade silently moved the toolchain floor that nothing in the agent's own code asked for. `agent/go.mod` now declares `go 1.24.2` with `github.com/go-git/go-git/v5 v5.18.0` and the matching `golang.org/x/*` versions, so the agent builds on the Go the Dockerfile actually ships.
- **`docker-compose.simple.yml` stamps the build version.** Both services now pass `VERSION=${CONMAN_BUILD_VERSION:-local-dev}` as a build argument, so a locally built image reports the commit it came from instead of the `dev` baked into the Dockerfile default.

### Added (Licencia and Com0 integration)

Conman now talks to the real Licencia licensing server and the real Com0 notification gateway instead of a hand-rolled approximation of both. Every contract below was verified against the live services, and the tests in `internal/license/` and `internal/com0/` pin what those services actually answer rather than what their docs claim.

- **`internal/license/licencia_client.go` - a Licencia v1 client with authenticated responses.** `POST /api/v1/licenses/validate` (+ `reactivate`, `deactivate`) with the `x-api-key` header, and the anonymous `POST /api/v1/licenses/actions/validate-key` route for seat usage, whose proof of possession is `sha256(key)` truncated to 16 hex characters. Responses carry an RFC 9421 message signature (`Licencia-Signature`) over a `Digest` of the body, signed Ed25519 by the tenant key published at `GET /api/v1/tenants/{slug}/keys`; the client recomputes the digest over the bytes it actually received and verifies the signature against a key it selected by `kid` from that pinned set, never against a key the response names. `APIError` separates *transient* (`503 + Retry-After`, `5xx`, `429`, transport failure, unverifiable response) from *verdict* (`REVOKED`, `EXPIRED`, `NOT_FOUND`) and from `MAX_ACTIVATIONS_REACHED`, because those three must not be handled the same way.
- **Licence responses and offline entitlements are verified by default.** `LICENCIA_REQUIRE_SIGNED_RESPONSE` defaults to `true`: accepting an unsigned `{"valid":true}` would mean a man-in-the-middle that strips the header also strips the check. The offline lease (`alg: EdDSA`, `typ: LEA`) is verified against the tenant key set and its hardware claim must match this machine. Turning verification off is logged loudly at boot.
- **`internal/license/service.go` rewritten around state transitions instead of a boolean.** Licencia being unreachable is not a licence verdict: `503`, `5xx`, `429` and transport failures are retried and then frozen in a grace window, so an outage no longer converts paying customers to Community. A `401` on the *server's own* API key freezes entitlements and names `LICENCIA_API_KEY` in the log, because the customer did nothing wrong. `MAX_ACTIVATIONS_REACHED` keeps the tier and sets `seat_blocked`. Only `valid:false` or a revocation/expiry code demotes, immediately and without grace. Grace length and re-validation cadence now come from what Licencia publishes for that licence (`onlineGracePeriod`, clamped to 24 h - 14 d; `checkInInterval`, clamped to 15 min - 24 h) instead of a hardcoded 72 h / 6 h.
- **Licencia plan slugs are honoured.** `entitlements.tier` is a plan slug (`pro`, `conman-enterprise`, or custom names such as `conman-owner` - the slug the live key actually returns), not one of Conman's three capability tiers. `tierForPlanSlug` maps slugs for display while the plan's own feature booleans and numeric limits decide what works; an unknown-but-paid slug gets the highest capability tier so renaming a plan can never silently downgrade a customer. An absent `max_hosts` now means unlimited, matching how Licencia encodes a null limit - reading it as `0` would have locked an Enterprise customer out of adding a second host.
- **Offline mode no longer grants paid features for free.** Previously any non-empty `LICENSE_KEY` with `LICENCIA_URL` unset was served as Pro, and `LICENCIA_URL` defaults to empty, so `LICENSE_KEY=anything` unlocked every paid feature. Offline entitlements now require a lease that was previously verified with Licencia, is unexpired, and is bound to this machine's hardware id.
- **`GET /api/v1/license/seat` reads seat usage without consuming one**, via the anonymous `validate-key` route, so the dashboard can show `1 / 1` on every poll. `POST /api/v1/license/reactivate` re-claims this machine's seat after a rebuild or reinstall, which is the actual fix for `MAX_ACTIVATIONS_REACHED` - the old build just reported a failure and dropped the user to Community. `POST /license/activate` answers with a machine-readable code (`SEAT_LIMIT_REACHED`, `LICENCIA_RESPONSE_UNTRUSTED`, `LICENCIA_API_KEY_REJECTED`, `LICENCIA_UNREACHABLE`, `LICENSE_REVOKED`, `LICENSE_EXPIRED`, `LICENSE_NOT_FOUND`) and carries the current licence state so the UI never displays a tier the customer never lost.
- **`GET /api/v1/license/plans` is a live plan catalogue** built from Licencia's `GET /api/v1/plans` (cached 15 minutes, bundled fallback when Licencia is unreachable, and `source` tells you which you got). Prices and features edited in the Licencia app reach the subscription modal without a Conman release. The checkout link is no longer a 404: it pointed at `/checkout/conman?plan=pro`, a route Licencia does not have, so every purchase button in the modal was dead.
- **`internal/com0/` is a real Com0 client.** `POST /v1/messages` with `Authorization: Bearer`, the 13 uppercase delivery channels Com0 actually dispatches (`EMAIL SMS WHATSAPP RCS VOICE PUSH INSTAGRAM MESSENGER TELEGRAM LINE X_DM DISCORD SLACK_DM`), and `Idempotency-Key` derived from rule + agent + firing so an evaluator restart cannot double-message an operator. `IN_APP` is deliberately absent: Com0 accepts it but ships no dispatcher, so a message sent there is never delivered to anyone. Failures are classified - `403` is a permanent policy gate and is recorded rather than retried, `429` is warmup/quota and stays pending, `5xx`/transport are retryable.
- **Signed Com0 delivery receiver.** Com0's API-key surface has no message read or status endpoint at all, so `POST /api/v1/webhooks/com0` plus the send response are the only delivery truth. `Com0-Signature: t=<ts>,v1=<hmac_sha256(ts + "." + rawBody)>` is verified over the raw bytes with a five-minute window; events land in `Com0Delivery` keyed by delivery id (a replay updates rather than grows) and terminal failures are written back to the channel row. The route is mounted only when `COM0_WEBHOOK_SECRET` is set, so a deployment without one has no endpoint rather than an unauthenticated one. Registering the webhook with Com0 is a JWT control-plane operation and stays an operator step.
- **Delivery outcomes are persisted.** `models.AlertChannel` gained `last_ok`, `last_error`, `last_sent_at`, `retry_pending`. A failed alert used to leave nothing behind but a log line nobody reads; the channel list can now say why an alert did not arrive.
- **`licencia/conman-features.json` and `licencia/conman-plans.json`** are the feature and entitlement payloads for the Licencia app, in its own export format, with `AllFeatureCodes` in `internal/models/license.go` as the matching server-side list. Both are applied to the live ConMan product: the 15 feature codes exist, and the `community` / `pro` / `enterprise` plans carry the entitlement matrix (`community` 1 host / 3 users / 100 messages, `pro` 10 hosts / 25 users / 2 000 messages soft-limited, `enterprise` unlimited with no limit rows at all, since an omitted limit is how Licencia encodes unlimited). `licencia/apply-licencia-catalogue.ps1` re-applies either payload idempotently - Licencia has no bulk importer, and without the script the only way to change a plan is to click through the admin by hand.
- **`licencia/gen-plan-imports.py` derives per-plan upload files** (`conman-plan-<slug>-entitlements.json`) for the app's *Import Plan Entitlements* dialog. That dialog takes one plan's flat rows keyed by `featureKey`, so the multi-plan `conman-plans.json` can never be imported into it, and the distinction is not obvious from the error it returns. Both payload families round-trip against production (`201`, `created:0`, every row `updated`) and match the live export row for row; the import endpoints upsert and never delete, so the script remains the only way to remove an entitlement.
- **`LICENCIA_HARDWARE_ID`** pins the seat identity for containers whose hostname or MAC changes on every start, which otherwise quietly burns one activation per restart until activation starts failing.

### Changed

- **A per-channel Com0 endpoint can no longer move the credential.** An `endpoint` may change the path but never the scheme or host of `COM0_API_URL`. Before this, editing one alert channel was a way to send the project bearer token to any host an attacker chose, and the response was reported as success regardless of status.
- **`com0_alerts` is enforced.** Creating a `com0` channel, changing a stored one's Com0 config, or testing it requires the entitlement and answers `403 {"license_required":true,"feature":"com0_alerts"}`. It is checked inside the handlers rather than on the route group, because the channel type lives in the request body and gating `/alerts/channels` wholesale would take webhook delivery away from plans entitled to it. `trivy` now gates the scanner routes and `update_check` gates image update checking, both of which were listed as paid features but enforced nothing.
- **Community entitlements match the published plan.** Community includes `trivy` and `com0_alerts` (Com0 is metered, not blocked), so the offline fallback grants what the online plan grants instead of differing between the two paths.
- **Entitlements that enforce nothing are sold by nothing.** `health_recovery` and `sso` are removed from every tier's defaults, from the bundled catalogue, and from all three published Licencia plans, because there is no auto-heal evaluator and no OIDC/SAML/Keycloak login to gate. The codes stay in `AllFeatureCodes` so they remain stable, and a plan may still send them as metadata. Only `max_hosts` is enforced; `max_users` and `com0_messages` are now documented as commercial metadata that ConMan does not enforce, rather than limits a customer could rely on.
- **Notification settings list Com0's real channels** and no longer default a channel's endpoint to `http://localhost:3000`, which was Com0's own development port: a production install that left it untouched posted customer alerts to a nonexistent local process and reported success, because the sender ignored the status code.
- **The license panel shows what a licence actually is**: Licencia plan slug, seat usage with a Reclaim Seat action when blocked, numeric plan limits, offline-lease expiry, and a grace message that states how long this specific licence tolerates an outage. The subscription modal reads from the live catalogue.

### Fixed

- **A Licencia plan's host limit could be read backwards.** The live-catalogue mapping initialised `max_hosts` to unlimited and only honoured a plan limit when it found one, while leaving a plan with *no* entitlement rows at the bundled number. Both directions were wrong: when a plan carries an entitlement set, that set is the authority (an omitted `max_hosts` inside it means unlimited), and a plan with no rows at all is a plan someone has not finished configuring, so it must keep the conservative bundled limit rather than look unlimited. `TestFetchLivePlansHostsLimitSemantics` pins all five combinations (explicit, zero, negative, omitted, no rows).
- **`503` during a Licencia database blip could demote a paying customer to Community.** `TransientErrorInterceptor` answers `503` with `Retry-After: 2`, a body of *"Temporarily unavailable, retry shortly"* and deliberately no `code`; that is indistinguishable from a denial unless the status is inspected, and the old path treated every error as a denial.
- **A signature that verified nothing.** The response signature parameter parser did not skip the `,` separator between parameters, so every key after the first arrived as `,algorithm` and lookups failed silently. Caught by running against the live service; `TestParseSignatureParams` now pins the exact header Licencia sends.
- **`TestChannel` returned success when Com0 rejected the message**, and reported a generic `HTTP 400` for an invalid channel name instead of Com0's own explanation - which matters because `whatsapp` and `WHATSAPP` are not the same thing to Com0.

### Documentation

- `docs/CONFIGURATION.md` gains *Licensing and Entitlements (Licencia)* and *Notifications (Com0)* sections, including the failure/behaviour table for each Licencia response class. `.env.example` and `docker-compose.simple.yml` document and forward `LICENCIA_TENANT_SLUG`, `LICENCIA_REQUIRE_SIGNED_RESPONSE`, `LICENCIA_HARDWARE_ID`, `COM0_API_KEY` and `COM0_WEBHOOK_SECRET`; the compose file no longer defaults `LICENCIA_URL`/`COM0_API_URL` at services that were never able to reach them. `docs/API.md` documents the licence endpoints, the activation error codes, Com0 channel config, `/com0/deliveries` and the webhook signature.
- `CLAUDE.md`'s licensing section no longer describes the Keygen-era behaviour, the "empty `LICENCIA_URL` means any key is Pro" fallback, or a tier table that predated plan entitlements.

## [1.5.0] - 2026-12-03

### Fixed

- **`ADMIN_PASSWORD` was never read from the environment, so a fresh install could not boot.** Removing the `"admin"` default in 1.4.0 also removed the only thing that made viper aware of the key: `AutomaticEnv` feeds values into `Unmarshal` only for keys viper already knows, so `Config.AdminPassword` came back empty no matter what was set, and every new deployment restart-looped on *"set ADMIN_PASSWORD to a strong password"* with a perfectly strong password in front of it. `LoadConfig` now registers `SetDefault("ADMIN_PASSWORD", "")` — the key is known, the value is still empty unless supplied — and `TestLoadConfigReadsAdminPasswordFromEnv` fails if any future `Config` field is added without a matching default. The unit tests missed this because `ensureInitialAdmin` was exercised directly, never through `LoadConfig`.
- **`docker-compose.simple.yml` blanked `ADMIN_PASSWORD` instead of passing it through.** The service used `${ADMIN_PASSWORD:-}`, and in this Compose version an explicit empty default short-circuits the `.env` lookup, so a password defined in `.env` reached the container as an empty string. It is now plain `${ADMIN_PASSWORD}`, which hard-fails with a clear message when the value is missing rather than silently starting the server with none.

### Security

- **`ADMIN_PASSWORD` is now bootstrap-only — it no longer resets the administrator password on restart.** Until now the server re-hashed `ADMIN_PASSWORD` onto the configured admin row every boot, which meant an operator who had rotated their password in the UI was silently reverted at the next restart, and anyone who could set an environment variable (or read a compose file) had a permanent, unauthenticated-feeling password-reset path into the dashboard. Startup now looks for an existing administrator first: if one exists, `ADMIN_PASSWORD` is ignored entirely and no credential or role is touched; if none exists, it is required and must clear `IsStrongInitialAdminPassword` (≥16 characters, ≤72 bytes for bcrypt, at least three character classes) or the server exits. Recover an administrator through the user-management API, not through the environment. **This is a behaviour change for anyone who was relying on the restart-to-reset trick.**
- **Recording the existing fail-closed boot check, which was never documented here:** `SECRET_KEY` and `MASTER_API_KEY` have no usable default — `config.LoadConfig` calls `log.Fatal` when either is empty or matches a known placeholder (`your-secret-key-here`, `your-secret-key-change-in-production`, `change-me-in-production`, `conman-master-secret-key`), regardless of whether the server starts from compose, a package, or a bare binary. This landed in code during the 1.3.0 cycle with no changelog entry, so it is written down now; the change set here extends the same posture to `ADMIN_PASSWORD` and `AGENT_TOKEN` and removes the placeholder values that the repo's own templates were still shipping.
- **`AGENT_TOKEN` is only honoured when it is actually strong.** A shared secret under 32 characters, or one containing a newline, now leaves agent registration and proxying disabled rather than enabling them with a guessable PSK. Agent endpoints authenticate with a constant-time comparison.
- **The agent's scrape listener now requires the agent token.** Previously the agent served its whole HTTP API — exec into any container, read and write files, start/stop/remove containers, images, networks and volumes, deploy and delete stacks, prune, and the Prometheus metrics endpoint — to anything that could open a TCP connection to the scrape port, with no authentication whatsoever. Every `/api/*` route and `/prom/metrics` now demand `X-Agent-Token` (or a `Bearer` value) matching the configured PSK, and an unset token rejects all of them instead of admitting everyone. Only `/health`, which reports nothing but liveness, stays open. This is the highest-impact fix in this set: on any host where the scrape port was reachable, the port *was* root-on-the-host.
- **Scrape and proxy destinations are validated, so Conman can't be pointed at the server's own network.** Before this, a registered agent's URL was a string the server would happily dial. `validateAgentScrapeURL` plus a purpose-built dialer now require an `http`/`https` origin with no credentials, query, or path, and every resolved address is checked and then dialed directly (so a DNS answer cannot change between the check and the connect). Loopback, link-local, multicast, unspecified and cloud-metadata addresses (`169.254.169.254`, `100.100.100.200`, `168.63.129.16`, `fd00:ec2::254`, …) are refused outright, and `localhost`/`*.localhost` are never accepted. The new `AGENT_SCRAPE_ALLOWLIST` decides *which* hosts are scrapeable at all.
- **Webhook and registry egress is restricted the same way.** Alert webhooks and Com0 dispatch go through a client that refuses link-local/metadata/multicast/unspecified addresses and never follows redirects — following a redirect would replay the alert body and its auth headers to a host the alert config never named. Registry lookups (`check-update`, manifest inspection) are pinned to public registry addresses, so an image reference cannot be used to make the server issue requests inside your private network.
- **Login is rate limited and no longer distinguishes "no such user" by timing.** `POST /auth/login` runs through a per-source-IP token bucket (≈1 login every 2 seconds, burst 10, `429` + `Retry-After: 30`); the bucket map is bounded and swept, so it cannot be inflated into a memory issue. An unknown email now burns a bcrypt comparison against a fixed dummy hash, so response time no longer tells an attacker whether an account exists.
- **WebSocket hardening on both sides.** Every upgraded connection gets a read limit (64 KiB for exec input, 1 MiB for log/stats relays) so a client cannot make the server buffer unbounded frames, plus a ping/pong keepalive that finally detects dead peers instead of leaving a Docker stream copy parked on a half-open socket. The agent checks the `Origin` header on WebSocket handshakes against its own origin, extended by `AGENT_TRUSTED_ORIGINS`, closing cross-site WebSocket hijacking from any page an authenticated operator happens to visit.
- **JWT parsing is pinned to `HS256`, and `?token=` only works where it is genuinely needed.** Tokens are now validated with `jwt.WithValidMethods([]string{"HS256"})` *and* an HMAC key-type check, so an `alg: none` or RSA-key-confusion token is rejected before signature verification. Because query strings end up in access logs, browser history and `Referer` headers, `?token=` is accepted only when the request carries an `Upgrade: websocket` header — the one case where a browser cannot set a header. The new `RedactedLogger` replaces the default request logger and records the path without the query string, so the tokens that legitimately travel in URLs never reach the log.
- **RBAC is applied to every authenticated route group.** `/stacks`, `/environments`, `/license`, `/alerts/*` and `/scanner/*` previously required *a valid login* and nothing else — any authenticated viewer could deploy stacks, edit alert channels (i.e. choose where the server sends outbound requests and secrets), and activate or deactivate licenses. They now go through the same Casbin `RequirePermission` gate as the container routes, with `viewer` granted read-only on `containers`, `environments`, `stacks`, `alerts`, `scanner` and `license`, and no writes. The dead `middleware/casbin.go` path-prefix enforcer was removed; `authz.InitCasbin` seeds the default policy set.
- **Stack and environment responses no longer carry secrets.** `GET /stacks` and `GET /stacks/{id}` dropped `EnvContent`, and environment listings return an `auth_token_configured` boolean instead of the stored token. Reading a stack's `.env` is a dedicated, separately-permissioned call, `GET /stacks/{id}/environment`, guarded by a new `stacks_secrets` object that the `viewer` role deliberately does not hold. Agent registration responses no longer echo the agent token.
- **Alert channel and rule secrets never round-trip in the clear.** Reads replace any secret-shaped `config` value (`token`, `secret`, `password`, `credential`, `key`, `authorization`, `cookie`, `auth`, `url`, `endpoint`, matched case- and separator-insensitively, recursively) with the literal `<redacted>`, and `PUT` treats that marker as "leave the stored value alone", so the normal read-modify-write UI flow works without ever exposing the secret.
- **`/metrics` and the details in `/health` are no longer anonymous.** `/metrics` answers loopback callers or requests presenting a valid `X-Master-Key` and returns `403` to everyone else; `METRICS_PUBLIC=true` restores the old behaviour and logs a warning at startup. `/api/v1/health` stays public but only announces `healthy`/`degraded`/`unhealthy`, because the failing-check strings used to echo raw database driver and DSN error text — that detail now needs loopback or the master key, which is what the in-container Compose healthcheck uses.
- **The Trivy scanner container is no longer reachable by everything on its network.** Its RPC used to listen on `0.0.0.0:4954` inside a container that has the Docker socket mounted, so any container on the attached network could ask it to talk to the daemon. It now binds `127.0.0.1:4954`, which is all `docker exec` needs. The image is also pinned to an immutable upstream digest instead of a mutable tag, and the agent's own scan path requires `CONMAN_TRIVY_IMAGE` to be digest-pinned before it will run anything — scanning fails closed with a configuration error rather than pulling `latest`.
- **The agent refuses to build hostile command lines.** Anything the CLI runtime providers pass to `docker`/`podman`/`containerd` as a positional argument goes through `ValidateCLIPositional`, which rejects values a CLI would parse as an option (`-v`, `--format=…`), so a container or image ID that starts with a dash can no longer smuggle flags into an argv array that already has the socket behind it. The agent additionally validates image references and `ps` arguments against an allowlist and pins the exec shell to a known set.
- **Volume browsing can no longer read the host filesystem.** `POST /docker/volumes/{name}/browse` interpolates the name into a `<name>:/mnt/volume` bind spec; a name containing `/`, `.` or `:` therefore turned the helper container's mount into an arbitrary host path, read back as root. The name is now matched against Docker's own volume-name grammar.
- **The agent talks to its server over verified TLS by default, and pins what it validated.** `CONMAN_SERVER_URL` with a non-loopback host must be `https://`; the resolved addresses are checked before the token is ever sent, the validated address is pinned per host+port for the process lifetime, and later DNS answers must still contain it. `CONMAN_ALLOW_INSECURE_TRANSPORT=true` relaxes this to private/loopback/link-local answers only — public and metadata addresses stay rejected, and `.local`/`host.docker.internal` suffixes do not bypass the address checks.
- **An exposed agent listener can no longer be plain HTTP by accident.** A listener bound to anything other than loopback must present a matching `AGENT_TLS_CERT`/`AGENT_TLS_KEY` pair (validated at startup, served as HTTPS with a TLS 1.2 floor), or opt into plaintext explicitly with `SCRAPE_ALLOW_INSECURE_PLAINTEXT=true`, which is still refused for public, unspecified and link-local targets.
- **Compose files and packages ship no credentials.** `docker-compose.simple.yml` dropped its committed `LICENSE_KEY` and live `LICENCIA_API_KEY`, and no compose file defaults the agent PSK any more. `docker-compose.scaled.yml` no longer publishes Kong's unauthenticated admin API on `8001`, and `POSTGRES_PASSWORD` is required rather than defaulting to `conman`. `packaging/server.env` / `agent.env` use blank values instead of `change-me-in-production`, and the postinstall generator now fills in blank entries as well as legacy placeholders. **Breaking for deployments that relied on those defaults:** `docker compose -f docker-compose.scaled.yml up` now aborts until `POSTGRES_PASSWORD`, `AGENT_TOKEN`, `AGENT_SCRAPE_ALLOWLIST` and `AGENT_ALLOW_INSECURE_HTTP` are set, Kong's admin API is host-only, and anything that inherited the old demo license/API keys now activates with no key (Community tier) until it is set explicitly.
- **`AGENT_SCRAPE_ALLOWLIST` hostnames are matched exactly; a CIDR no longer admits every name.** `agentHostAllowed` accepted *any* hostname as soon as the allowlist contained one CIDR, so a CIDR-only allowlist — the shape `docker-compose.scaled.yml` tells you to write — behaved as no allowlist at all during registration. Names must now appear verbatim; CIDRs still authorize the *addresses* a name resolves to, which is the only place a prefix can mean anything. Exploiting the old behaviour needed a second step, because the dial-time check re-validated resolved addresses, so this closes an allowlist-enforcement gap rather than an open SSRF.
- **The audit trail is admin-only.** `GET /activities` and `GET /activities/stats` were gated only by the `audit_logs` license feature, so any authenticated caller — `viewer`, `operator`, or a bare API key — could read every recorded login with its source IP, every API-key creation and revocation, and every configuration change. They now additionally require the `activities:read` permission, which the bootstrap policy grants to `admin`.
- **A role that cannot read a stack's `.env` can no longer erase it.** `GET /stacks/{id}/environment` needs `stacks_secrets:read`, but the stack details page treated the resulting `403` as "this stack has no `.env`", seeded its editor with an empty string, and `PUT` that back — which the update path reads as an explicit replacement, truncating the real file and then redeploying from it. An operator clicking *Save & Redeploy* to change a compose file silently destroyed the stack's secrets. The editor now distinguishes "empty" from "not readable", keeps `env_content` out of the request when it never loaded, and is disabled with an explanation.
- **Agent snapshots are marshaled off the state lock, and draining them actually happens.** Read handlers encoded responses while holding `RLock`, so one slow client polling `GET /agents/{id}` stalled report ingestion for *every* other agent for as long as it took to write the body; the copy-under-lock pattern `ListAgents` already used was inconsistent across the other handlers. `Register` and `RegisterLocalAgent` also persisted snapshots with detached goroutines that `Close()` could not see, so those writes were dropped at shutdown. Handlers now copy under the lock and encode after releasing it, and every persist job goes through the bounded write queue.
- **Shutdown gives the write queue a share of its budget instead of none.** The drain reused the same 10 s as `srv.Shutdown`, which in practice is nearly all consumed waiting on long-lived WebSocket connections to close, so `Close()` was handed an already-expired context and the final reports of every agent were lost on each restart. The two phases now split one 10 s budget (7 s listener, 3 s drain reserve) rather than reusing it or stacking two 10 s phases on top of each other — the sum stays inside the container runtime's default stop grace, which nothing in this repo raises, so the drain is neither skipped nor SIGKILLed partway through a snapshot write. Heartbeat writes now go through the same queue (they were the last unpersisted-on-exit path), and a registration whose queue job is refused by saturation writes inline rather than losing the snapshot.

### Added

- **Published container images on GHCR.** A `release.yml` workflow builds and pushes `ghcr.io/deziss/conman-server` (the unified dashboard + API image) and `ghcr.io/deziss/conman-agent` on every `v*` tag, tagged with the release version, `major.minor`, and `latest`. Both Dockerfiles accept a `VERSION` build arg that stamps `buildinfo.Version`, so released binaries report their real version instead of `dev`, and `docker-compose.simple.yml` honours `CONMAN_SERVER_IMAGE` / `CONMAN_AGENT_IMAGE` if you would rather pull than build.
- **`AGENT_SCRAPE_ALLOWLIST`** — comma-separated exact hostnames, IPs, or CIDRs the server is allowed to scrape or proxy. Nothing is reachable that is not listed, which turns agent registration from "the server will dial this" into "the server will dial one of these". Required by `docker-compose.scaled.yml`.
- **`AGENT_ALLOW_INSECURE_HTTP`** — explicit opt-in for plain-HTTP scrape targets, honoured only when the target resolves to a private address. The simple compose file sets it for its local agent on the private network; remote agents should use HTTPS with a real certificate.
- **`METRICS_PUBLIC`** (default `false`) — escape hatch for installations whose Prometheus scraper cannot present a master key, with a startup warning so the exposure is never silent.
- **`GET /api/v1/stacks/{id}/environment`** — returns a stack's stored `.env`, behind the new `stacks_secrets:read` permission, so secret retrieval is an explicit action that can be granted separately from stack reads.
- **`AGENT_TLS_CERT` / `AGENT_TLS_KEY`, `SCRAPE_BIND_ADDRESS`, `SCRAPE_ALLOW_INSECURE_PLAINTEXT`, `CONMAN_ALLOW_INSECURE_TRANSPORT`, `AGENT_TRUSTED_ORIGINS`, `CONMAN_TRIVY_IMAGE`** on the agent, covering the listener, transport, and scanner decisions described above. See [agent/README.md](agent/README.md).
- **[Agent security configuration](agent/README.md)** — the agent-side settings explained as security boundaries rather than tuning knobs, linked from the README and the configuration reference.
- **Tests for the new boundaries:** agent URL validation and dial-pinning, registry egress, RBAC route coverage, the redacted-secrets round-trip, stack response shape, the redacted logger, config policy, report-buffer state, and the agent's TLS/argv/origin rules.

### Changed

- **Access logging records the path without the query string** (`middleware.RedactedLogger`), which is what keeps WebSocket `?token=` authentication from writing JWTs into your logs.
- **Graceful shutdown now stops the background stats collector** instead of letting it outlive the server; the agent's report buffer truncates in place rather than deleting, which fixes drained reports being re-read (and re-sent) on Windows where an open handle blocks removal, and oversized buffer lines are now counted so the size cap is real.
- **Agent push/heartbeat actually pauses between failures** with capped exponential backoff (5s → 60s) and retains transiently-rejected reports for retry; previously a failing server was re-hit as fast as the loop could turn over, and each event-subscription attempt gets its own cancellable context so a wedged watcher is replaced rather than accumulated.
- **The frontend only renders external URLs it can prove are http(s)** (`safeExternalUrl`), so a `javascript:` link in image metadata or a scan report cannot become a click handler, and the packaged nginx stops advertising its version and gains `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy` and `Permissions-Policy`.
- **Login disables its submit button while a request is in flight**, so a slow or rate-limited sign-in can't be double-submitted into the limiter.
- **A denied request no longer looks like an empty dataset.** `ActivityTimeline` and the Activities page swallowed their fetch errors and rendered "No activity records matching filter criteria" behind a table that kept polling every few seconds, so a `403` was indistinguishable from a quiet system. They now distinguish `401`, `403`, and the license-gated `403` (the response already carried `license_required`) from a genuine failure, explain which permission or feature is missing, and stop polling while blocked.
- **Masked alert-channel values display as hidden, not as `<redacted>`.** The channel list rendered the raw masking sentinel as the webhook destination, which read like a broken channel. `displayConfigValue` in `src/utils/format.ts` turns the sentinel into "Hidden (secured)" with a tooltip explaining why, from a single exported constant. Masking itself is unchanged — a Slack/Discord/Telegram webhook URL carries its token in the URL, so it is a credential and stays hidden — and no request path can send the display text back to the API.

### Breaking changes

Existing deployments that relied on the previous defaults will stop starting, or lose access, until they are updated. In rough order of how likely you are to hit them:

- **`docker-compose.scaled.yml` refuses to start** until `POSTGRES_PASSWORD`, `AGENT_TOKEN`, `AGENT_SCRAPE_ALLOWLIST` and `AGENT_ALLOW_INSECURE_HTTP` are set. `POSTGRES_PASSWORD` no longer defaults to `conman`, the agent PSK no longer defaults to `conman-agent-psk`, and `AGENT_ALLOW_INSECURE_HTTP` must be chosen explicitly (`false` for HTTPS agents, `true` only for private-network HTTP). `ADMIN_PASSWORD` now defaults to empty, which is correct for an existing database and fatal for a new one.
- **Kong's admin API is no longer published on port `8001`.** It has no authentication in that file, so it is now reachable only inside the container (`docker compose -f docker-compose.scaled.yml exec kong …`). Anything scripted against `localhost:8001` needs to move inside.
- **`docker-compose.simple.yml` no longer ships a `LICENSE_KEY` or a live `LICENCIA_API_KEY`.** Deployments that silently inherited those values are now Community tier until you set them yourself. The values were committed to a public repository and must be treated as compromised: rotate the API key rather than restoring it.
- **`ADMIN_PASSWORD` no longer resets the administrator password on restart** (see Security above). If your runbook was "set `ADMIN_PASSWORD`, restart, get in", it no longer works; rotate through the user-management API instead.
- **Agents must present the PSK on their scrape port.** Upgrading an agent makes `/api/*` and `/prom/metrics` answer `401` for callers that do not send `X-Agent-Token`. A server scraping an agent is already sending it; an external Prometheus scraping `/prom/metrics` directly must be given the token. An agent whose `CONMAN_SERVER_TOKEN` is unset or a known default now refuses to start with scraping enabled.
- **RBAC now applies to `/stacks`, `/environments`, `/license`, `/alerts/*` and `/scanner/*`,** and `viewer` gets read-only grants plus *no* `stacks_secrets`. Integrations that listed stacks and read `.env` from the same response must call `GET /stacks/{id}/environment`, and any non-admin role that writes stacks, alert channels, licenses or scanner state now needs an explicit policy.
- **Stack and environment payloads changed shape.** `GET /stacks` and `GET /stacks/{id}` no longer include `env_content`, and environments report `auth_token_configured` (bool) instead of `auth_token`. Alert channel and rule `config` values come back as `<redacted>`.
- **`GET /metrics` from a remote host returns `403`** unless you send `X-Master-Key` or set `METRICS_PUBLIC=true`. A Prometheus server on the same host is unaffected.
- **The agent will not start an exposed plaintext listener.** A bind address other than loopback needs a valid `AGENT_TLS_CERT`/`AGENT_TLS_KEY` pair or `SCRAPE_ALLOW_INSECURE_PLAINTEXT=true`. Existing compose files set the opt-in; a bare `conman-agent` that previously bound all interfaces over HTTP now exits, and should either get a certificate or `SCRAPE_BIND_ADDRESS=127.0.0.1`.
- **Agent image scanning is off until you pin an image.** `CONMAN_TRIVY_IMAGE` must be set to a digest-pinned reference or `/api/images/scan` returns a configuration error instead of pulling `aquasec/trivy:latest`.
- **`GET /activities` and `GET /activities/stats` now answer `403` for non-admin roles** (`viewer`, `operator`, API keys) even on an Enterprise license; the audit trail used to be readable by anyone signed in. Grant `activities:read` in the Casbin policy table if another role legitimately needs it.
- **A CIDR in `AGENT_SCRAPE_ALLOWLIST` no longer permits every hostname.** Registered agents whose scrape URL uses a hostname must have that exact name listed; deployments that were relying on `AGENT_SCRAPE_ALLOWLIST=10.0.0.0/8` to admit hostname-based agents must add the names.
- **`AGENT_TOKEN` shorter than 32 characters is now treated as unset,** which disables agent registration and proxying — a deployment that had chosen a short PSK will see its agents stop working rather than keep working weakly.

### Deprecated

- **`COM0_API_URL` and `PAYMENT_SIMULATE` in `.env.example` / `docker-compose.simple.yml` are inert.** No code reads either one — Com0 channels take their endpoint from per-channel config, and payments are not simulated from the environment. They are marked as unused in the template rather than deleted, because `docker-compose.simple.yml` still passes them into the container.

## [1.3.0] - 2026-11-02

### Added

- **Live Stack & Container Reconfiguration with State Convergence:**
  - In-place editing of compose YAML manifests and environment variable files (`.env`) for running stacks directly from the web studio.
  - Automatic atomic state convergence: performs YAML syntax validation, pre-flight checks, and rolling service updates via Docker Compose (`docker compose up -d --remove-orphans --no-build`).
  - Automatic backup and rollback mechanism (`.bak` snapshots) preserving system state if a configuration change fails during convergence.
  - Convergence guarantees persistence across raw `docker restart` commands and host reboots by updating the Docker daemon's internal state.
- **Persistent Stack State Storage (PSS):**
  - Migrated stack configuration persistence from volatile ephemeral directories (`/tmp/conman-stacks`) to dedicated host directories (`/var/lib/conman/stacks/<name>` or rootless fallback `~/.config/conman/stacks/<name>`).
  - Added `.conman.spec.json` metadata manifests preserving stack provenance, source tracking, and configuration hashes.
- **Container Blueprint Synthesizer (Reverse-Adoption Engine):**
  - Added capability to reverse-engineer running standalone Docker containers into clean, reproducible compose specs and environment maps without unmounting volumes or disconnecting networks.
- **Interactive Port Management UI (`PortBadgeList`):**
  - Added new high-performance `PortBadgeList` component capable of intelligently collapsing and grouping high-density and contiguous port ranges (e.g., `8000-8020/tcp`).
  - Added click-to-copy, hover tooltips, and interactive status badges.
- **Brand Identity & Favicon Overhaul:**
  - Added dedicated `ConmanLogo` vector brand asset and matching high-definition SVG browser favicon.

### Changed

- Enhanced Stack studio navigation and editor tabs with side-by-side YAML and `.env` configuration views.
- Updated license proxy and simulation parameters for air-gapped and local testing configurations.

## [1.2.2] - 2026-09-21

### Fixed

- **The type check now actually runs.** CI's "Type check" step and the `build` script used `tsc --noEmit`, which does not follow project references and so type-checked nothing against the solution-style root `tsconfig.json`. Both now use `tsc -b`. Clearing the 132 errors this had been hiding surfaced several real defects:
  - `ContainerDetails`: `TabType` had drifted from the rendered tab list — it was missing `processes` and `activity` (so `setActiveTab` on those tabs was untyped) while still declaring a `metrics` tab that no panel rendered. The type is now derived from the tab list itself (`CONTAINER_TABS`), so the two cannot diverge again.
  - `Containers`: the container inspect dialog rendered with no heading — every other page passes `title` to `InspectModal`, this one did not.
  - `StackDetails`: the `Publishers` type omitted `TargetPort` and `Protocol`, both of which `service.ContainerInfo` in `backend/internal/service/compose.go` sends and the table already tried to render.
  - `ErrorBoundary` accepted no `name` prop although `ContainerLogsPage` passed one; it is now declared and included in the console output so you can tell which boundary tripped.
  - `MountCard`, `PortBadge`, `timeAgo`, and `formatDate` in `ContainerDetails` were unreferenced — the Mounts panel renders inline and had superseded them.
  - `StatsChart`'s tooltip formatter assumed Recharts always hands it a `number`; it now narrows the documented `number | string | (number | string)[]`.
- **Removed two dead components**, `frontend/src/components/ContainerList.tsx` and `frontend/src/components/Login.tsx` (311 lines). Nothing imported either, and both referenced `containerService` / `authService` exports that `services/api.ts` has not had for some time — so neither could compile. The live login page is `pages/Login.tsx`.
- Cleared 76 unused imports and locals. Write-only React state (setter still called, value never read) kept its setter and dropped only the unused binding, so render behaviour is unchanged.

### Changed

- Upgraded **vitest 1.6.1 → 5.0.1**. vitest 1.x bundled its own nested `vite` 5, which collided with the project's `vite` 7 and made `vite.config.ts` untypeable (`Plugin<any>[]` is not assignable to `PluginOption`). The nested copy is gone. `src/test/setup.ts` now imports `@testing-library/jest-dom/vitest`, which is what registers the matchers on vitest's `expect`.

### Known issues

- ESLint reports 177 problems (mostly `@typescript-eslint/no-explicit-any`). ESLint is not part of CI and this release does not address it.

## [1.2.1] - 2026-09-21

### Fixed

- **The frontend CI job had never actually run.** The root `.gitignore` carried a bare `package-lock.json` rule, so `frontend/package-lock.json` was untracked. `actions/setup-node` failed at its cache step (`Some specified paths were not resolved, unable to cache dependencies`) before installing anything, and `npm ci --legacy-peer-deps` had no lockfile to install from either. Every CI run since the workflow was added was green on backend and agent only, with the frontend job failing in under 10 seconds. The lockfile is now tracked (`yarn.lock` and `pnpm-lock.yaml` stay ignored — this repo uses npm), and CI passes end to end for the first time.

  This landed one commit after the `v1.2.0` tag, so a checkout of `v1.2.0` has no lockfile and cannot `npm ci`. Use `v1.2.1` or later.

## [1.2.0] - 2026-09-21

### Changed

- **Relicensed from MIT to AGPL-3.0-or-later.** Full license text added as `LICENSE`; `packaging/nfpm-server.yaml` and `packaging/nfpm-agent.yaml` now declare `AGPL-3.0-or-later`. The network clause applies: running a modified Conman as a network service obliges you to offer that modified source to its users.
- README rewritten for people evaluating the project rather than people already using it — what Conman is for and who it is not for, a feature table, dashboard/containers/hosts screenshots (`docs/images/`), an edition comparison matching `models.DefaultFeatures`, collapsible production install paths, and badges for CI, release, license, and toolchain versions.

### Fixed

- **The frontend did not boot in dev mode.** 20 type-only imports (`ReactNode`, `LicenseInfo`, `Activity`, `ErrorInfo`, `LogEntry`, `BackgroundTask`, `ComponentType`, and others) were written as value imports. With `verbatimModuleSyntax: true` they are emitted as real runtime imports, so Vite failed with `The requested module '/src/types/license.ts' does not provide an export named 'LicenseInfo'` and the app rendered a blank page. All 20 now use the `type` modifier.

### Known issues

- `npx tsc --noEmit` type-checks nothing. The root `tsconfig.json` is solution-style (`"files": []` plus `references`), and `tsc --noEmit` does not follow project references — only `tsc -b` does. Both the CI "Type check" step and the `build` script (`tsc && vite build`) therefore pass unconditionally, which is how the type-import breakage above reached `main`. `tsc -b` currently reports 132 remaining errors (77 × TS6133 unused locals, plus ~13 genuine type errors); switching CI over is deferred until those are cleared.

## [1.1.0] - 2026-09-08

### Security

- **RBAC enforcement on all multi-host agent routes** (`internal/api/agents.go`) — ~45 routes (container/image/volume/network/stack management, exec shell, file upload/download) previously sat behind auth only, with zero permission checks. Now gated by `RequirePermission(obj, act)` grouped by resource (`agents`, `containers`, `images`, `volumes`, `networks`, `stacks`) × `read`/`write`, matching the pattern already used for single-host Docker routes.
- **RBAC itself is now an Enterprise license feature.** `middleware.RequirePermission` checks the `rbac` feature — without it, only the `admin` role passes (any check, any resource), regardless of Casbin policy. Community/Pro effectively get one implicit admin role; multi-role RBAC (viewer/operator/custom) requires Enterprise.
- **Webhook HMAC authentication** for `POST /webhooks/stacks/{id}` (public route, used by CI/CD). Previously accepted any request with a valid sequential integer ID — no secret. Now requires `X-Webhook-Signature: sha256=<hex HMAC-SHA256 of the raw body>` computed with a per-stack secret (`Stack.WebhookSecret`, generated on `CreateStack`, shown once, regenerable via new `POST /stacks/{id}/webhook-secret`). Split the old dual-purpose handler: `WebhookDeploy` (public, HMAC-required) vs `DeployStack` (authenticated dashboard "Deploy" button, no HMAC — already behind JWT + RBAC + the `stacks` feature).
- **Server refuses to boot** with a default/placeholder `SECRET_KEY` or `MASTER_API_KEY` (`your-secret-key-here`, `change-me-in-production`, etc.) instead of only logging a warning. Compose files now require these via `${VAR:?...}`; the systemd packaging postinstall script auto-generates real random secrets into `/etc/conman/server.env` on first install.
- **Stack name allowlist validation** (`^[a-z0-9][a-z0-9_-]{0,62}$`, `service.ValidateStackName`) closes a path-traversal hole — `stack.Name` was joined unvalidated into a filesystem path (`filepath.Join(dataDir, stack.Name)`) that a compose file then got written to and executed.
- Bounded HTTP client timeouts on the agent reverse-proxy paths (30s shared client, 15s file-listing) — both previously used `http.Client{}`/`http.Get` with no timeout at all.
- Request body size limits: `api.ReadJSON` now caps at 10 MiB by default; the 4 unauthenticated-by-PSK-only agent endpoints (`register`, `heartbeat`, `report`, `events`) use explicit per-endpoint limits (1 MiB, except `report` at 25 MiB for full host inventory payloads).
- Fixed 3 unguarded `id[:8]` slices (agents.go event logging, alert evaluator's offline-agent message, agent's own ID-based name fallback) that panicked on any ID shorter than 8 characters — the alert evaluator one ran in an unrecovered goroutine, so it could permanently kill the alerting loop.
- `RevokeAPIKey` was an empty function body (`TODO: Parse ID from URL and delete`) — implemented, scoped so a user can only revoke their own keys.
- API key expiry (`ExpiresAt`) is now actually enforced in `AuthMiddleware` (was stored but never checked); added `LastUsedAt` tracking on successful auth.
- `User.Password`, `APIKey.Key`, and `Stack.WebhookSecret` are no longer serialized in any API response (`json:"-"`) — each is shown in full exactly once, at creation, via a dedicated response wrapper; every other read only ever sees a short prefix or nothing.
- Fixed `internal/authz.InitCasbin` loading `model.conf` via a relative path (`"internal/authz/model.conf"`) that only resolved when the process's cwd happened to be the repo root — broke under `go test` and would have broken any packaged binary launched from elsewhere. Now embedded into the binary at build time (`//go:embed`).

### Added

- New `api` license feature (Pro+Enterprise) gating `/profile/keys/*` (self-service API key management).
- `/activities` (audit log) now gated behind the existing Enterprise-only `audit_logs` feature — previously ungated despite being sold as an Enterprise perk.
- Unit tests for `internal/middleware`, `internal/authz`, and `internal/license` (previously zero coverage) — covers the RBAC license gate, Casbin bootstrap policy matrix, `AgentAuthMiddleware`, master key / API key (incl. expiry) / JWT auth paths, and tier → feature mapping.
- `.github/workflows/ci.yml` — backend + agent (`go vet` + `go test`) and frontend (`tsc --noEmit` + `vitest run`) on every push/PR to `main`. Previously no CI existed at all.

### Changed

- Images and Containers pages are now full-width (previously capped at `max-w-[1600px]`); their Name/Actions columns stay fixed (`position: sticky`) while the rest of the table scrolls horizontally.

### Removed

- Root `Dockerfile`, `config.yaml`, `scripts/setup.sh` — leftovers from a pre-Go Python predecessor; `Dockerfile` referenced a `requirements.txt`/`src/` that no longer exist and could not build.
- `docker-compose.yml` — stale and broken (wrong ports, agent had no auth token so it couldn't connect), and was what bare `docker compose up` picked with no `-f` flag. `docker-compose.simple.yml` is the only compose file now.
- `zitadel-config.yaml` and the Zitadel/Kong-with-Postgres services in the removed `docker-compose.yml` — dead experiment with zero integration code anywhere in the repo (auth is JWT + Casbin, unrelated to Zitadel).
- `frontend/src/modules/LogExplorer/` — ~550 lines with zero references from any route or import.

### Fixed

- Removed Claude AI co-authorship trailers from git history (16 commits) via `git filter-repo`.

## [Unreleased] - 2026-04-12

### Added (Licensing System — Keygen.sh)

#### Backend
- **`backend/internal/models/license.go`** — `LicenseCache` GORM model (single-row singleton); stores tier, validity, expiry, max hosts, features JSON, machine ID, grace period end
- **`backend/internal/license/service.go`** — `LicenseService` with in-memory `LicenseState`, direct HTTP calls to Keygen.sh REST API, machine activation/deactivation, 72-hour grace period on network failure, background re-validation every 6 hours
- **`backend/internal/license/fingerprint.go`** — Deterministic machine fingerprint (SHA256 of hostname + MAC address)
- **`backend/internal/api/license.go`** — License REST endpoints: `GET /license`, `POST /license/activate`, `POST /license/deactivate`, `POST /license/validate`
- **`backend/internal/middleware/license.go`** — `RequireFeature(feature)` middleware; returns `403` with `{"license_required": true, "feature": "..."}` when feature not available on current tier
- License middleware injected into all protected routes; Stacks and Alerts routes wrapped with `RequireFeature("stacks")` / `RequireFeature("alerts")`
- Host limit enforced in `AgentHandler.Register()`: returns `403` if `License.CanAddHost()` is false
- `LicenseCache` added to AutoMigrate in `main.go`
- Three env vars: `LICENSE_KEY`, `KEYGEN_ACCOUNT_ID`, `KEYGEN_PRODUCT_ID` (offline Pro fallback if account ID not set)

#### Frontend
- **`frontend/src/types/license.ts`** — `LicenseTier`, `LicenseInfo` interface, `TIER_LABELS`, `TIER_COLORS`, `FEATURE_LABELS`, `ALL_FEATURES` constants
- **`frontend/src/contexts/LicenseContext.tsx`** — `LicenseProvider` context; fetches `/api/v1/license` on mount, re-fetches every 30 minutes; exposes `license`, `loading`, `hasFeature()`, `isProOrAbove`, `isEnterprise`, `activateLicense()`, `deactivateLicense()`, `refreshLicense()`
- **`frontend/src/components/settings/LicenseSettings.tsx`** — License tab in Settings: current plan card, host usage progress bar, feature availability checklist, key input with Activate/Deactivate, grace period warning, force re-validate button
- **`frontend/src/components/ui/UpgradePrompt.tsx`** — Reusable gate component shown when accessing a feature not available on current tier; links to Settings > License
- Tier badge (Community / Pro / Enterprise) shown at bottom of sidebar
- Lock icon on Stacks nav link when `stacks` feature is unavailable
- Grace period warning banner in `DashboardLayout` above main content when license is offline
- `api.ts` interceptor tags 403 responses with `license_required: true` as `error.isLicenseError` for UI upgrade prompts
- `App.tsx` wraps `HostProvider` with `LicenseProvider`
- Settings page adds License tab with `ShieldCheckIcon`

#### Tier Structure

| | Community (Free) | Pro | Enterprise |
|---|---|---|---|
| Max hosts | 1 | 10 | Unlimited |
| Stacks | — | Yes | Yes |
| Alerts | — | Yes | Yes |
| Multi-host | — | Yes | Yes |
| Update checking | — | Yes | Yes |
| RBAC / SSO | — | — | Yes |
| Audit logs | — | — | Yes |

No `LICENSE_KEY` = Community tier (single-host, fully functional). Never crashes on license validation failure.

### Added (Image Status Display)
- Images page now shows a **used / unused** status badge on each image card
- Backend `GetAgentImages()` cross-references image IDs and repo tags against the active container list to compute `status: "used" | "unused"`
- `AgentImageResponse` struct in `agents.go` extends `protocol.Image` with `Status` and `UpdateAvailable` fields; `protocol.Image` itself unchanged

### Fixed (Container Resource Metrics)
- CPU%, memory, disk I/O, network Rx/Tx were blank on the Containers page for agent-managed hosts
- `GetAgentContainers()` now merges `agent.Metrics[containerID]` into each container response (`AgentContainerResponse` struct)
- `formatMetricBytes()` helper formats `uint64` byte values to human-readable strings (KB/MB/GB)

---

## [Unreleased] - 2026-04-08

### Added (Linux Packaging)
- `.deb` and `.rpm` packages for both server and agent via nfpm
- Systemd service files: `conman-server.service`, `conman-agent.service`
- Environment config files: `/etc/conman/server.env`, `/etc/conman-agent/agent.env`
- Pre/post install scripts (user creation, service enable, directory permissions)
- Build script: `packaging/build-packages.sh` for one-command package generation

### Added (Documentation)
- `docs/INSTALLATION.md` -- Complete installation guide for packages, Docker, and source builds
- `docs/CONFIGURATION.md` -- Full environment variable reference for server and agent
- `docs/API.md` -- Complete REST API reference with request/response examples

### Added (Native containerd Support)

#### ContainerdProvider
- New `agent/internal/runtime/containerd.go` — full `ContainerRuntime` implementation for containerd
- Connects via gRPC to `/run/containerd/containerd.sock` with namespace support (`CONTAINERD_NAMESPACE`)
- Full support: Ping, Info, ListContainers, InspectContainer, RemoveContainer, ListImages, PullImage, RemoveImage, WatchEvents
- Stub support: Networks (returns empty — containerd uses CNI), Volumes, Logs/Exec/Stats streaming (ErrNotSupported)
- Best-effort compose via `nerdctl compose` if available in PATH

#### Runtime Auto-Detection
- Agent auto-detects available runtime when `RUNTIME_TYPE=auto` (new default)
- Detection order: Docker socket -> Podman socket -> containerd socket -> fallback Docker
- `CONTAINERD_NAMESPACE` env var for selecting containerd namespace (default "default")

#### Extended ContainerRuntime Interface
- Added 12 new methods: ContainerStart/Stop/Restart, ContainerLogs, ContainerStatsStream, ExecInteractive, ListContainerFiles, DownloadContainerFile, SystemDiskUsage, CreateNetwork, DuplicateNetwork, WatchEvents
- Added supporting types: LogsOptions, ExecSession, FileEntry, DiskUsage
- Added `ErrNotSupported` sentinel error for graceful degradation
- Docker and Podman providers implement all new methods

#### Protocol Changes
- `HostInfo` now has `runtime_type`, `runtime_version`, `runtime_root_dir`, `namespace` fields
- `AgentRegistration` includes `runtime_type` for backend tracking
- `DockerVersion`/`DockerRootDir` kept as deprecated backward-compat aliases

#### Backend
- `Agent` model has new `RuntimeType` field (auto-migrated)
- `AgentState` includes `RuntimeType` in API responses
- `GET /agents?runtime=containerd` filter support
- Registration stores and serves runtime type

#### Frontend
- Runtime selector buttons (Docker / Podman / Containerd) in AddHostModal
- Containerd shows binary download + systemd service install commands (no Docker required)
- Runtime badge on Hosts page with color-coded styling (blue=Docker, purple=Podman, amber=Containerd)
- System info shows "Runtime" instead of "Docker Version"
- HostContext types updated with runtime fields

### Added

#### Multi-Runtime Support (Agent)
- **Runtime abstraction layer** (`agent/internal/runtime/`) with `ContainerRuntime` interface supporting Docker and Podman
- **Docker provider** -- Full implementation using Docker Go SDK for containers, images, networks, volumes, compose
- **Podman provider** -- API mode (Docker-compatible socket) and CLI mode (rootless `podman` binary fallback)
- **Rootless port validation** -- `ValidateRootlessPort()` and `ValidateComposePorts()` for Podman rootless restrictions
- **Runtime factory** -- Auto-selects provider based on `RUNTIME_TYPE` environment variable
- **Structured logging** (`agent/internal/log/`) -- JSON-formatted, leveled, correlation-ID-aware logging
- **Retry logic** (`agent/internal/retry/`) -- Exponential backoff with configurable max attempts, jitter, and timeout

#### Production Hardening (Backend)
- **Agent authentication** -- `AgentAuthMiddleware` validates `X-Agent-Token` PSK on all agent-facing endpoints
- **PostgreSQL support** -- Dual-driver config (`DATABASE_DRIVER=sqlite|postgres`) with transparent GORM switch
- **Agent state persistence** -- `AgentSnapshot` model stores full agent state in DB; survives backend restarts
- **Time-series metrics** -- `MetricsStore` in `backend/internal/metrics/` with TimescaleDB hypertable support
- **Historical metrics API** -- `GET /metrics/containers/{id}` and `GET /agents/{id}/metrics` with time-range queries
- **Prometheus instrumentation** -- `/metrics` endpoint, Chi middleware for request count/latency, agent/report gauges
- **Alert system** -- `AlertRule`, `AlertChannel`, `AlertEvent` models with evaluator loop and webhook notifications
- **Alert API** -- Full CRUD for rules, channels; event listing with agent/resolved filters
- **Agent tags** -- `Tags` field on Agent model; `PUT /agents/{id}/tags`; `GET /agents?tag=` filtering
- **Write queue** -- Buffered channel with 4-worker pool for report ingestion, replacing ad-hoc goroutines
- **Health endpoint** -- `/api/v1/health` now checks DB connectivity and Docker daemon status

#### Agent Reliability
- **Persistent agent ID** -- Auto-generated UUID saved to `/var/lib/conman-agent/agent-id`; survives restarts
- **Exponential backoff** -- Registration blocks with backoff (5s-60s, up to 5min). Push/heartbeat failures use jittered backoff
- **Report buffering** -- On-disk JSON-lines buffer at `/var/lib/conman-agent/report-buffer.jsonl` (max 100 reports); drained on reconnect

#### Deployment
- **`docker-compose.simple.yml`** -- Updated with `AGENT_TOKEN`, `DATABASE_DRIVER`, optional PostgreSQL service (profile: postgres)
- **`docker-compose.scaled.yml`** -- New: PostgreSQL + N stateless backend instances behind Kong API Gateway
- **`kong-scaled.yml`** -- Kong declarative config with upstream health checks

### Fixed
- Removed debug `agent_report_dump.json` file writing from `ReceiveReport`
- Fixed corrupted `log.go` and `retry.go` files (reversed/concatenated code from previous agent)
- Fixed missing `os`/`os/exec` imports in `runtime/docker.go`
- Fixed missing closing brace in `DockerProvider.RemoveStack()`
- Fixed `InspectContainer` type mismatches (port types, command string, created timestamp, NetworkMode)
- Fixed `InspectImage` not handling 3 return values from `ImageInspectWithRaw`
- Fixed `RemoveImage` not discarding first return value
- Fixed `RemoveVolume` using non-existent `volume.RemoveOptions` (API takes bool directly)
- Fixed `ValidateComposePorts` only checking first port line (early `break`)
- Fixed duplicate `TestPodmanProviderCLIMode` across test files
- Fixed duplicate `package retry` declaration in test file
- Fixed missing `encoding/json` import in log test file
- Migrated `api.go` from non-existent `a.docker` field to `a.dockerClient()` helper (24 references)
- Migrated `pusher.go` event watcher from `a.docker.Events()` to `a.dockerClient().Events()`
- Added `ImageUpdate` protocol type referenced by runtime interface but missing from protocol package

### Changed
- Agent struct now uses `runtime.ContainerRuntime` interface instead of direct `*client.Client`
- `NewAgentHandler` now accepts `*metrics.MetricsStore` parameter
- Report ingestion uses write queue workers instead of unbounded goroutines
- CORS headers now include `X-Agent-Token`
