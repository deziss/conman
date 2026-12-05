# Installation Guide

## System Requirements

| Component | Minimum | Recommended |
|-----------|---------|-------------|
| **Server** | 1 CPU, 512 MB RAM | 2 CPU, 2 GB RAM |
| **Agent** | 0.1 CPU, 64 MB RAM | 0.5 CPU, 128 MB RAM |
| **OS** | Linux amd64 or arm64 (kernel 4.18+) | Ubuntu 22.04+, RHEL 9+, Debian 12+ |
| **Go** (build only) | 1.24+ | 1.24+ |
| **Node** (build only) | 22 (LTS) | 22 (LTS) |

The `.deb`/`.rpm` packages below are built for **amd64 only**. On arm64 hosts
(Raspberry Pi, Apple Silicon VMs, most ARM VPSes) install the container image
instead — `ghcr.io/deziss/conman-server` and `ghcr.io/deziss/conman-agent` are
built for `linux/amd64` and `linux/arm64` by the release workflow, starting with
the first release tagged after `v1.5.0`. Releases up to `v1.5.0` published
`amd64` only; check what a tag actually
contains with:

```bash
docker buildx imagetools inspect ghcr.io/deziss/conman-server:latest | grep -i architecture
```

## Server Installation

### Using .deb Package (Debian, Ubuntu)

Fetch the newest published package instead of copying a version number out of
these docs — hardcoded examples drift behind every release, and a stale filename
is a 404 you have to debug:

```bash
VER=$(curl -fsSL https://api.github.com/repos/deziss/conman/releases/latest | sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p')
curl -fsSLO "https://github.com/deziss/conman/releases/download/v${VER}/conman-server_${VER}_amd64.deb"
sudo dpkg -i "conman-server_${VER}_amd64.deb"
```

> **Availability.** Releases up to and including `v1.5.0` attached no
> `.deb`/`.rpm` files at all — the release workflow only built container
> images. The packaging job was added after `v1.5.0`, so the first release that
> carries packages is the next one tagged. If `curl` returns 404, either use the
> container image or
> build the package locally with [`packaging/build-packages.sh`](../packaging/build-packages.sh).
> Packages are **amd64 only** (see the architecture note above).

This installs:
- `/usr/bin/conman-server` -- server binary
- `/usr/share/conman/static/` -- web dashboard files
- `/etc/conman/server.env` -- configuration (edit this)
- `/etc/conman/authz/model.conf` -- RBAC policy
- `/usr/lib/systemd/system/conman-server.service` -- systemd unit
- `/var/lib/conman/` -- database and data directory
- `/var/log/conman/` -- log directory

A `conman` system user is created automatically.

### Using .rpm Package (RHEL, Fedora, CentOS)

Same `VER` lookup as above, then:

```bash
curl -fsSLO "https://github.com/deziss/conman/releases/download/v${VER}/conman-server-${VER}-1.x86_64.rpm"
sudo rpm -i "conman-server-${VER}-1.x86_64.rpm"
```

Same file layout as the .deb package.

### Post-Install Configuration

Edit the configuration file:

```bash
sudo vi /etc/conman/server.env
```

**Required changes for production:**

```bash
# Generate a random secret key
SECRET_KEY=$(openssl rand -hex 32)

# Generate a random master API key (X-Master-Key)
MASTER_API_KEY=$(openssl rand -hex 32)

# Agent pre-shared key; at least 32 characters, agents use it as CONMAN_SERVER_TOKEN
AGENT_TOKEN=$(openssl rand -hex 32)

# Hostnames/IPs the server may scrape, e.g. agent-01.example.com
AGENT_SCRAPE_ALLOWLIST=agent-01.example.com

# Initial administrator password: only used when the database has no admin.
# At least 16 characters from at least 3 character classes.
ADMIN_PASSWORD=your-strong-password
```

The server refuses to start when `SECRET_KEY` or `MASTER_API_KEY` is empty or a
known placeholder, so set them before the first `systemctl start`. On a fresh
install the package postinstall script fills both in for you. `ADMIN_PASSWORD` is
never reapplied to an existing administrator — changing a password is an
authenticated operation in the dashboard, not a restart.

**Optional: Use PostgreSQL instead of SQLite:**

```bash
DATABASE_DRIVER=postgres
DATABASE_DSN=host=localhost port=5432 user=conman password=secret dbname=conman sslmode=disable
```

### Start the Server

```bash
sudo systemctl start conman-server
sudo systemctl enable conman-server    # auto-start on boot

# Check status
sudo systemctl status conman-server

# View logs
sudo journalctl -u conman-server -f
```

Dashboard: http://your-server:5173

### Firewall

Open port 5173 (or your configured `PORT`):

