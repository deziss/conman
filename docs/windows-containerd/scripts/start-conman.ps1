<#
.SYNOPSIS
    Runs the conman containerd stack inside WSL and proves the dashboard answers.

.DESCRIPTION
    conman runs as two containers on a containerd engine inside WSL, described by
    docker-compose.containerd.yml. This brings up everything that has to exist
    first, starts the stack, and then waits until http://localhost:5173 actually
    answers - because "the containers are running" and "the dashboard works" are
    different claims, and only the second one is worth reporting.

    Idempotent: running services are left alone. Run it whenever.

    TWO THINGS THAT WILL OTHERWISE WASTE YOUR TIME

    1. WSL 2.4.4+ stops the whole VM 60 s after the last WSL process exits
       (.wslconfig [wsl2] vmIdleTimeout, default 60000). containerd, the
       containers and the localhost port forward then vanish together, and :5173
       refuses connections with nothing to explain it. Raise vmIdleTimeout, or
       expect to run this script again.

    2. The agent MUST be an image containing the DNS resolver fix (commit
       "fix(agent): resolve the server in one query, not one per family"). Every
       published image through 2.5.3 lacks it, and the symptom is cryptic:
       "could not resolve configured server host: address conman-server: no
       suitable address found". This script builds that image from the repo when
       it is missing and passes it to compose via CONMAN_AGENT_IMAGE.

    PowerShell note: commands go to bash as a FILE on purpose. PowerShell expands
    $vars and mangles \" inside a double-quoted `wsl -- bash -c "..."` argument,
    silently changing what bash receives - which then reads as a bizarre bug
    somewhere else entirely.

.PARAMETER Action
    Start (default) | Restart | Stop | Status

.EXAMPLE
    .\start-conman.ps1
#>
[CmdletBinding()]
param(
    [ValidateSet('Start', 'Restart', 'Stop', 'Status')]
    [string]$Action = 'Start',

    [string]$Repo = 'C:\anshu\learn\conman',
    [string]$Distro = 'Ubuntu',

    # Agent image carrying the resolver fix AND the nerdctl port discovery fix
    # (ports read from network-config.json when the nerdctl/ports label is
    # absent). Built from $Repo\agent if absent. Keep this tag in sync with
    # CONMAN_AGENT_IMAGE in /opt/conman-dev/.env: the script always exports it,
    # so a stale default here would silently downgrade the agent.
    [string]$AgentImage = 'conman-agent:ports-fix',

    # Published server image is fine: the resolver fix is agent-side.
    # Empty means "whatever /opt/conman-dev/.env says", which is what you want
    # after CONMAN_SERVER_IMAGE has been pointed at a locally built image -
    # passing the published default here would silently undo that.
    [string]$ServerImage = ''
)

$ErrorActionPreference = 'Stop'
$Cdp = '/opt/conman-dev'
$Cd = 'nerdctl --address /run/containerd/containerd.sock -n default'
$ComposeLocal = Join-Path $Repo 'docker-compose.containerd.yml'
if (-not (Test-Path $ComposeLocal)) { throw "Compose file not found: $ComposeLocal" }

function ConvertTo-WslPath([string]$WindowsPath) {
    # Converted here rather than with `wslpath`, because PowerShell drops the
    # backslashes when passing the path as a native argument: wslpath then
    # receives "C:Usersanshu..." and fails with a message that looks like a
    # missing file rather than a quoting bug. Drive letter is read from the
    # path, so this works for any drive - not a hardcoded C:.
    $full = [IO.Path]::GetFullPath($WindowsPath)
    if ($full -notmatch '^[A-Za-z]:\\') { throw "Not a Windows path: $WindowsPath" }
    $drive = $full.Substring(0, 1).ToLowerInvariant()
    $rest = $full.Substring(2) -replace '\\', '/'
    $wsl = "/mnt/$drive$rest"
    # A single quote would break the bash single-quoted uses of this value.
    if ($wsl -match "'") { throw "Path contains a quote, refusing: $wsl" }
    return $wsl
}

function Invoke-WslRoot([string]$Command) {
    $tmp = Join-Path $env:TEMP 'conman-wsl-cmd.sh'
    [IO.File]::WriteAllText($tmp, ($Command -replace "`r`n", "`n"))
    $p = ConvertTo-WslPath $tmp
    # nerdctl writes ordinary progress to stderr, and with
    # $ErrorActionPreference = 'Stop' PowerShell promotes ANY native stderr line
    # into a terminating NativeCommandError - so a successful command dies.
    # Scoped to this call so real script errors still stop.
    $prev = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        return (wsl -d $Distro -u root -- bash -c "tr -d '\r' < '$p' > /tmp/conman-wsl-cmd.sh; exec bash /tmp/conman-wsl-cmd.sh" 2>&1)
    } finally {
        $ErrorActionPreference = $prev
    }
}

function Get-Health {
    try {
        $r = Invoke-WebRequest 'http://localhost:5173/api/v1/health' -UseBasicParsing -TimeoutSec 6
        return "$($r.StatusCode) $($r.Content)"
    } catch {
        return 'unreachable'
    }
}

if ($Action -eq 'Status') {
    Write-Host "dashboard: $(Get-Health)"
    Invoke-WslRoot "$Cd ps -a"
    return
}

if ($Action -eq 'Stop') {
    Invoke-WslRoot "cd $Cdp && $Cd compose -f docker-compose.containerd.yml down"
    return
}

