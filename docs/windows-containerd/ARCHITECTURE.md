# Architecture

How the pieces fit, and *why* each mount and flag in
[`docker-compose.containerd.yml`](../../docker-compose.containerd.yml) exists.
The compose file itself carries the authoritative comments; this document adds
the Windows/WSL layer around it.

## Topology

```
Windows 11
│   browser ──► http://localhost:5173
│               │  WSL2 localhost forwarding (automatic, no `networkingMode`
│               │  config needed; the listen socket is created inside WSL and
│               │  mirrored on the Windows loopback)
│   PowerShell scripts (this folder)
│               │  wsl.exe -d Ubuntu -u root -- ...
▼
WSL2 Ubuntu  (systemd enabled, default user root)
├── containerd 2.4.3 (systemd unit + fifo-dir drop-in)
│     ├── conman-server              published image
│     └── conman-containerd-agent    locally built (resolver fix)
├── buildkitd (systemd unit)         used only to build the agent image
├── nerdctl + compose plugin         the "docker" this file is run with
└── CNI plugins (/usr/local/libexec/cni, symlinked as /opt/cni/bin)
```

Both conman containers talk to each other over the compose network `cm-net`
(nerdctl creates a CNI bridge for it). Windows sees only port 5173.

## The rule that shapes the whole agent config

**containerd reports container log/exec streams as *host filesystem paths*,
not as API calls.** Docker hides this behind its daemon; containerd hands the
raw path (e.g. `/run/containerd/fifo/...` or a `binary://` log-driver path) to
whoever asks. Since the agent asks from *inside a container*, every path
containerd mentions must resolve identically on the host and inside the agent —
hence **bind mounts at identical absolute paths, never named volumes**. A named
volume would relocate the same bytes under
`/var/lib/nerdctl/<hash>/volumes/.../_data`; the path containerd gave would not
exist in the agent, and logs/exec would fail with an error that names nothing
useful.

| Mount | Why it is there |
|---|---|
| `/run/containerd/containerd.sock` | the gRPC API the agent watches (its "Docker socket") |
| `/run/containerd/fifo` | where containerd creates exec FIFOs; the agent opens them **by that same path**. `/run` is a fresh tmpfs each VM start and containerd does not mkdir it — hence the `ExecStartPost` systemd drop-in (see [SETUP.md](SETUP.md#the-exec-fifo-directory-containerd-does-not-create-it)) |
| `/var/lib/conman-agent` | conman's `binary://` log driver writes logs under `logs/`; the containerized agent copies **its own binary** into `bin/` and *containerd executes that host copy* as the log driver (that env var `CONMAN_AGENT_HOST_BIN_DIR` is also what marks the agent as "running in a container") |
| `/var/lib/conman` | agent state dir, same paths a systemd-installed agent would use |
| `/var/lib/nerdctl` | nerdctl's on-disk volume layout — the agent reads it to list volumes; writes flow from volume ops |
| `/etc/cni/net.d` | network list comes from conflists here; creating/removing networks writes them |

Plus three privileges, each for a concrete mechanism:

- `pid: host` — container→process attribution needs the host PID namespace.
- `CAP_SYS_PTRACE` — reading other processes' `/proc/<pid>/root` and task info.
- `apparmor:unconfined` — the stock profile denies exactly those
  `/proc/<pid>/root` reads the Files tab depends on.

The trade-offs these enable (and accept) are documented in
[docs/SECURITY.md](../../docs/SECURITY.md); the requirements themselves in
[docs/INSTALLATION.md](../../docs/INSTALLATION.md) ("containerd agent
requirements").

## Why each container is where it is

**conman-server** is a plain published image: web UI + API + SQLite in the
`conman_data` named volume — the one thing *nothing outside the container
resolves by host path*, which is why it and only it gets a named volume. Its
`/health` shows `"degraded"` because an *optional* local-stack client dials
`DOCKER_HOST`; on a Docker-less host that check is honestly unavailable and
HTTP stays 200.

**containerd-agent** is built locally (`conman-agent:resolver-fix`) until a
release contains commit `c1f1917` (single-family DNS lookup). Everything else
about it is the mount table above. `CONTAINERD_NAMESPACES=*` means it watches
every namespace — including `default`, where these very two containers live, so
the dashboard shows its own infrastructure. conman skips the Kubernetes-owned
namespaces it may not touch.

## Host-path rule applies to the *host* too

nerdctl's OCI hooks, its logger binary, and the CNI plugins execute **in the
host mount namespace** — they cannot come from the agent image. That is why the
setup installs `nerdctl-full` *into the distro* (daemon + CLI + CNI + BuildKit)
instead of shipping a nerdctl binary inside the agent. Without host nerdctl,
the dashboard degrades on purpose rather than faking: container create is
host-networking only, and compose/scale/bridge report "not supported" with that
reason.

## WSL-specific behaviour that leaks through

- **VM lifecycle is the real availability control.** Containers'
  `restart: unless-stopped` only applies once the VM is running; the keeper
  process is what keeps the VM up. See
  [TROUBLESHOOTING.md](TROUBLESHOOTING.md#wsl-vm-keeps-shutting-down).
- **containerd shims outlive the daemon**: `systemctl stop containerd` leaves
  containers (and `/health`) running. Stop containers with `nerdctl stop`, or
  reason about state in the order VM → daemon → containers.
- **localhost:5173 is a Windows-side mirror** of a WSL listener. If a Windows
  process binds 5173 first, WSL's mirror silently loses — that is the whole
  "port already allocated" class of failure.
- The image architecture is `linux/amd64` everywhere; Windows containerd
  (`C:\Program Files\containerd`) is deliberately not part of this design —
  published conman images have no Windows layers, and the `linux/amd64` entry
  in Windows containerd's platform list is cosmetic (the `windows-lcow` differ
  does not implement `Compare`).