```bash
# UFW (Ubuntu)
sudo ufw allow 5173/tcp

# firewalld (RHEL/Fedora)
sudo firewall-cmd --permanent --add-port=5173/tcp
sudo firewall-cmd --reload
```

---

## Agent Installation

### Using .deb Package

Using the same `VER` lookup as the [server section](#using-deb-package-debian-ubuntu):

```bash
curl -fsSLO "https://github.com/deziss/conman/releases/download/v${VER}/conman-agent_${VER}_amd64.deb"
sudo dpkg -i "conman-agent_${VER}_amd64.deb"
```

This installs:
- `/usr/bin/conman-agent` -- agent binary
- `/etc/conman-agent/agent.env` -- configuration (edit this)
- `/usr/lib/systemd/system/conman-agent.service` -- systemd unit
- `/var/lib/conman-agent/` -- persistent agent ID and report buffer

### Using .rpm Package

```bash
curl -fsSLO "https://github.com/deziss/conman/releases/download/v${VER}/conman-agent-${VER}-1.x86_64.rpm"
sudo rpm -i "conman-agent-${VER}-1.x86_64.rpm"
```

### Post-Install Configuration

```bash
sudo vi /etc/conman-agent/agent.env
```

**Required changes:**

```bash
# Point to your conman server
CONMAN_SERVER_URL=https://your-server:5173

# Must match the server's AGENT_TOKEN (at least 32 characters)
CONMAN_SERVER_TOKEN=your-agent-token
```

Use `https://` unless the server is reachable only over loopback or a private
network you control. The agent refuses a plain-HTTP `CONMAN_SERVER_URL` for
non-loopback hosts unless you set `CONMAN_ALLOW_INSECURE_TRANSPORT=true`, and
even then only when every resolved address is private. See
[Agent security configuration](../agent/README.md) for the scrape listener's
TLS/bind rules and `AGENT_TRUSTED_ORIGINS`.

### Start the Agent

```bash
sudo systemctl start conman-agent
sudo systemctl enable conman-agent

# Check status
sudo systemctl status conman-agent

# View logs
sudo journalctl -u conman-agent -f
```

The agent auto-detects the container runtime. Check the log output:

```
Auto-detected container runtime: docker at unix:///var/run/docker.sock
Successfully registered with server
```

---

## Runtime-Specific Setup

### Docker

Docker is the default runtime. Ensure the Docker socket is accessible:

```bash
# Verify Docker is running
docker info

# The agent needs access to /var/run/docker.sock
# The agent runs as root by default (systemd), so this works automatically
```

### Podman

```bash
sudo vi /etc/conman-agent/agent.env
```

```bash
# For rootful Podman
RUNTIME_TYPE=podman
RUNTIME_SOCKET_PATH=/run/podman/podman.sock

# For rootless Podman
RUNTIME_TYPE=podman
RUNTIME_SOCKET_PATH=/run/user/1000/podman/podman.sock
RUNTIME_USE_CLI=true
```

Enable the Podman socket (for API mode):

```bash
# Rootful
sudo systemctl enable --now podman.socket

# Rootless (run as your user)
systemctl --user enable --now podman.socket
```

### containerd

No Docker or Podman required. Just containerd:

```bash
sudo vi /etc/conman-agent/agent.env
```

```bash
RUNTIME_TYPE=containerd
RUNTIME_SOCKET_PATH=/run/containerd/containerd.sock

# Optional: specify namespace (default: "default")
# Kubernetes uses "k8s.io"
CONTAINERD_NAMESPACE=default
```

Ensure containerd is running:

```bash
sudo systemctl status containerd
```

**Note:** containerd has some limitations compared to Docker:
- Networks: containerd uses CNI plugins, not built-in networking. Network listing returns empty.
- Volumes: Mapped to snapshotter info. Limited volume management.
- Compose: Requires `nerdctl` in PATH for stack operations.
- Interactive exec/log streaming: Not yet supported via the runtime interface.

---

## Docker Compose Installation

### Development (Single Node)

```bash
git clone https://github.com/deziss/conman.git
cd conman

# docker-compose.simple.yml attaches the server to an external network; Compose
# does not create external networks, and `up` aborts saying the network is
# declared external but could not be found. Create it once per host.
docker network create local_stack_backend

export SECRET_KEY=$(openssl rand -hex 32)
export MASTER_API_KEY=$(openssl rand -hex 32)
export AGENT_TOKEN=$(openssl rand -hex 32)
export ADMIN_PASSWORD="$(openssl rand -base64 24)"  # only used to create the first admin

docker compose -f docker-compose.simple.yml up -d
```

Dashboard: http://localhost:5173 -- Login: `admin@example.com` and the
`ADMIN_PASSWORD` you set above. There is no default password; the server exits if
a new database has no administrator to bootstrap.

#### Using published images (no build)

Release images are published to GHCR: `ghcr.io/deziss/conman-server` (unified
dashboard + API, built from `Dockerfile.unified`) and
`ghcr.io/deziss/conman-agent` (built from `agent/Dockerfile`), tagged with the
release version and `latest`. The simple compose file builds from source by
default; export the image variables to use the published images instead:

```bash
export CONMAN_SERVER_IMAGE=ghcr.io/deziss/conman-server:latest
export CONMAN_AGENT_IMAGE=ghcr.io/deziss/conman-agent:latest
docker compose -f docker-compose.simple.yml pull --ignore-buildable
docker compose -f docker-compose.simple.yml up -d
```

### Production (Scaled with PostgreSQL)

```bash
export SECRET_KEY=$(openssl rand -hex 32)
export MASTER_API_KEY=$(openssl rand -hex 32)
export AGENT_TOKEN=$(openssl rand -hex 32)
export POSTGRES_PASSWORD=$(openssl rand -hex 32)   # now required, no default
export AGENT_SCRAPE_ALLOWLIST=conman-agent,agent-01.example.com
export AGENT_ALLOW_INSECURE_HTTP=true   # true only for private-network HTTP agents
export ADMIN_PASSWORD="$(openssl rand -base64 24)"  # only used when the DB has no admin

docker compose -f docker-compose.scaled.yml up -d

# Scale to 3 backend instances behind Kong
docker compose -f docker-compose.scaled.yml up -d --scale conman-backend=3
```

- Dashboard: http://localhost:8080 (via Kong)
- Kong's admin API (port 8001) is intentionally **not** published — it has no
  authentication in this setup. Reach it inside the container when needed:
  `docker compose -f docker-compose.scaled.yml exec kong curl -s localhost:8001/status`

---

## Building From Source

### Prerequisites

- Go 1.24+
- Node.js 20+
- nfpm (`go install github.com/goreleaser/nfpm/v2/cmd/nfpm@latest`)

### Build Packages

```bash
# Build all .deb and .rpm packages
./packaging/build-packages.sh

# Custom version
VERSION=2.0.0 ./packaging/build-packages.sh
```

### Build Binaries Only

```bash
# Server (requires CGO for SQLite)
cd backend && CGO_ENABLED=1 go build -o conman-server ./cmd/server

# Agent (static binary, no CGO)
cd agent && CGO_ENABLED=0 go build -o conman-agent ./cmd/agent
```

---

## Uninstallation

```bash
# Stop services first
sudo systemctl stop conman-server conman-agent

# Debian/Ubuntu
sudo dpkg -r conman-server
sudo dpkg -r conman-agent

# RHEL/Fedora
sudo rpm -e conman-server
sudo rpm -e conman-agent

# Data is preserved in /var/lib/conman/ and /var/lib/conman-agent/
# Remove manually if no longer needed:
sudo rm -rf /var/lib/conman /var/lib/conman-agent /etc/conman /etc/conman-agent
```

---

## Troubleshooting

### Server won't start

```bash
# Check logs
sudo journalctl -u conman-server -n 50 --no-pager

# Common issues:
# - Port already in use: change PORT in /etc/conman/server.env
# - Database permission denied: check /var/lib/conman/ ownership
# - Missing STATIC_DIR: ensure /usr/share/conman/static/ exists
```

### Agent can't connect to server

```bash
# Check agent logs
sudo journalctl -u conman-agent -n 50 --no-pager

# Common issues:
# - Wrong CONMAN_SERVER_URL: verify server is reachable
# - Token mismatch: CONMAN_SERVER_TOKEN must match server's AGENT_TOKEN
# - Firewall: ensure port 5173 is open between agent and server
```

### Agent can't access container runtime

```bash
# Check runtime detection
sudo journalctl -u conman-agent | grep "Auto-detected"

# Docker: ensure socket exists
ls -la /var/run/docker.sock

# Podman: ensure socket is enabled
sudo systemctl status podman.socket

# containerd: ensure service is running
sudo systemctl status containerd
```

### Stack list is fine but its config will not open

A stack appears with containers, status and logs, yet opening its Compose file
answers:

```
Stack "grafana" lives in /home/ops/grafana on the Docker host, which this agent
cannot read. Mount that directory into the agent container to edit this stack's
files.
```

The agent found the stack through the engine's Compose labels but the directory
is outside its filesystem view — normal for a containerised agent whose project
lives on the host. Bind-mount it into the agent at the **same path** the message
prints, or run the packaged (systemd) agent which shares the host filesystem.
Details, Compose examples and the read-only variant:
[Which Stacks Have Editable Files](CONFIGURATION.md#which-stacks-have-editable-files).