Write-Host '==> services' -NoNewline
Invoke-WslRoot @'
systemctl start containerd buildkit 2>&1 | head -2
printf '[containerd=%s buildkit=%s]\n' "$(systemctl is-active containerd)" "$(systemctl is-active buildkit)"
# /run is a fresh tmpfs on every VM start, so the exec-FIFO directory containerd
# does not create itself must exist again before the agent can open exec streams.
mkdir -p /run/containerd/fifo && chmod 700 /run/containerd/fifo
mkdir -p /var/lib/conman-agent/logs /var/lib/conman-agent/bin /var/lib/conman
mkdir -p /var/lib/nerdctl /etc/cni/net.d /opt/conman-dev
'@ | ForEach-Object { Write-Host " $_" }

if ($Action -eq 'Restart') {
    Write-Host '==> down' -ForegroundColor Cyan
    Invoke-WslRoot "cd $Cdp && $Cd compose -f docker-compose.containerd.yml down" | Select-Object -Last 2
}

# The agent needs an image with the resolver fix until that is released; the
# server can stay published. Build once, reuse forever.
$have = ((Invoke-WslRoot "$Cd images -q $AgentImage 2>/dev/null | head -1") | Out-String).Trim()
if ($have) {
    Write-Host "==> $AgentImage present" -ForegroundColor DarkGray
} else {
    $srcWsl = ConvertTo-WslPath (Join-Path $Repo 'agent')
    Write-Host "==> building $AgentImage from $Repo\agent" -ForegroundColor Cyan
    # A local Windows build leaves a 35 MB binary at agent/agent (gitignored).
    # It is not source and only bloats the build context.
    Invoke-WslRoot "mkdir -p /opt/conman-src && rm -rf /opt/conman-src/agent && cp -r '$srcWsl' /opt/conman-src/ && rm -f /opt/conman-src/agent/agent" | Out-Null
    # VERSION is stamped into the binary (buildinfo.Version) and reported to the
    # server as agent_version. Without it the dashboard says "dev", which makes a
    # locally built agent indistinguishable from a debug build. It is a Dockerfile
    # ARG, not a buildkitd config, so --build-arg has to go on `build`, not `d`.
    $ver = ((git -C $Repo describe --tags --abbrev=0 2>$null) -join '').Trim()
    if (-not $ver) { $ver = 'local' }
    Invoke-WslRoot "cd /opt/conman-src/agent && $Cd build --build-arg VERSION='$ver-fixes' -t $AgentImage . 2>&1 | tail -5"
    $have = ((Invoke-WslRoot "$Cd images -q $AgentImage 2>/dev/null | head -1") | Out-String).Trim()
    if (-not $have) { throw "Build of $AgentImage failed (see build output above)" }
}

$dst = "$Cdp/docker-compose.containerd.yml"
$composeWsl = ConvertTo-WslPath $ComposeLocal
Invoke-WslRoot "tr -d '\r' < '$composeWsl' > $dst && echo synced" |
    ForEach-Object { Write-Host "==> compose file $_" }

# An exported empty variable still beats the .env value in compose, so only
# name the server image when the caller actually picked one.
$srvEnv = if ($ServerImage) { "CONMAN_SERVER_IMAGE=$ServerImage" } else { '' }

Write-Host '==> up' -NoNewline
Invoke-WslRoot "cd $Cdp; CONMAN_AGENT_IMAGE=$AgentImage $srvEnv $Cd compose -f docker-compose.containerd.yml up -d 2>&1 | grep -Ei 'creating|created|started|running|error|fatal|failed|denied|no such|not found|no suitable' | tail -8" |
    ForEach-Object { Write-Host " $_" }

# Restart the agent after any compose up, for two reasons that both leave a
# *running* agent unable to reach a *healthy* server:
#   - the agent pins the server's IP for its whole process lifetime (SSRF
#     defence, security.go selectAddress). A recreated server gets a new IP and
#     the agent then fails with "configured server DNS no longer includes its
#     process-pinned address" until it restarts.
#   - a containerd restart recreates containerd.sock; the agent holds the old
#     inode. See TROUBLESHOOTING.md.
# Re-registering costs the agent about a second, so doing it unconditionally is
# cheaper than detecting either case.
Invoke-WslRoot "$Cd restart conman-containerd-agent 2>&1 | tail -1" |
    ForEach-Object { Write-Host "==> agent $_" }

Write-Host '==> waiting for dashboard' -NoNewline
$deadline = (Get-Date).AddSeconds(150)
$ok = $false
while ((Get-Date) -lt $deadline) {
    Start-Sleep -Seconds 4
    $h = Get-Health
    if ($h.StartsWith('200')) { Write-Host " -> $h" -ForegroundColor Green; $ok = $true; break }
    Write-Host '.' -NoNewline
}
if (-not $ok) {
    Write-Host "`nNot reachable. Recent agent log:" -ForegroundColor Red
    Invoke-WslRoot "$Cd logs --tail 25 conman-containerd-agent"
    throw 'conman did not become reachable on http://localhost:5173'
}

Invoke-WslRoot "$Cd ps"
$pw = ((Invoke-WslRoot "sed -n 's/^ADMIN_PASSWORD=//p' $Cdp/.env") -join '').Trim()
Write-Host "`nconman:  http://localhost:5173" -ForegroundColor Green
Write-Host "login:   admin@example.com  /  $pw"
Write-Host '         (the login form posts the address as the "username" field)'
