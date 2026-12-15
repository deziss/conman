# Operations

Daily tasks once the stack is installed
([SETUP.md](SETUP.md)). All commands are non-elevated PowerShell.

## Start / stop / status

```powershell
cd C:\anshu\learn\conman\docs\windows-containerd\scripts

.\start-conman.ps1                  # bring everything up, wait for HTTP 200
.\start-conman.ps1 -Action Restart  # restart the stack
.\start-conman.ps1 -Action Stop     # compose down (keeps data + images)
.\start-conman.ps1 -Action Status   # containers, services, /health
```

After a reboot nothing needs to be done if you registered the keeper
(`.\keep-conman.ps1 -Action Register`) — the Startup launcher brings the stack
up. Without it, run `start-conman.ps1` manually.

Keeper/watchdog:

```powershell
.\keep-conman.ps1 -Action Status    # watchdog + keeper PIDs
.\keep-conman.ps1 -Action Start     # run in background now
.\keep-conman.ps1 -Action Watch     # run in this console (foreground, debug)
.\keep-conman.ps1 -Action Stop      # stop watchdog and keeper
.\keep-conman.ps1 -Action Register  # survive reboots (per-user Startup entry)
```

The watchdog holds one `sleep infinity` process attached to WSL (that is what
stops the VM being reaped) and re-runs `start-conman.ps1` after 2 consecutive
`/health` failures. It also watches the agent's log for the two ways a *running*
agent gets orphaned by a recreate (server IP pin, `containerd.sock` inode) and
restarts just the agent container — because `/health` cannot see that failure at
all. Log: `%LOCALAPPDATA%\conman\watchdog.log`
([TROUBLESHOOTING.md](TROUBLESHOOTING.md#host-shows-offline-while-everything-is-up)).

## Where everything lives

| Thing | Location |
|---|---|
| Deploy dir (compose file, `.env`, helper scripts) | `\\wsl.localhost\Ubuntu\opt\conman-dev` |
| Secrets | `/opt/conman-dev/.env` (mode 600) — same file in WSL |
| Conman data (SQLite DB, uploaded files) | named volume `conman-dev_conman_data` |
| Watchdog install | `%LOCALAPPDATA%\conman` (`start-conman.ps1`, `keep-conman.ps1`, pids, `watchdog.log`) |
| Auto-start entry | `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\conman-keeper.cmd` |
| WSL backstop config | `C:\Users\<you>\.wslconfig` (`vmIdleTimeout`, backstop only) |

## Credentials

`/opt/conman-dev/.env` holds `ADMIN_EMAIL`, `ADMIN_PASSWORD`, `SECRET_KEY`,
`MASTER_API_KEY`, `AGENT_TOKEN`, `CONMAN_PORT`:

```powershell
wsl -d Ubuntu -u root -- cat /opt/conman-dev/.env
```

- Dashboard sign-in = `ADMIN_EMAIL` / `ADMIN_PASSWORD`.
- `ADMIN_PASSWORD` is **bootstrap-only**: it creates the admin account the
  first time the database is empty. Afterwards it is ignored.
- `SECRET_KEY` signs sessions — changing it logs everyone out.
- `AGENT_TOKEN` must match between server and every agent; changing it on one
  side only unregisters agents.

### Changing the admin password

Non-destructive (do this in the UI): sign in → **Profile** → change password.
This updates the database; `.env` stays as it is and remains irrelevant to
login.

If you have lost the password and don't care about the data — wipe and
re-bootstrap:

```powershell
wsl -d Ubuntu -u root -- bash -c "cd /opt/conman-dev && nerdctl compose --env-file .env -f docker-compose.containerd.yml down -v"
# optionally set a new ADMIN_PASSWORD (>=16 chars, >=3 classes) in .env first
.\start-conman.ps1
```

`down -v` deletes the data volume — every registered host, user and audit
record. There is no "reset admin" CLI.

## Upgrade conman

1. **Server** — pull the new image and recreate:

   ```powershell
   wsl -d Ubuntu -u root -- nerdctl pull ghcr.io/deziss/conman-server:latest
   .\start-conman.ps1 -Action Restart
   ```

2. **Agent** — check whether the release contains the DNS resolver fix
   (`c1f1917`). If yes, edit `docker-compose.containerd.yml` to use the
   published agent tag and delete the local workaround image:

   ```powershell
   wsl -d Ubuntu -u root -- nerdctl rmi conman-agent:resolver-fix
   ```

   If not, keep `conman-agent:resolver-fix`. `start-conman.ps1` rebuilds it
   from the repo **only when the image is missing** — force a rebuild after a
   `git pull` with:

   ```powershell
   wsl -d Ubuntu -u root -- nerdctl rmi conman-agent:resolver-fix
   .\start-conman.ps1
   ```

3. Verify: dashboard loads, Hosts shows the agent healthy with a fresh
   heartbeat, Shell tab opens.

## Backup and restore

Everything that matters is two things: the `.env` file and the data volume.

```powershell
# Backup (run before disk moves / reinstalls). Tarballs the volume via a
# throwaway container, and copies .env out.
wsl -d Ubuntu -u root -- bash -c "nerdctl run --rm --volumes-from conman-server -v /opt/conman-dev/backup:/backup alpine tar czf /backup/conman_data.tgz -C /var/lib/conman ."
wsl -d Ubuntu -u root -- cp /opt/conman-dev/.env /opt/conman-dev/backup/env.bak
```

Copy `\\wsl.localhost\Ubuntu\opt\conman-dev\backup\*` somewhere safe. The
`.env` contains live secrets — treat the backup like a password file.

Restore into a freshly set-up stack (`mkdir -p /opt/conman-dev/backup` first):

```powershell
wsl -d Ubuntu -u root -- bash -c "nerdctl run --rm --volumes-from conman-server -v /opt/conman-dev/backup:/backup alpine tar xzf /backup/conman_data.tgz -C /var/lib/conman"
```

Then `.\start-conman.ps1 -Action Restart`.

## Uninstall

```powershell
.\uninstall.ps1        # asks before deleting anything
```

Removes: watchdog + keeper, Startup entry, `%LOCALAPPDATA%\conman`, containers
and (optionally) volumes and images. Keeps the Ubuntu distro unless you pass
`-RemoveDistro`.

## Known benign messages

- `/health` `"status":"degraded"` — no local Docker; see
  [TROUBLESHOOTING.md](TROUBLESHOOTING.md#health-reports-degraded).
- `apparmor ... unconfined` in agent logs — deliberate; see
  [TROUBLESHOOTING.md](TROUBLESHOOTING.md#apparmor-warnings-in-agent-logs).
- First `wsl` command after a pause takes ~10 s (VM cold start) and containers
  need ~15 s more to auto-restart.
