<#
.SYNOPSIS
    Read-only diagnosis of the conman-on-WSL-containerd stack.

.DESCRIPTION
    Walks the same order as TROUBLESHOOTING.md — VM, systemd units, engine
    layout, FIFO dir, containers, port, dashboard, agent image, logs — and
    prints a PASS/WARN/FAIL line per check with a pointer to the doc section.
    Changes nothing unless you pass -Fix.

    Exit code is the number of FAILs.

.PARAMETER Fix
    Apply the two safe repairs this script can make: create the exec-FIFO
    directory, and start containerd/buildkit/the stack if they are down.

.EXAMPLE
    .\troubleshoot.ps1
    .\troubleshoot.ps1 -Fix
#>
[CmdletBinding()]
param(
    [string]$Distro = 'Ubuntu',
    [string]$Repo = 'C:\anshu\learn\conman',
    [string]$Url = 'http://localhost:5173/api/v1/health',
    [switch]$Fix
)

$ErrorActionPreference = 'Continue'
$script:fails = 0
$script:warns = 0

function Pass([string]$m) { Write-Host ("  [PASS] {0}" -f $m) -ForegroundColor Green }
function Warn([string]$m) { Write-Host ("  [WARN] {0}" -f $m) -ForegroundColor Yellow; $script:warns++ }
function Fail([string]$m) { Write-Host ("  [FAIL] {0}" -f $m) -ForegroundColor Red;   $script:fails++ }
function Info([string]$m) { Write-Host ("         {0}" -f $m) -ForegroundColor DarkGray }
function Section([string]$m) { Write-Host "`n== $m" -ForegroundColor Cyan }

function Invoke-WslRoot([string]$Command) {
    # Script goes over as a file: PowerShell otherwise expands $vars and eats
    # quotes inside `wsl -- bash -c "..."`.
    $tmp = Join-Path $env:TEMP 'conman-ts-cmd.sh'
    [IO.File]::WriteAllText($tmp, ($Command -replace "`r`n", "`n"))
    $full = [IO.Path]::GetFullPath($tmp)
    $wsl = "/mnt/{0}{1}" -f $full.Substring(0, 1).ToLowerInvariant(), ($full.Substring(2) -replace '\\', '/')
    return (wsl -d $Distro -u root -- bash -c "tr -d '\r' < '$wsl' > /tmp/conman-ts-cmd.sh; exec bash /tmp/conman-ts-cmd.sh" 2>&1)
}

# ------------------------------------------------------------------ WSL VM
Section 'WSL VM'
# wsl.exe emits UTF-16; PowerShell hands it through with the NUL bytes intact,
# so match only after stripping them.
$distros = (wsl -l -v 2>$null) -replace "`0", ''
if (-not ($distros -join '')) {
    Fail 'wsl.exe returned nothing - WSL is not usable on this machine'
    Info 'TROUBLESHOOTING.md#wsl-exe-itself-fails-to-start'
    exit 1
}
$line = ($distros | Where-Object { $_ -match "\b$([regex]::Escape($Distro))\b" } | Select-Object -First 1)
if (-not $line) {
    Fail "distro '$Distro' is not installed"
    Info 'setup-windows.ps1 installs it'
} else {
    $state = ($line -replace '\s+', ' ').Trim()
    if ($state -match 'Stopped') {
        Fail "$state  -> nothing in WSL can be running while the VM is stopped"
        Info 'TROUBLESHOOTING.md#wsl-vm-keeps-shutting-down'
        Info 'start: .\start-conman.ps1   keep alive: .\keep-conman.ps1 -Action Register'
    } elseif ($state -match '\s1\s*$') {
        Fail "$state  -> WSL 1 has no systemd; containerd cannot run"
    } else {
        Pass $state
    }
}

$cfg = Join-Path $env:USERPROFILE '.wslconfig'
if (Test-Path $cfg) {
    $idle = (Select-String -Path $cfg -Pattern '^\s*vmIdleTimeout\s*=' | Select-Object -First 1).Line
    if ($idle) { Info "wslconfig: $($idle.Trim())" } else { Info 'wslconfig exists, no vmIdleTimeout (fine - the keeper is the real fix)' }
} else { Info 'no .wslconfig (fine - the keeper is the real fix)' }

