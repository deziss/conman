<div align="center">

# Conman

**One dashboard for every container host you run — Docker, Podman, Kiri, and containerd.**

No Kubernetes. No account required to run it. Nothing leaves your network unless you configure it to.

[![CI](https://github.com/deziss/conman/actions/workflows/ci.yml/badge.svg)](https://github.com/deziss/conman/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/deziss/conman?sort=semver)](https://github.com/deziss/conman/releases)
[![License: AGPL v3](https://img.shields.io/badge/license-AGPL--3.0-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/go-1.24-00ADD8?logo=go&logoColor=white)](backend/go.mod)
[![React](https://img.shields.io/badge/react-19-61DAFB?logo=react&logoColor=black)](frontend/package.json)

[Quick start](#quick-start) · [Features](#what-you-get) · [Installation](docs/INSTALLATION.md) · [Configuration](docs/CONFIGURATION.md) · [Security](docs/SECURITY.md) · [Benchmarks](docs/BENCHMARKS.md) · [Agent security](agent/README.md) · [API](docs/API.md)

![Conman dashboard showing four hosts with live CPU, memory, and disk usage, above 24-hour history charts for the selected host](docs/images/dashboard.png)

*Screenshots below are from v2.5.0 and show a test fleet, not your data.*

</div>

---

## Why Conman

If your containers live on more than one machine, you end up SSH-ing between hosts and running `docker ps` over and over. Conman replaces that with a single web dashboard.

A lightweight agent runs on each host and pushes its inventory and metrics to a central server. You get one place to see every container, image, network, volume, and stack you run — and you can start, stop, inspect, exec into, and redeploy them without leaving the browser.

**Conman is a good fit if you:**

- Run containers on several hosts and want one view across them
- Use Podman or containerd and can't use Docker-only tools
- Want to self-host on your own infrastructure with no telemetry and no mandatory
  external calls — the optional Deziss integrations (licensing, alerts) are inert
  until you supply their keys, and every outbound destination is listed in
  [Security](docs/SECURITY.md#egress-exactly-what-talks-to-what)
- Need an audit trail and per-role permissions over who can touch production containers

**It is probably not what you want if** you run a single laptop's worth of containers (`docker ps` is fine) or you need a full Kubernetes control plane (Conman monitors containerd nodes, it doesn't schedule pods).

## How it compares

Checked against each project's own repository in December 2026. This is not a
scoreboard — the last row matters more than the columns, and two of these tools
are probably the right answer for you. On resource use specifically, all three
are tens of megabytes and roughly equivalent; see
[Benchmarks](docs/BENCHMARKS.md) for the measurements, including the case where
ConMan is worse.

| | **Conman** | Portainer CE | Komodo |
|---|---|---|---|
| Licence | AGPL-3.0 | Zlib | GPL-3.0 |
| Container engines | Docker, Podman, Kiri, and raw `containerd` | Docker, Swarm, Podman, Kubernetes, ACI | Docker; Podman via a `podman`→`docker` alias |
| Kubernetes | No — monitors containers, does not schedule pods | Yes | No (it deploys to hosts) |
| Built for | Fleets of plain hosts, including networks with no internet | One product line, many environment types | Building and deploying your own software to many servers |
| Runs fully offline | Yes — no outbound calls until you configure one, and Trivy can scan from a seeded DB (`CONMAN_TRIVY_OFFLINE`). Enumerated in [docs/SECURITY.md](docs/SECURITY.md) | Registry/template traffic; verify against their docs | Registry/image-check traffic; verify against their docs |
| RBAC / SSO | Local accounts + scoped API keys; roles beyond admin need a paid plan | RBAC, SSO, GitOps, audit and edge management are Business Edition | Built in, no paid tier |
| Stack import from zip / folder / git, preview before writing | Yes, and export back to zip or a git push | Templates and GitOps instead | Git-based deployment is the core model |
| Maturity / scale | Small and moving fast | Largest installed base in this space | Large and active community |

**Choose Portainer if** you need Kubernetes, Swarm, or ACI in the same UI, or
you want the most battle-tested option and will pay for SSO and RBAC rather than
run with one admin role.

**Choose Komodo if** your problem is *deploying* your own services — build from
git, roll out to N servers, webhook-triggered — rather than inspecting and
operating containers that already run.

**Choose Conman if** you run Docker and Podman on a set of hosts with no
Kubernetes and no internet route, and want one dashboard plus a vulnerability
scan that works when nothing else can phone home.

**Be skeptical of all three** on the specifics that matter to you, and check
[docs/SECURITY.md](docs/SECURITY.md) for exactly what Conman does *not* have: no
mTLS between agent and server, no SSO, no image signing, and no management operations on raw `containerd` that need the host `nerdctl` (compose, bridge networking) unless `nerdctl` is installed on the agent host.

## What you get

| | |
|---|---|
| **Multi-host fleet view** | Every agent reports CPU, memory, and disk in near real time. Switch hosts from one dropdown. |
| **Four runtimes detected, two fully managed** | Agents auto-detect Docker, Podman (including rootless), Kiri, or containerd (namespace-aware) at startup. Kiri speaks the Docker API, so it gets Docker's feature set minus Swarm. Docker and Podman-over-its-API-socket get the full lifecycle; containerd has native lifecycle, logs, exec, stats, events, file browsing, networks, volumes, image pulls and update checks, with create and compose going through the host `nerdctl` — see [runtime support](#runtime-support). |
| **Full container lifecycle** | Start, stop, restart, kill, remove, and prune. Inspect config, browse the filesystem, and upload or download files. |
| **Live logs and terminal** | Streaming logs with search and structured parsing, plus a real `xterm.js` shell into any running container. |
| **Images, networks, volumes** | Pull, tag, and prune images; inspect networks and IPAM config; see volume sizes and what references them. |
| **Compose stacks & live reconfiguration** | Deploy, live-edit YAML manifests and .env files with atomic state convergence and rollback, persistent stack storage, and HMAC-signed webhooks. |
| **Namespaces** | One view per Kubernetes namespace, Swarm stack, Compose project, Podman pod or containerd namespace, across every host. Workload, then pod, then container, with restarts, OOMs, CrashLoop detection and a stored event timeline. Kubernetes-owned containers get container-level actions plus copyable `kubectl` hints; conman never talks to the Kubernetes API. |
| **Swarm services** (Pro) | Docker Swarm services appear inside their stack's namespace with desired versus running replicas and update state. Scale replicated services, force a restart, roll back, and open task lists and service logs. Actions go through any reachable manager agent; global and job services cannot be scaled. A worker host joins its cluster's namespace through the node list a manager reports, so one stack is one namespace across managers and workers; a worker that no manager lists yet (or whose manager runs an older agent) stays under its own host. |
| **Replica groups** (Pro) | Keep N copies of one container on hosts you choose, with rolling updates, scale, pause and crash backoff. It reconciles on a 15 s tick and within about two seconds of a replica dying, and pulls the image before it creates a replica. One backend instance reconciles at a time. It keeps copies running; it is not a scheduler, so there is no service discovery, load balancing or cross-host failover. |
| **Consolidated logs** (Pro) | One live, time-ordered stream for a whole namespace, workload, pod or container across every host, with per-source colours, filters and regex search. |
| **Stack import and export** | Bring a stack in from a `.zip`, a folder on the host, or a git repository — previewed before anything is written — and take it back out as a zip or a git push. |
| **Alerting** | Rules on agent heartbeat, container state, and resource thresholds, dispatched to Slack, Discord, or any webhook. |
| **Vulnerability scanning** | On-demand and scheduled Trivy scans with CVE breakdown and severity filtering. |
| **RBAC and audit log** | Casbin-backed roles across every resource, plus an activity log of who did what. |
| **Metrics and API** | Prometheus endpoint, a documented REST API, and scoped API keys with expiry. |
| **Reports and history** | Dashboard history of containers, images, volumes, networks, disk and host CPU/memory/network/GPU over a range you pick, on every edition; a Reports page (Pro and above) for images, containers and volumes with CSV export. See [Reports and history](#reports-and-history). |

### Runtime support

The agent auto-detects the runtime on each host. What you can then do depends on
which one it found, and pretending otherwise wastes your time, so here is the
actual matrix, read off the runtime implementations.

| | Docker | Podman (API, default) | Podman (`RUNTIME_USE_CLI=true`) | containerd |
|---|---|---|---|---|
| List / inspect containers | yes | yes | **no** (not implemented) | yes |
| Host inventory and metrics | yes | yes | yes | yes |
| Per-container live stats | yes | yes | **no** | yes |
| Start / stop / restart / kill / remove | yes | yes | yes | yes (native gRPC) |
| Live logs | yes | yes | **no** | yes (CRI, nerdctl and conman log-driver containers; others report why) |
| Exec terminal | yes | yes | **no** | yes |
| Container create | yes | yes | **no** | yes ¹ |
| File browse / download | yes | yes | **no** | yes ² |
| Networks | yes | yes | partial (create works, listing does not) | yes ³ |
| Volumes | yes | yes | partial (create/remove work, listing does not) | yes ⁴ |
| Compose stacks | yes | yes | yes | yes ⁵ |
| Scale a compose service | yes | yes | yes | yes ⁵ |
| Image update checks | yes | yes | **no** | yes |
| Live container events | yes | yes | **no** | yes (all watched namespaces) |
| Swarm services (scale, restart, rollback, logs) | yes (manager hosts) | no | no | no |
| Clear build cache / build cache sizes | yes | yes | **no** | yes, via `buildctl` ⁶ |

| Per-container live stats | yes | yes | **no** | **no** |
| Start / stop / restart / kill / remove | yes | yes | yes | **stop and remove only** |
| Live logs | yes | yes | **no** | **no** |
| Exec terminal | yes | yes | **no** | **no** |
| File browse / download | yes | yes | **no** | **no** |
| Networks | yes | yes | partial (create works, listing does not) | **no** (containerd has no built-in networking) |
| Volumes | yes | yes | partial (create/remove work, listing does not) | **no** |
| Compose stacks | yes | yes | yes | only with `nerdctl` installed |
| Image update checks | yes | **no** (always "no update") | **no** | **no** |
| Live container events | yes | yes | **no** | yes |
| GPU metrics (NVIDIA) | host and per container | host and per container | host only | host only |
| Build cache and volume sizes | yes | yes | **no** | **no** |

Three things to take away:

**Kiri is Docker's feature set, minus Swarm.** Kiri (libracoder/kiri) serves the
Docker Engine API, so the agent talks to it with the Docker client and the matrix
below reads as the Docker column. The one difference is Swarm: Kiri has no Swarm, so
service actions are reported as unsupported. The host is still labelled `kiri`, not
`docker`, so the badge and capabilities match what is actually there. On Linux the
agent finds it on `/run/kiri/docker.sock` (or `$HOME/.kiri/run/docker.sock`); on
Windows on `\\.\pipe\kiri` — never on `\\.\pipe\docker_engine`, which Kiri hands back
to Docker Desktop.

**Podman works well over its API socket and poorly in CLI mode.** The default
path uses Podman's Docker-compatible socket (`/run/user/1000/podman/podman.sock`
or `/run/podman/podman.sock`, both auto-detected) and gets near-complete parity.
`RUNTIME_USE_CLI=true` is a degraded last resort: it can start, stop, restart and
pull, but it cannot list or inspect containers, so you get an empty dashboard.
Enable it only if the socket is genuinely unavailable. Podman's API mode answers
image update checks through the same registry check Docker and containerd use.

**containerd is managed at the container level.** Discovery across namespaces,
inventory with Kubernetes pod (CRI sandbox) grouping, image listing, host metrics,
live stats, exec, logs and events work natively over the containerd socket, and
start, stop, restart, kill, pause, update and remove all run through the containerd
client. Container create, file browsing, networks, volumes, image update checks, disk
usage and compose are available. Four of them depend on tools on the **agent
host**, which conman does not bundle:

- **¹ Create** uses `nerdctl run -d`, which gives CNI networking, published ports,
  bind and named volumes, and nerdctl logging. nerdctl must be installed on the
  host (its OCI hooks and CNI plugins run in the host mount namespace). Without
  it, conman creates host-network containers only, and the capability reason says so.
- **² File browsing** reads a *running* container through `/proc/<pid>/root`. A
  stopped container returns "not running" with the reason; conman does not mount
  snapshots.
- **⁵ Compose and scaling** need `nerdctl compose` on the host. Without it the
  stack actions return "not supported" with the reason. Scaling persists the
  replica count in `conman.scale.override.yml` and refuses services with
  `container_name` or a fixed host port.
- **³ Networks** are CNI conflists in `CNI_CONF_DIR` (default `/etc/cni/net.d`).
  Conman lists, inspects, removes and prunes them, and creates them with
  `nerdctl network create` or a nerdctl-compatible bridge conflist. Connecting a
  running container to a network is not supported: re-create the container with it.
- **⁴ Volumes** use nerdctl's on-disk layout under `NERDCTL_DATA_ROOT`, so both
  tools see each other's volumes. A volume a container mounts cannot be removed.

**⁶ Build cache** — clearing it and the size in `system df` — is a BuildKit
concern rather than a containerd one: the agent runs `buildctl`, which the agent
image ships, against the host `buildkitd` socket (`BUILDKIT_SOCKET`, default
`/run/buildkit/buildkitd.sock`). A containerized agent needs that socket mounted;
without it the capability reports the reason and the action stays disabled.

Image scanning uses the host `trivy` binary when there is no docker CLI on the
agent host. On Kubernetes nodes conman can act on kubelet-owned containers, but
`K8S_CONTAINER_OPS=observe` turns that off, and protected namespaces block stop and
kill. Scheduling pods is permanently out of scope — that is what Kubernetes is for.


<details>
<summary><strong>More screenshots</strong></summary>

**Namespaces** — Kubernetes, Swarm, replica-group, Podman, Compose, containerd, and standalone scopes in one list, with restarts, OOM kills, and CrashLoop flags:

![Namespaces page grouping eight scopes by kind, with a CrashLoop flag on the Kubernetes payments namespace](docs/images/namespaces.png)

**Containers** — list or grid inventory with live CPU, memory, and I/O per container (grid view shown):

![Containers page in grid view showing six containers with live CPU and memory sparklines, IP addresses, and ports](docs/images/containers.png)

**Hosts** — every registered agent with its runtime, health, and container counts:

![Hosts page showing four agents running docker, podman, and containerd](docs/images/hosts.png)

</details>

## Quick start

Fastest path — published images, no clone, no build. You need Docker with the
Compose plugin, and four secrets (ConMan refuses to boot without them):

```bash
export SECRET_KEY=$(openssl rand -hex 32)
export MASTER_API_KEY=$(openssl rand -hex 32)
export AGENT_TOKEN=$(openssl rand -hex 32)      # must be at least 32 chars
export ADMIN_PASSWORD="$(openssl rand -base64 24)"

curl -O https://raw.githubusercontent.com/deziss/conman/main/docker-compose.quickstart.yml
docker compose -f docker-compose.quickstart.yml up -d
```

Open <http://localhost:5173> and sign in as `admin@example.com` with the
`ADMIN_PASSWORD` you exported. One host appears in the dashboard straight
away: the bundled agent registers itself over the private Compose network.

To take it apart again: `docker compose -f docker-compose.quickstart.yml down -v`.

No Docker anywhere? `docker-compose.containerd.yml` is the same pair for a host
whose only engine is containerd (`nerdctl compose -f docker-compose.containerd.yml
up -d`). See [docs/INSTALLATION.md](docs/INSTALLATION.md).

### From source

Use this if you want to edit the code, run an unreleased commit, or use the
optional split-backend layout.

```bash
git clone https://github.com/deziss/conman.git
cd conman

# The compose file attaches the server to an external network so a separately
# deployed "local stack" backend can reach it. Compose never creates external
# networks: `up` aborts saying the network is declared external but could not be
# found. Create it once per host.
docker network create local_stack_backend

# Conman has no insecure defaults — it will not boot without these.
export SECRET_KEY=$(openssl rand -hex 32)
export MASTER_API_KEY=$(openssl rand -hex 32)
export ADMIN_PASSWORD="$(openssl rand -base64 24)" # used only on first database creation
export AGENT_TOKEN=$(openssl rand -hex 32)
printf 'Store this initial admin password securely: %s\n' "$ADMIN_PASSWORD"

docker compose -f docker-compose.simple.yml up -d --build
```

Open **http://localhost:5173** and sign in with `admin@example.com` and the
`ADMIN_PASSWORD` you generated above.

Pre-built images are published on GHCR for every release —
`ghcr.io/deziss/conman-server` (unified dashboard + API) and
`ghcr.io/deziss/conman-agent`. To run them instead of building locally, point
the compose file's images at the registry:

```bash
export CONMAN_SERVER_IMAGE=ghcr.io/deziss/conman-server:latest
export CONMAN_AGENT_IMAGE=ghcr.io/deziss/conman-agent:latest
docker compose -f docker-compose.simple.yml pull --ignore-buildable
docker compose -f docker-compose.simple.yml up -d
```

> [!IMPORTANT]
> `ADMIN_PASSWORD` is required only when creating the first administrator; it is not reapplied on restart. Store it securely. Existing installations with an administrator do not need to set it. Keep `SECRET_KEY`, `MASTER_API_KEY`, `ADMIN_PASSWORD`, and `AGENT_TOKEN` out of version control.

### Adding another host

Install the agent on any machine you want to monitor and point it at the server:

```bash
# On the host you want to add
VER=$(curl -fsSL https://api.github.com/repos/deziss/conman/releases/latest | sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p')
curl -fsSLO "https://github.com/deziss/conman/releases/download/v${VER}/conman-agent_${VER}_amd64.deb"
sudo dpkg -i "conman-agent_${VER}_amd64.deb"   # rpm: conman-agent-${VER}-1.x86_64.rpm
sudo vi /etc/conman-agent/agent.env            # set CONMAN_SERVER_URL and CONMAN_SERVER_TOKEN
sudo systemctl enable --now conman-agent
```

`.deb`/`.rpm` files are attached from `v1.6.0` onward (tags up to `v1.5.0` shipped container images only) and are amd64 only; on arm64, or on a release with no packages attached, run the `ghcr.io/deziss/conman-agent` image instead. Full details in [Installation](docs/INSTALLATION.md#agent-installation).

`CONMAN_SERVER_TOKEN` must match the server's `AGENT_TOKEN` (at least 32 characters). Add the agent's advertised hostname/IP to `AGENT_SCRAPE_ALLOWLIST`. Use HTTPS for remote agents; the simple Compose setup opts into HTTP only for its private local network. The agent detects the container runtime by itself; set `RUNTIME_TYPE` only if you want to force one. It shows up in the dashboard within a few seconds.

Before putting an agent on a network you do not control, read [Agent security configuration](agent/README.md) — it covers the scrape listener's TLS/bind requirements, `AGENT_TRUSTED_ORIGINS` for WebSocket access, and the digest-pinned `CONMAN_TRIVY_IMAGE` needed for image scanning.

## Installing in production

<details>
<summary><strong>Linux packages (.deb / .rpm) with systemd</strong></summary>

```bash
# Debian / Ubuntu
VER=$(curl -fsSL https://api.github.com/repos/deziss/conman/releases/latest | sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p')
curl -fsSLO "https://github.com/deziss/conman/releases/download/v${VER}/conman-server_${VER}_amd64.deb"
sudo dpkg -i "conman-server_${VER}_amd64.deb"
sudo vi /etc/conman/server.env        # Installer generates SECRET_KEY/MASTER_API_KEY; set ADMIN_PASSWORD for a fresh DB and AGENT_TOKEN for agents
sudo systemctl enable --now conman-server

# RHEL / Fedora
curl -fsSLO "https://github.com/deziss/conman/releases/download/v${VER}/conman-server-${VER}-1.x86_64.rpm"
sudo rpm -i "conman-server-${VER}-1.x86_64.rpm"
sudo vi /etc/conman/server.env        # Installer generates SECRET_KEY/MASTER_API_KEY; set ADMIN_PASSWORD for a fresh DB and AGENT_TOKEN for agents
sudo systemctl enable --now conman-server
```

The postinstall script generates real random secrets into `/etc/conman/server.env` on a fresh install and never overwrites a file you have already customized.

Packages are amd64 only, and tags up to `v1.5.0` shipped container images without `.deb`/`.rpm` files — if the download 404s, use [`ghcr.io/deziss/conman-server`](https://ghcr.io/deziss/conman-server) or run `packaging/build-packages.sh` yourself.

</details>

<details>
<summary><strong>Windows</strong></summary>

Both the server and the agent run natively on Windows amd64. Neither needs a C toolchain or a container: the SQLite driver is pure Go, so one `CGO_ENABLED=0` build covers every platform.

```powershell
# Download the Windows archive from the latest release
$ver = (Invoke-RestMethod https://api.github.com/repos/deziss/conman/releases/latest).tag_name.TrimStart("v")
Invoke-WebRequest "https://github.com/deziss/conman/releases/download/v$ver/conman-$ver-windows-amd64.zip" -OutFile conman.zip
Expand-Archive conman.zip -DestinationPath C:\conman

$env:SECRET_KEY    = -join ((48..57)+(97..122) | Get-Random -Count 48)
$env:MASTER_API_KEY = -join ((48..57)+(97..122) | Get-Random -Count 40)
$env:ADMIN_PASSWORD = Read-Host "Admin password (16+ chars, 3 character classes)" -AsSecureString | ConvertFrom-SecureString -AsPlainText
$env:AGENT_TOKEN   = -join ((48..57)+(97..122) | Get-Random -Count 40)
C:\conman\conman-server.exe
```

State lives under `%ProgramData%\conman` and `%ProgramData%\conman-agent`. There is no native Windows service yet: register the executable with **Task Scheduler** (run whether user is logged on or not) or **NSSM** if you want service-manager integration and console-output capture.

The agent manages whatever engine is present — Docker Desktop, Podman, Kiri or containerd — and reaches it over the named pipe rather than a unix socket, so `RUNTIME_TYPE` usually needs nothing. Set it only to force one.

Two things genuinely do not work on Windows containerd, and the agent reports them as unsupported rather than approximating them: browsing/reading/writing files inside a container (needs `/proc` and `O_NOFOLLOW` directory handles), and POSIX signals beyond `KILL`/`TERM`/`INT`. Container CPU and network percentages are also absent, because those come from `/proc` and the cgroup metrics the Linux shim produces.

</details>

<details>
<summary><strong>PostgreSQL with horizontal scaling</strong></summary>

SQLite is fine for a handful of hosts. For larger fleets, run PostgreSQL and scale the backend behind Kong:

```bash
export AGENT_TOKEN="$(openssl rand -hex 32)"
export AGENT_SCRAPE_ALLOWLIST=conman-agent,agent-01.example.com,agent-02.example.com
export AGENT_ALLOW_INSECURE_HTTP=true # explicitly for the local agent on the private Compose network
export ADMIN_PASSWORD="$(openssl rand -base64 24)" # record this; used only when the database has no admin
export SECRET_KEY=$(openssl rand -hex 32)
export MASTER_API_KEY=$(openssl rand -hex 32)
export POSTGRES_PASSWORD=$(openssl rand -hex 32)
printf 'Store this initial admin password securely: %s\n' "$ADMIN_PASSWORD"

docker compose -f docker-compose.scaled.yml up -d --scale conman-backend=3
```

Kong load-balances across the replicas with active health checks. The HTTP
opt-in above is only for the local agent on the private Compose network; use
HTTPS scrape URLs for remote agents and keep `AGENT_SCRAPE_ALLOWLIST` limited
to their exact hostnames or CIDRs.

</details>

<details>
<summary><strong>Building packages from source</strong></summary>

Prerequisites: Go 1.24+, Node 22 (see `.nvmrc`), and [nfpm](https://nfpm.goreleaser.com/).

```bash
./packaging/build-packages.sh              # version comes from ./VERSION
VERSION=2.0.0 ./packaging/build-packages.sh
```

Output lands in `dist/`: `conman-server` (~12 MB) and `conman-agent` (~7 MB), each as `.deb` and `.rpm`.

</details>

## Container runtime support

The agent probes for a runtime socket at startup. Set `RUNTIME_TYPE` to pin one explicitly.

| Runtime | Default socket | Notes |
|---------|----------------|-------|
| Docker | `/var/run/docker.sock` | Full feature support |
| Podman | `/run/podman/podman.sock` | API and CLI modes, rootless supported |
| Kiri | `/run/kiri/docker.sock` (`\\.\pipe\kiri` on Windows) | Speaks the Docker Engine API, so it gets Docker's feature set. Labelled `kiri`, not `docker`, and Swarm is reported unsupported because Kiri has none |
| containerd | `/run/containerd/containerd.sock` | Native gRPC, namespace-aware. Auto-detection also probes `/run/k3s/containerd/containerd.sock` |

```bash
RUNTIME_TYPE=containerd
RUNTIME_SOCKET_PATH=/run/containerd/containerd.sock
CONTAINERD_NAMESPACES=k8s.io         # or a list, or * (default: every namespace)
K8S_CONTAINER_OPS=ops                # or observe: read-only for kubelet-owned containers
```

The agent needs `pid: host`, `CAP_SYS_PTRACE` and an unconfined AppArmor profile
when containerized; see [INSTALLATION.md](docs/INSTALLATION.md#containerd-agent-requirements)
and [SECURITY.md](docs/SECURITY.md#containerd-agent-is-node-root).

### No engine installed yet

On a bare-metal host with no container engine, the agent can install one —
`containerd` plus a small OCI runtime engine, both version-pinned and
SHA-256-verified, from an action that is **off by default**
(`CONMAN_CONTAINERD_BOOTSTRAP=true`).

Containerd's own tarball ships `containerd-shim-runc-v2`, which `exec`s an engine
binary it does not contain, so conman installs the engine too: [crun](https://github.com/containers/crun)
by default (3.65 MB, `CONMAN_OCI_ENGINE=auto`) or `runc` if you prefer. Roughly a
quarter of Docker Engine's disk footprint. An engine already on `PATH`, or a
`config.toml` that already names a runtime, means conman installs nothing and
overrides nothing — your choice wins.

Windows is the honest limit: **Linux containers need kernel primitives NT does not
have**, so every OCI engine is a Linux-only binary and no wrapper changes that.
The Windows path installs containerd for **Windows containers**, which still need
Pro/Enterprise (Home cannot), the `Containers` feature, build-matched base images,
and often a reboot conman will not perform. Linux containers on Windows require a
VM (WSL2/Hyper-V), which conman does not install.

Details, verification behaviour, footprint numbers and air-gapped notes:
[Installing containerd from conman](docs/containerd-bootstrap.md).

## MCP over HTTP (opt-in)

Conman can answer the [Model Context Protocol](https://modelcontextprotocol.io) at `POST /mcp`, so an
agent host can read your fleet with an API key. It is off by default.

- **What it offers.** Eleven tools: `list_hosts`, `get_host` (with system stats), `list_containers` (with
  current CPU and memory), `inspect_container` (environment values, credentials in
  addresses and values of options such as `--password` masked; a secret written another way, like `mysql -pSECRET`,
  stays visible), `get_container_logs` (last lines,
  marked as untrusted text), `list_images`, `list_stacks`, `list_alerts`. Three more change state and appear only
  when writes are switched on: `start_container`, `stop_container`, `restart_container`. There is no exec, no
  remove and no deploy.
- **How it checks access.** A tool call is sent through the same router with the caller's key, so the same
  permission, licence and per-user checks as the REST route apply. A user's role decides what a key can do. Without
  the Enterprise roles every key is an admin's: with writes on, any key may then stop containers.
- **Switch it on.** Set `MCP_ENABLED=true` on the backend. Set `MCP_ALLOW_WRITES=true` too only if agents may
  start, stop or restart containers. Without `MCP_ENABLED` there is no `/mcp` route at all.
- **Credentials.** Send a user API key as `Authorization: Bearer <key>` (or `X-API-Key: <key>`). The master key,
  a login token and a key in the URL are refused. A foreign `Origin` header gets `403`. A request body is limited
  to 1 MiB. The nginx and Kong configs shipped here route `/mcp` to the backend.

Connect with curl (replace the host and key):

```bash
curl -s https://conman.example.com/mcp \
  -H 'Authorization: Bearer cmk_your_key' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'MCP-Protocol-Version: 2025-06-18' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

In an MCP client, add a Streamable HTTP server with URL `https://conman.example.com/mcp` and the header
`Authorization: Bearer <key>`.

## Reports and history

The server keeps a time series of what each agent reports, so you can look back instead of only at the present.

- **Dashboard history (every edition).** A History panel on the dashboard, with a time-range picker, charts containers by state, images (count and size, total and unused), volumes, networks, disk (host usage, plus how Docker splits it between images, containers, volumes and build cache) and host CPU, memory, network and GPU.
- **Reports page (Pro and above).** Three tabs for the selected host and range:
  - **Images** — built, pulled, removed and pruned images, build-cache use and what was reclaimed, on-disk versus unique size, and unused or dangling images.
  - **Containers** — uptime now and over the window, restarts, current warnings (unhealthy, restarting, restart loop, non-zero exit, OOM-killed, memory or CPU at 90% or more), and avg/min/max CPU, memory, disk I/O, network and GPU, with a per-container drill-down chart.
  - **Volumes** — size, host path, growth over the window, and the containers that use each volume. Dashboard history charts only the totals across volumes.
- **Ranges.** 1h, 3h, 6h, 12h, 24h, 7d and 30d, or a custom from/to of up to 400 days. The range lives in the URL, so a view can be bookmarked.
- **CSV.** Each of the three reports exports to CSV.

Reports need the `reports` licence feature and the `reports:read` permission; dashboard history needs only the permission. Under Community the Reports page shows an upgrade prompt and `/reports/*` answers `403`.

**What each runtime can report.** Where an agent cannot collect something, the Reports page says "Not available on this runtime" instead of showing zeros.

- **Per-container series** (CPU, memory, network, disk I/O) need live container stats, so they come from Docker and Podman over its API socket. containerd and Podman in CLI mode have no per-container stats, so those hosts get inventory and host-level history only.
- **GPU** is NVIDIA only and read with `nvidia-smi`, which the agent must be able to run. In a container that means the NVIDIA Container Toolkit with `gpus: all` or a device reservation; the commented example in `docker-compose.agent.yml` shows both. Per-container attribution maps each GPU process to its container through the runtime's `top` call, which needs Docker or Podman over the socket and does **not** need `pid: host`. On the other runtimes you get host-level GPU only. Set `COLLECT_GPU=false` to turn it off.
- **Build cache and volume sizes** come from the runtime's `system df`, polled every `DISK_USAGE_INTERVAL` (default `5m`) because it is expensive. Docker and Podman over its socket support it; Podman in CLI mode and containerd do not (`SystemDiskUsage` is unsupported), and Podman has no BuildKit cache, so expect little or no build-cache data there.
Image builds are inferred, not reported by the runtime: an image that appears with no registry digest and that was not pulled or loaded is counted as built locally.

Agent-side settings (`INSPECT_INTERVAL`, `DISK_USAGE_INTERVAL`, `COLLECT_GPU`) are in the [Configuration reference](docs/CONFIGURATION.md#collection-settings).

## Time-series storage

History is stored by the server, not by the agents, in three tiers: raw samples, 5-minute rollups and 1-hour rollups. Ranges up to six hours read raw samples, up to seven days read the 5-minute tier, and longer ranges read the 1-hour tier.

| Backend | How to get it | Notes |
|---|---|---|
| **Main database** (default) | Nothing to set | SQLite or PostgreSQL, whichever `DATABASE_DRIVER` selects. Rollups and retention run in a Go job on the server. |
| **TimescaleDB** | Run PostgreSQL on a TimescaleDB image (the bundled Postgres compose files already use one) | Detected automatically. The time tables become hypertables. On the Timescale Licence build, compression (after one day) and retention policies are added as well. The Apache-only `-oss` image keeps the hypertables and falls back to the Go retention job, because those policies are not part of the Apache build. If the extension cannot load, for example on an existing Postgres volume that was not started with `shared_preload_libraries = 'timescaledb'`, the store logs it and runs on plain PostgreSQL. |
| **ClickHouse** (optional) | `METRICS_BACKEND=clickhouse` and `METRICS_DATABASE_DSN=clickhouse://USER:PASS@HOST:9000/DB` | Apache-2.0. Retention by `TTL`, rollups by materialized views. `docker compose -f docker-compose.simple.yml --profile clickhouse up -d` starts a pinned, low-memory instance for the DSN to point at. |

`METRICS_DATABASE_DSN` on the default backend points history at a separate PostgreSQL or TimescaleDB database instead of the main one. Retention is set per tier:

| Variable | Default |
|---|---|
| `METRICS_RETENTION_RAW` | `7d` |
| `METRICS_RETENTION_5M` | `90d` |
| `METRICS_RETENTION_1H` | `400d` |

Details, DSN formats and the licensing notes are in the [Configuration reference](docs/CONFIGURATION.md#metrics-storage-and-retention).

**No Redis is needed.** History lives in the database. Rollups and retention run inside it (ClickHouse `TTL` and materialized views) or in a Go job that takes a PostgreSQL advisory lock, so only one server replica does the work. Duplicate writes from scaled replicas are absorbed by unique keys (`ON CONFLICT DO NOTHING`, `ReplacingMergeTree` on ClickHouse), and the per-agent write ordering the history needs comes from in-process sharded queues. A cache or queue in front would add a stateful dependency without fixing anything these already cover.

## Moving stacks in and out

A stack is a directory: a Compose file plus whatever it builds or mounts. ConMan moves those directories in and out of a host without you SSH-ing in.

**Import — three sources, always previewed first.** From the Stacks page, **Import** takes a `.zip` archive, a folder already on the target host, or a git repository (any branch or tag, optionally a subdirectory of it). Submitting does not deploy. The first call stages the tree and returns a preview — every file and its size, the compose definitions it found and which one will be used, the services it declares, and warnings for anything ambiguous. You then confirm, and only that second call writes into managed storage. An import that names an existing stack is refused unless you choose to replace it, and replacing snapshots the stack you already have first.

**Export — two targets, environment excluded by default.** Any stack can be downloaded as a zip or pushed to a git remote. You choose what happens to its `.env`: ship the definitions only (the default), include a `.env.example` with the key names and empty values, or copy the real values — which asks for a second confirmation and lists the exact variables that would leave the host.

What this costs you in safety, and what it does not:

- Archive entries are checked before extraction. Path traversal, absolute paths, drive letters, symlink and special-file members are refused, not sanitised, and a 200:1 expansion ratio is rejected as the zip bomb it is. Trees are capped at 2 000 files, 8 MiB each and 64 MiB total.
- `.git` is never copied in or out. A clone is shallow and its repository metadata is deleted afterwards — an imported stack is a deployment, not a checkout. A push commits in a scratch clone, so the running stack never gains a `.git` even if the push fails.
- `.env` never travels unless you ask for it, in the archive or in the git push. Neither does anything the agent keeps for itself: `*.bak` and `*.tmp` snapshots (ConMan copies `.env` to `.env.bak` before each deploy, so a backup is yesterday's secrets), `.conman.spec.json` and `.conman.import.json`. Those stay out even if you choose to include the environment — copying a backup is never what that means.
- git credentials are accepted only on the request that needs them, are erased as soon as the clone finishes, and are never stored, returned, or written to a log.
- Only `.zip` archives are accepted (not `tar` or `tar.gz`). Transfers go through go-git rather than a `git` you have to install, except for `file://` — a repository on the agent's own host — where the agent's image ships the `git` binary because that transport shells out to it. Either way, a `file://` repository you are cloning *or* pushing to must sit inside an allow-listed import root; see `CONMAN_IMPORT_ROOTS` in [Configuration](docs/CONFIGURATION.md#stack-import-and-export).
- Pushing a stack whose files already match the remote is a success, not an error: it reports `unchanged` and the UI says the repo is up to date. Pushing to a branch that does not exist on the remote creates it.

Import and export are part of the licensed `stacks` feature (Pro and above).

## Editions

Conman is free and open source under the AGPL-3.0. Some features are gated behind a license key sold through [Licencia](https://licencia.deziss.com).

| | Community | Pro | Enterprise |
|---|:---:|:---:|:---:|
| Hosts | 1 | 10 | Unlimited |
| Containers, images, networks, volumes | ✅ | ✅ | ✅ |
| Logs, terminal, file browser | ✅ | ✅ | ✅ |
| Dashboard history (containers, images, volumes, networks, disk, host) | ✅ | ✅ | ✅ |
| Alert rules and webhook channels | ✅ | ✅ | ✅ |
| Trivy vulnerability scanning | ✅ | ✅ | ✅ |
| Com0 delivery (WhatsApp, SMS, Email, Push, ...) | ✅ | ✅ | ✅ |
| Compose stacks | — | ✅ | ✅ |
| Volume size reporting (SIZE column) | — | ✅ | ✅ |
| Reports page (images, containers, volumes, CSV export) | — | ✅ | ✅ |
| Container file downloads | — | ✅ | ✅ |
| Live resource tuning | — | ✅ | ✅ |
| Image update checking | — | ✅ | ✅ |
| Multi-host fleet (2+ hosts) | — | ✅ | ✅ |
| Self-service API keys | — | ✅ | ✅ |
| Multi-role RBAC | — | — | ✅ |
| Audit log | — | — | ✅ |
| Runs with no network at all | ✅ | ✅ | ✅ |

Without a license key, Conman runs in Community mode: a single host, and the admin role has full access.

Every row above is a limit ConMan actually enforces. The last one is ✅ for all three editions because it is a property of the software, not an entitlement: nothing in the server requires the internet, and `docker run --network none` works today (see [Security](docs/SECURITY.md#egress-exactly-what-talks-to-what)). The reserved entitlement code `air_gapped` gates no route, so no edition is sold as "offline-capable" — offline capability is not a paid feature.

SSO is not implemented yet, so it is deliberately absent from the table, and so is `health_recovery` (no auto-heal evaluator). Both are reserved entitlement codes that enforce nothing today, so no plan sells them. The host count is enforced; the user and Com0 message allowances on the published plans are billing metadata the dashboard shows, not hard walls.

**Why the free tier is one host.** It is the honest reading of what the product is for: a single machine never needed ConMan, so multi-host *is* the product, and giving it away removes the only reason to ever pay. What Community does give you is the entire day-to-day surface on that host — logs, exec terminal, file browsing and uploads, images, networks, volumes, alert rules, webhook and Com0 delivery, and Trivy scanning — with no account, no phone-home, and no time limit. It is a permanent single-host install, not a trial. If that trade is wrong for you, the gate is one constant away: `DefaultMaxHosts` in `backend/internal/models/license.go` plus the `community` plan in Licencia. Both must move together, since a published plan overrides the built-in default.

### Licensing, in plain terms

Licence checks run server-side; the dashboard never sees `LICENCIA_API_KEY`. Set `LICENCIA_URL` and `LICENCIA_API_KEY` (see [Configuration Reference](docs/CONFIGURATION.md#licensing-and-entitlements-licencia)) and activate a key from **Settings → License**.

- **A Licencia outage does not cost you features.** Unreachable, `503`, `5xx` and `429` are retried and then frozen for a grace window sized by what Licencia publishes for your licence. Only an actual verdict - revoked, expired, not found - changes your tier.
- **Responses are authenticated.** Every answer carries an Ed25519 signature over the body, verified against the signing keys Licencia publishes for its tenant. ConMan never acts on an unsigned `{"valid":true}`.
- **"Out of seats" is not "your licence is broken".** If a seat is held by an old install, the license panel offers **Reclaim seat** rather than quietly downgrading you.
- **Offline installs run on a verified lease**, not on the mere presence of a key. A key that has never been validated grants nothing.

### Notifications

Alert channels deliver through a plain webhook or through [Com0](https://com0.deziss.com), which fronts SMS, WhatsApp, Email, RCS, Voice, Push, Telegram, LINE, X DM, Discord DM, Slack DM, Instagram and Messenger. Sends are idempotent, so a restart cannot double-message your on-call. Com0 has no message-status API, so ConMan records the send outcome per channel and, if you register a delivery webhook (`COM0_WEBHOOK_SECRET`), stores the signed delivery callbacks too - which is what lets the UI tell you an alert bounced instead of leaving you guessing. See [Configuration Reference](docs/CONFIGURATION.md#notifications-com0).

## Architecture

```
                         +-------------------+
                         |   Web Dashboard   |
                         |   (React 19 SPA)  |
                         +---------+---------+
                                   |
                         +---------v---------+
                         |   Conman Server   |
                         |   (Go REST + WS)  |
                         | SQLite / Postgres |
                         +----+----+----+----+
                              |    |    |
              +---------------+    |    +----------------+
              |                    |                     |
     +--------v--------+  +--------v-------+  +----------v--------+
     | Agent (Docker)  |  | Agent (Podman) |  | Agent (containerd)|
     |     Host A      |  |     Host B     |  |      Host C       |
     +-----------------+  +----------------+  +-------------------+
```

**Server** (`backend/`) — Go REST API and WebSocket server built on Chi, GORM, and Casbin, with Prometheus instrumentation and a built-in alert evaluator. Runs on SQLite or PostgreSQL.

**Agent** (`agent/`) — a ~18 MB Go binary on each monitored host. Collects container, image, network, and volume inventory plus per-container metrics, and pushes reports to the server. Buffers and retries with exponential backoff when the server is unreachable.

**Frontend** (`frontend/`) — React 19 SPA with TanStack Query, Tailwind CSS v4, Recharts, and xterm.js.

<details>
<summary><strong>Repository layout</strong></summary>

```
conman/
  backend/                 # Go server
    cmd/server/            # entry point
    internal/
      api/                 # HTTP handlers
      alerts/              # alert evaluator and notifiers
      authz/               # Casbin RBAC
      config/              # Viper configuration
      license/             # tier and feature gating
      tsdb/                # time-series history store (SQL, ClickHouse)
      middleware/          # auth, agent PSK, license gates
      models/              # GORM models
      observability/       # Prometheus instrumentation
      service/             # runtime client, stats collector, compose
    pkg/protocol/          # shared agent<->server types
  agent/                   # Go agent
    cmd/agent/
    internal/
      agent/               # core loop, pusher, buffer, local API
      runtime/             # ContainerRuntime interface + Docker/Podman/containerd
      stack/               # stack storage, import/export engine, go-git clone & push
      log/ retry/
  frontend/                # React 19 + TypeScript SPA
    src/pages/ components/ services/ contexts/
  packaging/               # nfpm definitions, systemd units, build script
  docs/                    # installation, configuration, API reference
```

</details>

## Development

```bash
# Backend
cd backend && go vet ./... && go build ./... && go test ./...

# Agent
cd agent && go vet ./... && go build ./... && go test ./...

# Frontend
cd frontend && npm install --legacy-peer-deps
npm run dev                      # dev server on :5173
npx tsc -b && npx vitest run     # typecheck + unit tests
```

> [!NOTE]
> Use `tsc -b`, not `tsc --noEmit`. The root `tsconfig.json` is solution-style (`"files": []` plus `references`), and `--noEmit` does not follow project references — it type-checks nothing and always exits 0. CI and `npm run build` both use `tsc -b`.

CI (`.github/workflows/ci.yml`) runs the backend, agent, frontend, and release-tooling checks on every push and pull request to `main`. Pushing a `v*` tag additionally publishes the `conman-server` and `conman-agent` images to GHCR, builds the `.deb`/`.rpm` packages, and cuts the GitHub Release (`.github/workflows/release.yml`) — its notes come from that version's `CHANGELOG.md` section, so writing the entry is part of cutting a release. There is no manual step: if the entry is missing, the release fails rather than shipping placeholder notes.

## Documentation

- [Installation guide](docs/INSTALLATION.md) — per-runtime setup, systemd, reverse proxies
- [Configuration reference](docs/CONFIGURATION.md) — every environment variable
- [Installing containerd from conman](docs/containerd-bootstrap.md) — the opt-in engine bootstrap: what it downloads and verifies, and what Windows can and cannot run
- [Agent security configuration](agent/README.md) — agent listener TLS, transport pinning, trusted origins, pinned scanner image
- [API reference](docs/API.md) — REST endpoints, auth, and agent protocol
- [API keys and CI/CD](docs/API_KEYS.md) — creating `X-API-Key` credentials and using them in pipelines
- [Agent architecture](agents.md) — collection loop and runtime interface
- [Theming](docs/THEME_STYLING.md) — design tokens and dark mode
- [Changelog](CHANGELOG.md)

## Contributing

Issues and pull requests are welcome. Please run `go vet`, `go test`, `npx tsc -b`, and `npx vitest run` before opening a PR — CI runs the same checks.

## License

Conman is licensed under the **GNU Affero General Public License v3.0 or later**. See [LICENSE](LICENSE).

The AGPL's network clause applies: if you run a modified Conman and let others use it over a network, you must offer them the source of your modified version.
