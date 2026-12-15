# Setup

Everything `setup-windows.ps1` does, plus the manual equivalent so you can
follow along or do it by hand.

**No administrator rights are required.** `wsl --install -d Ubuntu` works
unelevated on Windows 11, and the containerd stack lives inside the distro where
the default user is already root.

## 0. Prerequisites check

```powershell
wsl --version          # need WSL 2.x/3.x with systemd support
wsl --list --verbose   # note whether Ubuntu exists and its VERSION (must be 2)
```

WSL 1 cannot run this: it has no VM, no systemd, and containerd needs both.

## 1. Install a WSL2 Ubuntu distro

```powershell
wsl --install -d Ubuntu --no-launch
```

`--no-launch` matters — it installs without opening a console you then have to
close. Skip this step if `wsl --list` already shows Ubuntu.

Verify:

```powershell
wsl -d Ubuntu -- bash -c 'source /etc/os-release; echo $PRETTY_VERSION; systemctl is-system-running'
# e.g. 26.04.1 LTS   running
```

`systemctl is-system-running` must not say `offline`; if it does, systemd is not
enabled — add `[boot]` / `systemd=true` to `/etc/wsl.conf`, then
`wsl --shutdown` and reopen.

## 2. Install the container runtime stack

Use **`nerdctl-full`**, not the slim `nerdctl` tarball. The slim package is only
the CLI; conman's containerd path needs the daemon, CNI plugins (bridge
networking), and BuildKit (to build the agent image).

Versions actually installed and verified working here:

| Component | Version | Installed by |
|---|---|---|
| containerd | v2.4.3 | `nerdctl-full-2.4.3-linux-amd64.tar.gz` |
| nerdctl | 2.4.3 | same tarball |
| BuildKit | v0.35.1 | same tarball |
| CNI plugins | 20 plugins | same tarball → `/usr/local/libexec/cni` |
| runc | 1.6.0 | same tarball |
| compose plugin | 2.4.3 | same tarball |

```bash
# inside:  wsl -d Ubuntu -u root
VERSION=2.4.3
T=nerdctl-full-$VERSION-linux-amd64.tar.gz
curl -fL --retry 3 -o /tmp/$T \
  https://github.com/containerd/nerdctl/releases/download/v$VERSION/$T
curl -fsSL -o /tmp/SHA256SUMS \
  https://github.com/containerd/nerdctl/releases/download/v$VERSION/SHA256SUMS

# Verify BEFORE extracting. This runs as root; extracting an unverified archive
# from the internet into /usr/local is how you get a rootkit.
( cd /tmp && grep "$T" SHA256SUMS | sha256sum --check )

tar -C /usr/local -xzf /tmp/$T
```

> Pin the version. The conman containerd-bootstrap feature pins the same
> 2.4.3 line for the same reason: an unpinned download is not auditable.

### Missing host packages

Ubuntu in WSL ships without these, and nerdctl bridge networking fails without
them:

```bash
apt-get update && apt-get install -y iptables iproute2 uidmap
```

Symptom if you skip it:
`failed to load networking flags: exec: "iptables": executable file not found in $PATH`

### CNI plugin directory

The tarball installs plugins to `/usr/local/libexec/cni`, but CNI looks in
`/opt/cni/bin`:

```bash
ln -sfn /usr/local/libexec/cni /opt/cni/bin
```

`/etc/cni/net.d` starts empty by design — conflists appear when a network is
created.

### Systemd units

```bash
systemctl daemon-reload
systemctl enable --now containerd
```

BuildKit has no unit in the tarball:

```bash
cat >/etc/systemd/system/buildkit.service <<'UNIT'
[Unit]
Description=BuildKit
After=network.target

[Service]
ExecStart=/usr/local/bin/buildkitd

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable --now buildkit
```

### The exec-FIFO directory (containerd does not create it)

`/run` is a **fresh tmpfs on every VM start**, and containerd never makes
`/run/containerd/fifo`. The agent opens exec FIFOs by that path, so without it
`runc` fails with `open /run/containerd/fifo: no such file or directory`.

Make it durable rather than re-creating it by hand every boot:

```bash
mkdir -p /etc/systemd/system/containerd.service.d
cat >/etc/systemd/system/containerd.service.d/fifo-dir.conf <<'DROPIN'
[Service]
# containerd's own unit creates no FIFO directory; the conman agent (and
# anything else that opens exec FIFOs by host path) needs one to exist.
ExecStartPost=/bin/sh -c 'mkdir -p /run/containerd/fifo; chmod 700 /run/containerd/fifo'
DROPIN
systemctl daemon-reload
```

Verified with 40 s of `inotifywait` that nothing else deletes the directory — it
only disappears when the VM restarts and tmpfs is rebuilt.

## 3. Verify the engine

```bash
containerd --version | head -1     # v2.4.3
nerdctl --version                  # 2.4.3
buildctl --version                 # v0.35.1
nerdctl compose version            # 2.4.3
systemctl is-active containerd buildkit
```

## 4. Create the deploy directory

```bash
mkdir -p /opt/conman-dev
mkdir -p /run/containerd/fifo
mkdir -p /var/lib/conman-agent/logs /var/lib/conman-agent/bin /var/lib/conman
mkdir -p /var/lib/nerdctl /etc/cni/net.d
```

## 5. Secrets file

`/opt/conman-dev/.env` — generated once, reused by every start:

```bash
cd /opt/conman-dev
[ -f .env ] || cat > .env <<EOF
SECRET_KEY=$(openssl rand -hex 32)
MASTER_API_KEY=$(openssl rand -hex 32)
AGENT_TOKEN=$(openssl rand -hex 32)
ADMIN_PASSWORD=$(openssl rand -base64 24 | tr -d '/+=' | cut -c1-20)
ADMIN_EMAIL=admin@example.com
CONMAN_PORT=5173
EOF
chmod 600 .env
```

`ADMIN_PASSWORD` must be ≥16 characters using ≥3 character classes, or the
server refuses to bootstrap an admin. Note it is **bootstrap-only** — changing it
later does not change an existing admin's password
([OPERATIONS.md](OPERATIONS.md#changing-the-admin-password)).

## 6. Start the stack

From Windows:

```powershell
C:\anshu\learn\conman\docs\windows-containerd\scripts\start-conman.ps1
```

It syncs `docker-compose.containerd.yml`, builds the agent image if the resolver
fix is not published yet, runs `compose up -d`, and then **polls
`/api/v1/health` until it returns 200** — because "containers are running" and
"the dashboard works" are different claims.

## 7. Keep it up (recommended)

```powershell
.\keep-conman.ps1 -Action Register
```

Installs to `%LOCALAPPDATA%\conman`, writes a per-user Startup launcher (no
admin needed), and starts a watchdog that:

- holds one WSL process attached so the VM is not reaped, and
- re-runs the starter when the dashboard stops answering.

Self-heal was verified by stopping both containers while `restart:
unless-stopped` keeps them down: recovered unattended in ~38 s, logged to
`%LOCALAPPDATA%\conman\watchdog.log`.

## 8. Verify in a browser

<http://localhost:5173> — sign in, then check:

| Page | Should show |
|---|---|
| Dashboard | host card **Active**, CPU/Memory/Disk values, 2 running |
| Containers | both containers with live CPU %, memory, net & disk I/O |
| Hosts | agent **healthy**, heartbeat a few seconds old |
| Container → Shell | interactive terminal (`/app #` prompt) |
| Container → Files | container filesystem listing |

`troubleshoot.ps1` prints the same checks as text.

## Note on Windows containerd

`C:\Program Files\containerd` on this machine cannot host conman: the published
images are Linux-only. Related findings, all verified against primary sources:

- `linux/amd64` in Windows containerd's `platforms` list is cosmetic — it comes
  from the `windows-lcow` differ self-registering, and that differ does not
  implement `Compare`, so Linux layers cannot be built on Windows.
- containerd's Windows named pipe is created with the OS default ACL and
  **there is no config key to change it** (unlike BuildKit's `--group`), which is
  why a non-admin `ctr` gets *Access is denied*.
- MCR publishes no base image for Windows build 26200/26300; `ltsc2025` (26100)
  is the newest.

If you want Windows-container builds, that is a separate project: BuildKit is
experimental and containerd-worker-only on Windows.