# ------------------------------------------------------------- systemd side
Section 'Services inside the distro'
$svc = (Invoke-WslRoot @'
printf 'containerd=%s buildkit=%s systemd=%s\n' "$(systemctl is-active containerd 2>&1)" "$(systemctl is-active buildkit 2>&1)" "$(systemctl is-system-running 2>&1)"
printf 'containerd_bin=%s\n' "$(command -v containerd || echo MISSING)"
printf 'nerdctl=%s\n' "$(nerdctl --version 2>&1 | head -1)"
printf 'fifo=%s\n' "$(ls -ld /run/containerd/fifo 2>&1)"
printf 'cni=%s\n' "$(ls /opt/cni/bin 2>/dev/null | wc -l)"
printf 'iptables=%s\n' "$(command -v iptables || echo MISSING)"
printf 'env=%s\n' "$(test -f /opt/conman-dev/.env && echo present || echo MISSING)"
'@) -join "`n" -split "`n"
foreach ($l in $svc) {
    switch -Regex ($l) {
        '^containerd=' {
            $p = $_ -split ' '
            if ($p[0] -eq 'containerd=active') { Pass 'containerd active' } else { Fail "containerd $($p[0].Substring(11))"; Info 'TROUBLESHOOTING.md#wsl-vm-keeps-shutting-down (shim trap: /health can still answer 200)' }
            if ($p[1] -eq 'buildkit=active') { Pass 'buildkit active' } else { Warn "buildkit $($p[1].Substring(9)) - only image builds need it" }
            if ($p[2] -notmatch 'running|degraded') { Fail "systemd is-system-running=$($p[2].Substring(8)) - enable systemd in /etc/wsl.conf" }
            continue
        }
        '^containerd_bin=MISSING' { Fail 'containerd binary missing - run setup-windows.ps1'; continue }
        '^nerdctl='     { if ($_ -match 'MISSING|not found') { Fail 'nerdctl missing - run setup-windows.ps1' } else { Pass $_.Substring(8) }; continue }
        '^fifo=' {
            if ($_ -match 'No such file|cannot access') {
                Fail '/run/containerd/fifo missing -> logs and Shell/exec break'
                Info 'TROUBLESHOOTING.md#logs-or-shell-tab-does-not-work  (fix: troubleshoot.ps1 -Fix)'
            } else { Pass "/run/containerd/fifo exists" }
            continue
        }
        '^cni=' { $n = 0; [void][int]::TryParse(($_ -replace '^cni=', '').Trim(), [ref]$n); if ($n -ge 5) { Pass "$n CNI plugins in /opt/cni/bin" } else { Fail 'CNI plugins missing - TROUBLESHOOTING.md#container-create-fails-cni-plugin-not-found' }; continue }
        '^iptables=MISSING' { Fail 'iptables missing - TROUBLESHOOTING.md#container-create-fails-iptables-not-found'; continue }
        '^env=' { if ($_ -match 'MISSING') { Fail '/opt/conman-dev/.env missing - run setup-windows.ps1' } else { Pass 'secrets file present' }; continue }
    }
}

# ------------------------------------------------------------- containers
Section 'Containers'
$ps = (Invoke-WslRoot "nerdctl --address /run/containerd/containerd.sock -n default ps -a --format '{{.Names}}|{{.Status}}' 2>&1") -join "`n" -split "`n" |
    Where-Object { $_.Trim() }
if ($ps -join '' -match 'conman-server') {
    foreach ($row in $ps) {
        $n, $s = $row -split '\|', 2
        if ($s -match '^Up') { Pass "$n  $s" } else { Fail "$n  $s"; Info "check: nerdctl logs --tail 50 $n" }
    }
} else {
    Warn 'conman containers not found (stack not started?) - start-conman.ps1'
    Info ($ps -join ' ')
}

# ------------------------------------------------------------------ port
Section 'Port 5173'
$listen = Get-NetTCPConnection -LocalPort 5173 -State Listen -ErrorAction SilentlyContinue
if (-not $listen) {
    Warn 'nothing listening on 5173 on the Windows side'
    Info 'either WSL is down, the containers are down, or localhost forwarding is off'
} else {
    foreach ($c in $listen | Select-Object -First 3) {
        $pname = (Get-Process -Id $c.OwningProcess -ErrorAction SilentlyContinue).ProcessName
        if ($pname -in @('wslrelay', 'vmmem', 'vmmemWSL', 'System')) { Pass "5173 owned by $pname (WSL forward)" }
        else { Fail "5173 owned by '$pname' (pid $($c.OwningProcess)) - not WSL; something else squatted the port"; Info 'TROUBLESHOOTING.md#port-is-already-allocated' }
    }
}

# -------------------------------------------------------------- dashboard
Section 'Dashboard'
try {
    $r = Invoke-WebRequest $Url -UseBasicParsing -TimeoutSec 8
    Pass "HTTP $($r.StatusCode)"
    $body = $r.Content
    if ($body -match '"status"\s*:\s*"degraded"') {
        Warn 'status "degraded" - expected on a Docker-less host (optional local-stack check)'
        Info 'TROUBLESHOOTING.md#health-reports-degraded'
    } elseif ($body -match '"status"\s*:\s*"healthy"') { Pass 'status healthy' }
} catch {
    Fail "no answer from $Url"
    Info 'TROUBLESHOOTING.md#dashboard-unreachable-at-localhost5173'
}

# ------------------------------------------------------- agent + its image
Section 'Agent image'
$img = ((Invoke-WslRoot "nerdctl --address /run/containerd/containerd.sock -n default inspect conman-containerd-agent --format '{{.Config.Image}}' 2>&1") -join '').Trim()
if (-not $img) {
    Warn 'agent container not found - cannot check its image'
} elseif ($img -match 'resolver-fix') {
    Pass "agent image $img (contains the DNS resolver fix)"
} else {
    Fail "agent image $img predates the DNS resolver fix"
    Info 'agent logs likely say: "no suitable address found"'
    Info 'TROUBLESHOOTING.md#agent-could-not-resolve-configured-server-host'
}
$fixed = ((Invoke-WslRoot "nerdctl --address /run/containerd/containerd.sock -n default images -q conman-agent:resolver-fix 2>/dev/null | head -1") -join '').Trim()
if ($fixed) { Info "resolver-fix image available ($($fixed.Substring(0,[Math]::Min(12,$fixed.Length))))" } else { Info 'resolver-fix image not built yet - start-conman.ps1 builds it' }

# ------------------------------------------------------------------- logs
Section 'Last errors in the logs'
foreach ($c in 'conman-server', 'conman-containerd-agent') {
    # -v filters the benign Docker-daemon complaint (this host has no Docker by
    # design - see TROUBLESHOOTING.md#health-reports-degraded) so real errors
    # stand out.
    $err = (Invoke-WslRoot "nerdctl --address /run/containerd/containerd.sock -n default logs --tail 100 $c 2>&1 | grep -Ei 'error|fatal|panic|no suitable|no such file|permission denied' | grep -v 'Cannot connect to the Docker daemon' | tail -3") -join "`n"
    if ($err.Trim()) { Warn "${c}:`n$err" } else { Pass "${c}: no error-looking lines in the last 100" }
}

# Detect a *running* agent that cannot reach a *healthy* server. Two causes
# leave exactly that state, both because something was recreated underneath a
# running agent: the server's IP (agent pins it for its process lifetime, as an
# SSRF defence) and containerd.sock (agent holds the old inode). Both show up as
# the host going offline in the dashboard while everything says "Up".
Section 'Agent <-> server reachability'
# "Is it broken *now*", not "were there errors recently": of the last relevant
# line, a failure means orphaned, a successful push/registration means fine.
# Counting failures would keep reporting a problem that was already fixed.
$reach = ((Invoke-WslRoot @'
N=(nerdctl --address /run/containerd/containerd.sock -n default)
"${N[@]}" logs --since 15m conman-containerd-agent 2>&1 |
  grep -Ei 'process-pinned address|containerd.sock: connect: connection refused|Successfully registered with server|report pushed' |
  tail -1
'@) -join "`n").Trim()
if ($reach -match 'process-pinned address|connection refused') {
    Fail "agent is cut off; last relevant log: $reach"
    Info 'TROUBLESHOOTING.md#host-shows-offline-while-everything-is-up  (fix: start-conman.ps1, or restart the agent container)'
} elseif ($reach) {
    Pass "agent reaching server and containerd (last: $reach)"
} else {
    Warn 'no registration/push traffic in the last 15 min to judge from'
}

# ---------------------------------------------------------------- keeper
Section 'Keeper / watchdog'
$wd = Join-Path $env:LOCALAPPDATA 'conman\watchdog.pid'
$kp = Join-Path $env:LOCALAPPDATA 'conman\keeper.pid'
foreach ($pair in @(@('watchdog', $wd), @('keeper', $kp))) {
    if (Test-Path $pair[1]) {
        $procId = (Get-Content $pair[1] -ErrorAction SilentlyContinue | Select-Object -First 1)
        if ($procId -and (Get-Process -Id $procId -ErrorAction SilentlyContinue)) { Pass "$($pair[0]) running (pid $procId)" }
        else { Fail "$($pair[0]) pid file is stale"; Info 'keep-conman.ps1 -Action Start' }
    } else { Warn "$($pair[0]) not running"; Info 'keep-conman.ps1 -Action Register  (TROUBLESHOOTING.md#wsl-vm-keeps-shutting-down)' }
}

# ------------------------------------------------------------------- -Fix
if ($Fix) {
    Section 'Fixes applied'
    $out = Invoke-WslRoot @'
mkdir -p /run/containerd/fifo && chmod 700 /run/containerd/fifo && echo "fifo dir ok"
systemctl start containerd buildkit 2>&1 | head -2
systemctl is-active containerd buildkit | paste -sd' ' -
# If containerd restarted while the agent kept running, the agent holds the old
# socket inode and "connection refused" repeats forever. Recover it.
N=(nerdctl --address /run/containerd/containerd.sock -n default)
if "${N[@]}" logs --since 5m conman-containerd-agent 2>&1 | grep -Eq 'containerd.sock: connect: connection refused|process-pinned address'; then
  "${N[@]}" restart conman-containerd-agent >/dev/null 2>&1 && echo "agent restarted (rebound to server IP and containerd.sock)"
fi
'@
    $out | ForEach-Object { Pass $_ }
    Write-Host "`nDeeper repair (re-sync compose, rebuild agent image if needed, start stack, wait for 200):" -ForegroundColor Cyan
    Write-Host "  .\start-conman.ps1"
}

Write-Host ("`n{0} fail(s), {1} warning(s)" -f $script:fails, $script:warns) -ForegroundColor $(if ($script:fails) { 'Red' } else { 'Green' })
exit $script:fails
