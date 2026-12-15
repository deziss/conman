<#
.SYNOPSIS
    Removes the conman-on-WSL-containerd installation.

.DESCRIPTION
    Removes, in order:

      1. watchdog + keeper processes and the per-user Startup launcher
      2. %LOCALAPPDATA%\conman (installed script copies, logs, pid files)
      3. the two conman containers (and the compose network)
      4. optionally (-Purge) the data volume and conman images, including the
         locally built agent image
      5. optionally (-RemoveDistro) the whole WSL distro — this destroys
         everything installed inside it, including containerd

    With no switches the engine stack (containerd, nerdctl, BuildKit) stays
    installed inside the distro; add -RemoveStack to stop/disable the services
    and remove /opt/conman-dev without deleting the distro.

    Asks for confirmation before deleting anything. -Force skips the prompt.

.EXAMPLE
    .\uninstall.ps1
    .\uninstall.ps1 -RemoveStack -Purge
#>
[CmdletBinding()]
param(
    [string]$Distro = 'Ubuntu',
    [switch]$RemoveStack,   # stop/disable services and delete /opt/conman-dev
    [switch]$Purge,         # also remove volumes and conman images
    [switch]$RemoveDistro,  # also unregister the WSL distro itself
    [switch]$Force
)

$ErrorActionPreference = 'Continue'
$InstallDir = Join-Path $env:LOCALAPPDATA 'conman'
$Startup = Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs\Startup\conman-keeper.cmd'

$plan = @('watchdog + keeper processes', 'Startup launcher', "$InstallDir", 'conman containers')
if ($Purge)        { $plan += 'data volume + conman images' }
if ($RemoveStack)  { $plan += 'containerd/buildkit services + /opt/conman-dev' }
if ($RemoveDistro) { $plan += "WSL distro '$Distro' (everything inside it)" }

Write-Host 'This will remove:' -ForegroundColor Yellow
$plan | ForEach-Object { Write-Host "  - $_" -ForegroundColor Yellow }
if (-not $Force) {
    $answer = Read-Host 'Type yes to continue'
    if ($answer -ne 'yes') { Write-Host 'Aborted, nothing removed.'; exit 0 }
}

# ------------------------------------------------- 1. watchdog / keeper
Write-Host "`n==> watchdog + keeper" -ForegroundColor Cyan
foreach ($f in 'watchdog', 'keeper') {
    $pidFile = Join-Path $InstallDir "$f.pid"
    if (Test-Path $pidFile) {
        $procId = (Get-Content $pidFile | Select-Object -First 1)
        if ($procId -and (Get-Process -Id $procId -ErrorAction SilentlyContinue)) {
            Stop-Process -Id $procId -Force
            Write-Host "    stopped $f (pid $procId)"
        }
        Remove-Item $pidFile -Force -ErrorAction SilentlyContinue
    }
}
if (Test-Path $Startup) { Remove-Item $Startup -Force; Write-Host "    removed $Startup" }
if (Test-Path $InstallDir) { Remove-Item $InstallDir -Recurse -Force; Write-Host "    removed $InstallDir" }

# -------------------------------------------------------- 2. containers
function Invoke-WslRoot([string]$Command) {
    $tmp = Join-Path $env:TEMP 'conman-uninstall-cmd.sh'
    [IO.File]::WriteAllText($tmp, ($Command -replace "`r`n", "`n"))
    $full = [IO.Path]::GetFullPath($tmp)
    $wsl = "/mnt/{0}{1}" -f $full.Substring(0, 1).ToLowerInvariant(), ($full.Substring(2) -replace '\\', '/')
    return (wsl -d $Distro -u root -- bash -c "tr -d '\r' < '$wsl' > /tmp/conman-uninstall-cmd.sh; exec bash /tmp/conman-uninstall-cmd.sh" 2>&1)
}

Write-Host "`n==> containers" -ForegroundColor Cyan
$Cd = 'nerdctl --address /run/containerd/containerd.sock -n default'
$distroPresent = ((wsl -l --quiet 2>$null) -replace "`0", '') -split "`r?`n" | Where-Object { $_.Trim() -like "$Distro*" }
if ($distroPresent) {
    Invoke-WslRoot "if [ -f /opt/conman-dev/docker-compose.containerd.yml ]; then cd /opt/conman-dev && $Cd compose -f docker-compose.containerd.yml down $(if ($Purge) { '-v' }) 2>&1 | tail -3; else $Cd rm -f conman-server conman-containerd-agent 2>&1 | tail -2; fi"
    if ($Purge) {
        Invoke-WslRoot @"
$Cd volume rm conman-dev_conman_data 2>/dev/null || true
for i in conman-agent:resolver-fix ghcr.io/deziss/conman-server:latest; do $Cd rmi \$i 2>/dev/null || true; done
$Cd network rm conman-dev_cm-net 2>/dev/null || true
echo 'images/volumes removed'
"@
    }
} else {
    Write-Host "    distro '$Distro' not installed - nothing to stop" -ForegroundColor DarkGray
}

# ------------------------------------------------------- 3. stack removal
if ($RemoveStack -and -not $RemoveDistro) {
    Write-Host "`n==> engine stack" -ForegroundColor Cyan
    Invoke-WslRoot @'
systemctl disable --now containerd buildkit 2>&1 | tail -2
rm -f /etc/systemd/system/buildkit.service
rm -rf /etc/systemd/system/containerd.service.d
systemctl daemon-reload
rm -rf /opt/conman-dev /var/lib/conman-agent /var/lib/conman
echo "services disabled, /opt/conman-dev and agent state dirs removed"
echo "left installed: /usr/local binaries (containerd, nerdctl, buildkit, runc, CNI)"
'@
}

# ------------------------------------------------------------ 4. distro
if ($RemoveDistro) {
    Write-Host "`n==> WSL distro" -ForegroundColor Cyan
    wsl --unregister $Distro
    Write-Host "    distro '$Distro' unregistered (its ext4 disk is deleted)"
}

Write-Host "`nDone." -ForegroundColor Green
if (-not $RemoveStack -and -not $RemoveDistro) {
    Write-Host 'containerd/nerdctl remain installed inside the distro; run with -RemoveStack (or -RemoveDistro) to remove them too.' -ForegroundColor DarkGray
}
