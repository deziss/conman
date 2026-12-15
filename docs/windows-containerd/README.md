# Conman on Windows 11 — containerd in WSL2

Run the **Linux** conman images on a Windows 11 machine. Windows containerd
cannot run them (published images are `linux/amd64` + `linux/arm64` only), so
the engine lives in a WSL2 Ubuntu distro and Windows talks to it over
`localhost:5173`.

```
Windows 11 host
├── browser ──► http://localhost:5173          (WSL2 localhost forwarding)
├── scripts in this folder (PowerShell, no admin needed)
│     setup-windows.ps1   one-time install
│     start-conman.ps1    bring the stack up / repair it
│     keep-conman.ps1     watchdog: keeps WSL alive + self-heals
│     troubleshoot.ps1    read-only diagnosis
│     uninstall.ps1       remove everything it installed
└── WSL2 Ubuntu (containerd 2.4.3, runc, CNI, BuildKit, compose)
      ├── conman-server             ghcr.io/deziss/conman-server:latest
      └── conman-containerd-agent   built from the repo (see caveat below)
```

## Quick start

```powershell
cd C:\anshu\learn\conman\docs\windows-containerd\scripts

.\setup-windows.ps1                   # one-time: WSL distro + containerd stack (~10 min)
.\start-conman.ps1                    # start the stack, wait until the dashboard answers
.\keep-conman.ps1 -Action Register    # keep it up across reboots
```

Open <http://localhost:5173>. The admin login is printed by
`start-conman.ps1`; it also lives in `\\wsl.localhost\Ubuntu\opt\conman-dev\.env`.

## ⚠️ Two facts that cost hours if you don't know them

1. **WSL stops its VM ~60 s after the last WSL process exits.** A browser or
   HTTP request to `localhost:5173` does **not** count as WSL activity, so the
   dashboard dies by itself with nothing wrong in conman. `.wslconfig`
   `vmIdleTimeout` only widens the window — measured on this machine: default
   60000 → death in ~45 s, value 8000 → death in ~20 s, keeper process attached
   → alive indefinitely. `keep-conman.ps1` is the real fix. Details:
   [TROUBLESHOOTING.md](TROUBLESHOOTING.md#wsl-vm-keeps-shutting-down).

2. **The agent image must contain the DNS resolver fix** (commit
   `c1f1917 fix(agent): resolve the server in one query, not one per family`).
   Published images through 2.5.3 lack it; the symptom is
   `could not resolve configured server host: address conman-server: no
   suitable address found` while `curl` inside the same container works fine.
   `start-conman.ps1` builds `conman-agent:resolver-fix` from the repo
   automatically until a release contains the fix.

## Documents

| File | Contents |
|---|---|
| [SETUP.md](SETUP.md) | Every install step, by hand and via the script |
| [ARCHITECTURE.md](ARCHITECTURE.md) | Why each mount/flag exists; the host-path rule |
| [OPERATIONS.md](OPERATIONS.md) | Start/stop/status, credentials, upgrade, backup |
| [TROUBLESHOOTING.md](TROUBLESHOOTING.md) | Every failure actually seen here, with the fix |

## Scripts

| Script | What it does | Destructive? |
|---|---|---|
| `setup-windows.ps1` | Installs WSL Ubuntu, containerd 2.4.3 + runc + CNI + BuildKit (via nerdctl-full), the FIFO systemd drop-in, and `/opt/conman-dev` | No — idempotent |
| `start-conman.ps1` | Brings the stack up and **waits until `/health` answers 200** before reporting success | No |
| `keep-conman.ps1` | Watchdog: holds the WSL VM open, re-runs the starter when the dashboard stops answering | No |
| `troubleshoot.ps1` | Read-only report of WSL, services, containers, ports, logs | No |
| `uninstall.ps1` | Stops and removes the stack, watchdog and Startup entry | **Yes — asks first** |

The scripts install copies of themselves to `%LOCALAPPDATA%\conman`. That path
matters: the Startup launcher must not point into a temporary directory.

## What this setup does *not* do

- It does not use Windows containerd (`C:\Program Files\containerd`) — that
  runtime cannot run these images.
- It does not need administrator rights, Hyper-V feature enablement, or a reboot.
- `/health` reports `"status":"degraded"` by design on a Docker-less host: the
  server's *optional* local-stack client dials `DOCKER_HOST` and finds nothing.
  It is still HTTP 200 and does not affect managed hosts. Explained in
  [TROUBLESHOOTING.md](TROUBLESHOOTING.md#health-reports-degraded).
