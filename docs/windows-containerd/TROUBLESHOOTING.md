# Troubleshooting

Every failure actually hit on this machine, with the exact symptom, the cause,
and the fix. Run `.\scripts\troubleshoot.ps1` first — it checks all of these
read-only and tells you which section applies.

## Contents

- [WSL VM keeps shutting down](#wsl-vm-keeps-shutting-down)
- [Dashboard unreachable at localhost:5173](#dashboard-unreachable-at-localhost5173)
- [Agent: "no suitable address found"](#agent-could-not-resolve-configured-server-host)
- [Login: "Invalid credentials"](#login-invalid-credentials)
- [/health reports "degraded"](#health-reports-degraded)
- [Logs or Shell tab does not work](#logs-or-shell-tab-does-not-work)
- [Container create fails: iptables not found](#container-create-fails-iptables-not-found)
- [Container create fails: CNI plugin not found](#container-create-fails-cni-plugin-not-found)
- ["port is already allocated"](#port-is-already-allocated)
- ["host networking is the only supported mode"](#host-networking-is-the-only-supported-mode)
- [Host shows "offline" while everything is Up](#host-shows-offline-while-everything-is-up)
- [Agent logs "connection refused" after a containerd restart](#agent-logs-connection-refused-after-a-containerd-restart)
- [History and resource charts stay empty](#history-and-resource-charts-stay-empty)
- [Ports column shows "-" for every container](#ports-column-shows--for-every-container)
- [Server log repeats "Cannot connect to the Docker daemon"](#server-log-repeats-cannot-connect-to-the-docker-daemon)
- [apparmor warnings in agent logs](#apparmor-warnings-in-agent-logs)
- [wsl.exe itself fails to start](#wsl-exe-itself-fails-to-start)
- [PowerShell quoting traps](#powershell-quoting-traps)
- [Useful one-liners](#useful-one-liners)

---

## WSL VM keeps shutting down

**Symptom:** the dashboard worked an hour ago, now `localhost:5173` refuses the
connection. `wsl -l -v` shows Ubuntu **Stopped**. Nothing in conman is broken —
the whole VM is gone.

**Cause:** WSL stops its VM roughly 60 seconds after the *last* process attached
to it exits. An HTTP request to `localhost:5173` goes through a localhost
proxy; it does **not** count as WSL activity, so a dashboard that nobody has
"opened a terminal into" is reaped.

Measured on this machine (WSL 3.0.5):

| Setup | Result |
|---|---|
| no keeper, `vmIdleTimeout=8000` in `.wslconfig` | died in ~20 s |
| no keeper, default `vmIdleTimeout` (60000) | died in ~45 s |
| keeper process attached (`keep-conman.ps1`) | alive indefinitely (verified 5 min+) |

So `vmIdleTimeout` is honored, but it only widens the window. **Only an attached
process holds the VM open.**

**Fix:**

```powershell
.\scripts\keep-conman.ps1 -Action Register   # persistent keeper + watchdog
# or for just this session:
.\scripts\keep-conman.ps1 -Action Start
```

As a *backstop* (not a fix), set a large timeout in `C:\Users\<you>\.wslconfig`:

```ini
[wsl2]
vmIdleTimeout=86400000
```

`.wslconfig` is only read when the **entire subsystem** restarts:

```powershell
wsl --shutdown; Start-Sleep 15; wsl -d Ubuntu -- echo ok
```

(`wslservice.exe` lingering after `wsl --shutdown` is normal.)

Then `.\scripts\start-conman.ps1` to bring containers back — they auto-restart
via `restart: unless-stopped`, but only after the VM is back.

**Related trap:** containerd's *shims* keep containers running even when the
containerd daemon is stopped. After `systemctl stop containerd`, `/health`
still returns 200 for a while. Don't conclude "containerd is fine" from a
healthy dashboard — check `systemctl is-active containerd` too.

## Dashboard unreachable at localhost:5173

Work top-down:

```powershell
wsl -l -v                                  # 1. is the VM even running?
wsl -d Ubuntu -u root -- nerdctl ps        # 2. are the containers up?
wsl -d Ubuntu -u root -- curl -s -o /dev/null -w '%{http_code}\n' http://localhost:5173/api/v1/health   # 3. in-VM answer?
```

- VM stopped → see [WSL VM keeps shutting down](#wsl-vm-keeps-shutting-down).
- Containers missing → `.\scripts\start-conman.ps1`, then check
  `wsl -d Ubuntu -u root -- nerdctl logs conman-server --tail 50`.
- In-VM 200 but Windows refuses → WSL localhost forwarding is broken. Restart
  the forwarding with `wsl --shutdown` (then `start-conman.ps1`), and check no
  Windows process grabbed the port: `Get-NetTCPConnection -LocalPort 5173`.
- Container exited with `standard_init_linux` / OCI errors → skip to the
  iptables / CNI / FIFO sections below.

## Agent: "could not resolve configured server host"

Exact log line:

```
could not resolve configured server host: address conman-server: no suitable address found
```

while `curl http://conman-server:8080` **inside the same container works**.

**Cause:** the pre-fix agent resolved the hostname once per address family and
treated *any* error as fatal. Go's `net.LookupIP` answers
`*net.AddrError{"no suitable address found"}` (not a `*net.DNSError`) when a
name from `/etc/hosts` has no address for the requested family — so the lookup
for one family "failed", the code discarded the perfectly good answer from the
other family, and gave up. It is a code bug, not a network or DNS config issue.

**Fix:** the agent image must contain commit `c1f1917`
(`fix(agent): resolve the server in one query, not one per family`). Published
images through v2.5.3 predate it. `start-conman.ps1` builds the fixed image
(`conman-agent:ports-fix`) from the repo automatically. Check which image is
in use:

```bash
nerdctl inspect conman-containerd-agent --format '{{.Config.Image}}'
nerdctl image inspect conman-agent:ports-fix --format '{{index .Config.Labels "agent_version"}}'
```

If it says a published tag (`ghcr.io/deziss/conman-agent:2.5.3`), you are
running the broken resolver — rerun `start-conman.ps1`.

## Login: "Invalid credentials"

- The login form field labelled *Email* is the `ADMIN_EMAIL` value
  (`admin@example.com` by default).
- The password is `ADMIN_PASSWORD` from `/opt/conman-dev/.env` — and it is only
  applied **the first time an admin is created**. If you regenerated `.env`
  after the database volume already has an admin, the old password still works
  and the new env value is silently ignored (`ensureInitialAdmin` returns early
  when any admin exists).
- To read the current one: `wsl -d Ubuntu -u root -- cat /opt/conman-dev/.env`
- To reset by wiping state (throws away all data):
  `nerdctl compose -f /opt/conman-dev/docker-compose.containerd.yml --env-file /opt/conman-dev/.env down -v`
  then set `ADMIN_PASSWORD` and start again. See
  [OPERATIONS.md](OPERATIONS.md#changing-the-admin-password) for the non-destructive route.
- If the server refuses to bootstrap entirely: the password must be ≥16
  characters with ≥3 character classes; check `nerdctl logs conman-server`.

Also note the API field is literally `username` (value = the email) and the
token comes back as `access_token`:

```bash
curl -s -X POST http://localhost:5173/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin@example.com","password":"..."}'
```

## /health reports "degraded"

```json
{"status":"degraded", ... "checks":{"local_stack":{"status":"unavailable", ...}}}
```

**Not a bug and not fixable from the stack:** the server's *optional* local
Docker client dials `DOCKER_HOST` to manage a co-located Docker stack. This host
has no Docker, so that one check reports unavailable. HTTP status is still 200,
the dashboard, hosts, containers, logs and exec all work.

Do **not** "fix" it by pointing `DOCKER_HOST` at the containerd socket — the
APIs are different and the server's Docker client will just error differently.

## Logs or Shell tab does not work

Terminal/logs need the agent to open exec FIFOs by **host path**. Usual causes:

1. `/run/containerd/fifo` missing ([the FIFO directory] — check with
   `wsl -d Ubuntu -u root -- ls -ld /run/containerd/fifo`). Fix: the systemd
   drop-in from [SETUP.md § FIFO](SETUP.md#the-exec-fifo-directory-containerd-does-not-create-it),
   or immediately: `mkdir -p -m 700 /run/containerd/fifo`.
2. The agent is not the ports-fix image (see above) — logs stay stuck at
   "agent not connected".
3. The agent lost registration — check Hosts page heartbeat, then
   `nerdctl logs conman-containerd-agent --tail 100`.

The Shell tab opening but dying instantly, or exec returning
`open /run/containerd/fifo: no such file or directory`, is (1) 95% of the time.

## Container create fails: iptables not found

`failed to load networking flags: exec: "iptables": executable file not found in $PATH`

WSL's Ubuntu is a server image without it:

```bash
apt-get update && apt-get install -y iptables iproute2 uidmap
```

If iptables *is* installed but errors with `x_tables`/nf_tables problems, force
legacy: `update-alternatives --set iptables /usr/sbin/iptables-legacy` and
`systemctl restart containerd`.

## Container create fails: CNI plugin not found

`failed to create bridge network ... plugin "bridge" not found: exec: "bridge": executable file not found in $PATH`

The tarball installs CNI to `/usr/local/libexec/cni`; CNI looks in `/opt/cni/bin`:

```bash
ln -sfn /usr/local/libexec/cni /opt/cni/bin
ls /opt/cni/bin | head     # bridge, host-local, loopback, portmap, ...
```

## "port is already allocated"

Something on the **Windows** side took 5173 before WSL could (a dev server from
`npm run dev`, another proxy). Find it:

```powershell
Get-NetTCPConnection -LocalPort 5173 -State Listen |
  Select-Object -First 5 LocalAddress,OwningProcess,
    @{n='Proc';e={(Get-Process -Id $_.OwningProcess -ErrorAction SilentlyContinue).ProcessName}}
```

Kill the squatter, or change the published port via `CONMAN_PORT` in
`/opt/conman-dev/.env` and restart the stack.

## "host networking is the only supported mode"

You are running a containerd build or nerdctl invocation that only supports
`network_mode: host` — usually CNI is missing (previous section) or you used the
slim nerdctl without the CNI tarball contents. Install
[nerdctl-full as in SETUP.md § 2](SETUP.md#2-install-the-container-runtime-stack)
and make the symlink. `docker-compose.containerd.yml` deliberately uses the
host network, so a correctly-installed stack should never hit this.

## Host shows "offline" while everything is Up

The dashboard's Hosts page says **offline** (or stops refreshing the heartbeat)
even though `nerdctl ps` shows both containers Up, `/health` answers **200**,
and the host card keeps showing stale CPU/memory.

This is not a conman outage — it is the **agent** cut off from something that
was recreated underneath it. Two causes, same shape:

1. **The server container was recreated** (upgrade, `compose up` after an env
   change). The agent pins the server's IP for its entire process lifetime —
   deliberate SSRF defence, so a DNS change cannot silently redirect agent
   traffic. A recreated server gets a **new IP**, and every push then fails:

   ```
   Failed to push report: ... configured server DNS no longer includes its
   process-pinned address
   ```

2. **containerd was restarted.** `containerd.sock` is a new inode; the running
   agent still holds the old one and logs
   `dial unix /run/containerd/containerd.sock: connect: connection refused`.

**Fix — restart the agent container** (it re-pins and re-binds):

```powershell
.\start-conman.ps1        # does it for you on every up
# or directly:
wsl -d Ubuntu -u root -- nerdctl --address /run/containerd/containerd.sock -n default restart conman-containerd-agent
```

`keep-conman.ps1` watches for exactly these log lines, so an unattended
redeploy self-heals within ~20 s — this matters because **`/health` cannot see
the problem at all** (it only checks the server, not the agent's connection to
it).

The pin is per-process by design and has no re-pin path; do not "fix" it by
disabling address pinning.

## Agent logs "connection refused" after a containerd restart

`nerdctl restart containerd`-style events (or `systemctl restart containerd`)
recreate `/run/containerd/containerd.sock` as a **new inode**. The agent
container bind-mounts the socket *file*, so a still-running agent keeps the old
inode and logs, forever:

```
dial unix /run/containerd/containerd.sock: connect: connection refused
```

while `systemctl is-active containerd` says `active`. The dashboard shows the
host as stale/disconnected even though containerd is healthy.

**Fix:** restart the agent container so it re-binds the new socket:

```powershell
wsl -d Ubuntu -u root -- nerdctl --address /run/containerd/containerd.sock -n default restart conman-containerd-agent
```

`troubleshoot.ps1 -Fix` detects this exact pattern and does it. Rule of thumb:
**whenever containerd restarts, restart the agent container too.**

## History and resource charts stay empty

The host looks perfectly healthy — `healthy` badge, heartbeat "Just now", live
CPU/memory on the card — but the **History** tab and any chart fed by
`container_metrics` never show anything, however long you wait.

The data is being thrown away on write. Look for this in the server log:

```
sql: converting argument $7 type: uint64 values with high bit set are not supported
Write worker: failed to write history for agent containerd-agent: tsdb: write: ...
```

**Why it happens here and not on Docker.** cgroup v2 reports *"no memory limit"*
as `18446744073709551615` (`math.MaxUint64`). Under WSL most containers have no
memory limit, so that value is normal. The SQLite driver refuses a `uint64` with
the high bit set, and a report is written as a **single INSERT** — so one
unlimited container discarded the *whole agent's* batch. Nothing is delayed or
buffered: those rows never existed.

**Fix:** the server clamps such values to `0` (= "no limit") before writing, in
`capBytes()` in `backend/internal/tsdb/derive.go`. If you are on a published
image older than that fix, build one from source:

```powershell
cd C:\anshu\learn\conman
wsl -d Ubuntu -u root -- bash -c "cd /mnt/c/anshu/learn/conman && nerdctl --address /run/containerd/containerd.sock -n default build -f Dockerfile.unified -t conman-server:local ."
```

Then point `/opt/conman-dev/.env` at it (`CONMAN_SERVER_IMAGE=conman-server:local`),
run `.\start-conman.ps1`, and **restart the agent container** afterwards — see
[Host shows "offline" while everything is Up](#host-shows-offline-while-everything-is-up).
History starts filling from that moment; it is not backfilled.

Check it is working:

```powershell
wsl -d Ubuntu -u root -- bash -c "nerdctl --address /run/containerd/containerd.sock -n default logs --since 2m conman-server | grep -c 'high bit set'"
```

Expect `0`. Rows land every ~30 s:

```powershell
wsl -d Ubuntu -u root -- python3 -c "import sqlite3;d=sqlite3.connect('/var/lib/nerdctl/1935db59/volumes/default/conman-dev_conman_data/_data/app.db');print(d.execute('select count(*),max(time) from container_metrics').fetchone())"
```

## Ports column shows "-" for every container

nerdctl does not publish the ports it allocated as container labels, so an agent
that only reads labels cannot show them. Current agents fall back to nerdctl's
per-container `network-config.json` (the directory in the `nerdctl/state-dir`
label), which the agent container can read because `/var/lib/nerdctl` is
bind-mounted into it. If the column is empty:

1. The agent is older than the port-discovery fix — check its image tag
   (`conman-agent:ports-fix` here) and its `agent_version` label:

   ```powershell
   wsl -d Ubuntu -u root -- nerdctl inspect conman-containerd-agent --format '{{.Config.Image}}'
   ```

2. The published port really is absent — `network-config.json` contains `{}`
   when the container was started without `-p`:

   ```powershell
   wsl -d Ubuntu -u root -- sh -c 'cat "$(nerdctl --address /run/containerd/containerd.sock -n default inspect -f "{{index .Config.Labels \"nerdctl/state-dir\"}}" <name>)/network-config.json"'
   ```

A binding pinned to a specific address (e.g. `127.0.0.1:8443:8443`) is shown
with that IP; plain `0.0.0.0` publishes show as `8443:8443`.

## Server log repeats "Cannot connect to the Docker daemon"

```
Error listing containers for stats: Cannot connect to the Docker daemon at
unix:///var/run/docker.sock. Is the docker daemon running?
```

Harmless, but noisy: the server also runs a **local Docker** stats poller, and a
containerd-only host has no `docker.sock`. Older builds retried every 3 s forever.
Current builds back off to one probe per 30 s and log only when the state
changes, so you should see a couple of lines at startup and silence after. It
does not affect agent-reported stats, which are the ones this deployment uses,
and it is also why `/health` says `degraded` — see
[/health reports "degraded"](#health-reports-degraded).

## apparmor warnings in agent logs

`apparmor profile "conman-agent" not found, running unconfined` (or similar
from runc): expected. The compose file sets `security_opt: [apparmor:unconfined]`
because the agent must mount/inspect other containers' filesystems via
`/proc/<pid>/root`. It is a deliberate, documented loosening, not damage.

## wsl.exe itself fails to start

- `Wsl/Service/CreateInstance/E_FAIL` or the VM never comes up:
  `wsl --version; wsl --update; wsl --shutdown`, reboot if update complains.
- Virtualization/platform-feature errors need **admin**:
  `wsl --install --no-distribution` repairs the WSL optional components.
- `wsl --list` says the distro does not exist → `wsl --install -d Ubuntu --no-launch`.
- First `wsl` call after a long pause cold-starts the VM (~10 s) and the
  containers take ~15 s more to auto-restart. That is normal, not a failure.

## PowerShell quoting traps

All of these bit during building this setup:

| Trap | What happens | Reliable pattern |
|---|---|---|
| `wsl -- wslpath 'C:\x'` | backslashes are eaten; wslpath gets `C:x` | convert in PowerShell: `C:\x` → `/mnt/c/x` before calling wsl |
| `2>&1` while `$ErrorActionPreference='Stop'` | any native stderr line becomes a *terminating error* | wrap native calls: `$ErrorActionPreference='Continue'` around them |
| `wsl -- bash -c 'while :; do sleep 30; done'` | keeper exits instantly — quoting splits the loop body | use a single simple command: `wsl -d Ubuntu -u root -- sleep infinity` |
| `$env:X` set in one tool/terminal call | gone in the next (fresh process) | pass values on the command line or read from `.env` |
| `$( ... )` inside `wsl -- bash -c "..."` | PowerShell expands it first | write the script to a file, then `wsl -- bash /mnt/c/.../x.sh` (strip CRLF: `tr -d '\r' < in > out`) |
| `&&` between commands | syntax error on PowerShell 5.1 | use `;` and `if ($?) { ... }` |

## Useful one-liners

```powershell
# full status in one shot
wsl -l -v
wsl -d Ubuntu -u root -- systemctl is-active containerd buildkit
wsl -d Ubuntu -u root -- nerdctl ps --format '{{.Names}} {{.Status}}'
Invoke-WebRequest http://localhost:5173/api/v1/health -UseBasicParsing | Select-Object StatusCode

# recent logs
wsl -d Ubuntu -u root -- nerdctl logs conman-server --tail 50
wsl -d Ubuntu -u root -- nerdctl logs conman-containerd-agent --tail 50

# watchdog history
Get-Content "$env:LOCALAPPDATA\conman\watchdog.log" -Tail 30

# restart just the agent
wsl -d Ubuntu -u root -- nerdctl restart conman-containerd-agent
```
