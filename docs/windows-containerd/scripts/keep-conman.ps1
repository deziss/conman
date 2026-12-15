<#
.SYNOPSIS
    Keeps conman's WSL containerd stack up unattended.

.DESCRIPTION
    WHY THIS EXISTS (measured on this machine, WSL 3.0.5)

    WSL stops its VM when nothing is attached to it. A plain HTTP request to
    localhost:5173 does NOT count as WSL activity, so the dashboard dies on its
    own even though nothing about conman failed. Confirmed by two-way test: with
    [wsl2] vmIdleTimeout=8000 the stack died in ~20 s; at the 60000 default it
    died in ~45 s; with a detached `wsl.exe` process attached it stayed up for
    the whole 4-minute test. vmIdleTimeout only widens the window - an attached
    process is the only thing that actually holds the VM open.

    So this script keeps one WSL process attached, and - because a keeper that
    dies silently is worse than none - it also re-runs start-conman.ps1 whenever
    the dashboard stops answering. That makes it a watchdog rather than a
    keep-alive: reboot, `wsl --shutdown`, an OOM kill or a containerd crash all
    self-heal without anyone typing anything.

.PARAMETER Action
    Start    launch the watchdog detached (idempotent)  [default]
    Stop     stop the watchdog and its keeper
    Status   report watchdog, keeper and dashboard
    Watch    the loop itself; launched by Start, not by hand
    Register also drop a launcher in the per-user Startup folder (no admin
             needed) so this survives a reboot
    Unregister

.EXAMPLE
    .\keep-conman.ps1 -Action Register
#>
[CmdletBinding()]
param(
    [ValidateSet('Start', 'Stop', 'Status', 'Watch', 'Install', 'Register', 'Unregister')]
    [string]$Action = 'Start',

    [string]$Distro = 'Ubuntu',
    [string]$Repo = 'C:\anshu\learn\conman',
    [int]$IntervalSeconds = 20,
    [int]$GraceCycles = 2
)

$ErrorActionPreference = 'Continue'

$Home_ = Join-Path $env:LOCALAPPDATA 'conman'
$WdPidFile = Join-Path $Home_ 'watchdog.pid'
$KpPidFile = Join-Path $Home_ 'keeper.pid'
$LogFile = Join-Path $Home_ 'watchdog.log'
$Launcher = Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs\Startup\conman-keeper.cmd'
$Self = $PSCommandPath
if (-not $Self) { $Self = (Join-Path $PSScriptRoot 'keep-conman.ps1') }
# The starter is looked up beside this script, so Install works from wherever the
# session files live and the installed copy stays self-contained.
$StartScript = Join-Path (Split-Path $Self -Parent) 'start-conman.ps1'

function Test-Alive([string]$PidFile) {
    if (-not (Test-Path $PidFile)) { return $null }
    $procId = 0
    if (-not [int]::TryParse(((Get-Content $PidFile -ErrorAction SilentlyContinue) -join '').Trim(), [ref]$procId)) { return $null }
    $p = Get-Process -Id $procId -ErrorAction SilentlyContinue
    if ($p) { return $procId }
    return $null
}

function Get-Dashboard {
    try {
        $r = Invoke-WebRequest 'http://localhost:5173/api/v1/health' -UseBasicParsing -TimeoutSec 6
        return "$($r.StatusCode) $($r.Content)"
    } catch { return 'unreachable' }
}

function Write-Log([string]$Message) {
    $line = "{0} {1}" -f (Get-Date -Format 'yyyy-MM-dd HH:mm:ss'), $Message
    Add-Content -Path $LogFile -Value $line -ErrorAction SilentlyContinue
    Write-Host $line
}

switch ($Action) {

    'Status' {
        $wd = Test-Alive $WdPidFile
        $kp = Test-Alive $KpPidFile
        Write-Host "watchdog : $(if ($wd) { "running (pid $wd)" } else { 'NOT running' })"
        Write-Host "keeper   : $(if ($kp) { "running (pid $kp)" } else { 'NOT running' })"
        Write-Host "startup  : $(if (Test-Path $Launcher) { 'registered' } else { 'not registered' })"
        Write-Host "dashboard: $(Get-Dashboard)"
        if (Test-Path $LogFile) {
            Write-Host "`nlast log lines:"
            Get-Content $LogFile -Tail 6 | ForEach-Object { Write-Host "  $_" }
        }
        return
    }

    'Stop' {
        foreach ($f in @($KpPidFile, $WdPidFile)) {
            $procId = Test-Alive $f
            if ($procId) {
                Stop-Process -Id $procId -Force -ErrorAction SilentlyContinue
                Write-Host "stopped pid $procId ($f)"
            } else { Write-Host "not running ($f)" }
            Remove-Item $f -Force -ErrorAction SilentlyContinue
        }
        return
    }

    'Install' {
        # Copies both scripts out of wherever they were authored into a stable
        # path, because a watchdog pointing at a session temp dir dies with it.
        if (-not (Test-Path $Home_)) { New-Item -ItemType Directory -Path $Home_ -Force | Out-Null }
        foreach ($n in 'start-conman.ps1', 'keep-conman.ps1') {
            $src = Join-Path (Split-Path $Self -Parent) $n
            if (-not (Test-Path $src)) { throw "Missing $src" }
            # Copy to a temp name first: replacing a file a running watchdog is
            # executing can fail, and a partial copy would break the next start.
            $tmp = (Join-Path $Home_ $n) + '.new'
            Copy-Item $src $tmp -Force
            Move-Item $tmp (Join-Path $Home_ $n) -Force
            Write-Host "installed $(Join-Path $Home_ $n)"
        }
        Write-Host "`nStart with:  powershell -ExecutionPolicy Bypass -File `"$Home_\keep-conman.ps1`" -Action Register" -ForegroundColor Green
        return
    }

    'Register' {
        if (-not (Test-Path $Home_)) { New-Item -ItemType Directory -Path $Home_ -Force | Out-Null }
        # A .cmd in the per-user Startup folder needs no elevation, unlike a
        # root-folder scheduled task. Hidden window so it does not flash a console.
        $cmd = "@echo off`r`nstart `"`" /min powershell.exe -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$Self`" -Action Watch`r"
        [IO.File]::WriteAllText($Launcher, $cmd)
        Write-Host "Startup launcher written:`n  $Launcher"
        & $PSCommandPath -Action Start -Distro $Distro -Repo $Repo
        return
    }

    'Unregister' {
        if (Test-Path $Launcher) { Remove-Item $Launcher -Force; Write-Host "removed $Launcher" }
        else { Write-Host 'no Startup launcher present' }
        return
    }

    'Start' {
        if (-not (Test-Path $Home_)) { New-Item -ItemType Directory -Path $Home_ -Force | Out-Null }

        # A named mutex, not a pid file, decides whether a watchdog exists: a
        # stale pid file after a crash would otherwise block every future start.
        $mutex = New-Object System.Threading.Mutex($false, 'Local\conman-keeper-watchdog')
        if ($mutex.WaitOne(0)) {
            $mutex.ReleaseMutex()
            $mutex.Dispose()
        } else {
            $mutex.Dispose()
            Write-Host 'Watchdog already running.' -ForegroundColor Yellow
            return
        }

        & $PSCommandPath -Action Stop 2>&1 | Out-Null

        $p = Start-Process -FilePath 'powershell.exe' `
            -ArgumentList @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-WindowStyle', 'Hidden', '-File', $Self, '-Action', 'Watch', '-Distro', $Distro, '-Repo', $Repo, '-IntervalSeconds', $IntervalSeconds) `
            -WindowStyle Hidden -PassThru
        [IO.File]::WriteAllText($WdPidFile, "$($p.Id)")
        Write-Host "watchdog started (pid $($p.Id)); log: $LogFile" -ForegroundColor Green
        return
    }

    'Watch' {
        if (-not (Test-Path $Home_)) { New-Item -ItemType Directory -Path $Home_ -Force | Out-Null }
        $mutex = New-Object System.Threading.Mutex($false, 'Local\conman-keeper-watchdog')
        if (-not $mutex.WaitOne(0)) { $mutex.Dispose(); Write-Log 'watchdog: another instance holds the mutex, exiting'; return }

        $keeper = $null
        $failures = 0
        Write-Log "watchdog: started (interval ${IntervalSeconds}s, grace $GraceCycles)"

        try {
            while ($true) {
                # 1. Keep one WSL process attached - this is what stops the VM
                #    being reaped. Restart it if it died.
                #
                # "sleep infinity", NOT bash -c 'while :; do sleep 30; done':
                # PowerShell's argument quoting splits the loop body, so the
                # keeper execs a truncated command and exits immediately. Measured
                # both ways - the loop variant exited within 6 s, this one stayed.
                if (-not $keeper -or $keeper.HasExited) {
                    $keeper = Start-Process -FilePath 'wsl.exe' `
                        -ArgumentList @('-d', $Distro, '-u', 'root', '--', 'sleep', 'infinity') `
                        -WindowStyle Hidden -PassThru
                    [IO.File]::WriteAllText($KpPidFile, "$($keeper.Id)")
                    Write-Log "keeper: attached (pid $($keeper.Id))"
                }

                # 2. Bring the stack back if the dashboard stopped answering.
                #    GraceCycles consecutive failures avoids a restart storm while
                #    a healthy container is mid-restart.
                $h = Get-Dashboard
                if ($h.StartsWith('200')) {
                    $failures = 0
                } else {
                    $failures++
                    Write-Log "dashboard: $h (failure $failures/$GraceCycles)"
                    if ($failures -ge $GraceCycles) {
                        Write-Log 'recovery: running start-conman.ps1'
                        try {
                            & $StartScript 2>&1 |
                                ForEach-Object { Write-Log "  start: $_" }
                        } catch {
                            Write-Log "recovery failed: $($_.Exception.Message)"
                        }
                        $failures = 0
                    }
                }

                Start-Sleep -Seconds $IntervalSeconds
            }
        } finally {
            Write-Log 'watchdog: exiting'
            $mutex.ReleaseMutex()
            $mutex.Dispose()
        }
        return
    }
}
