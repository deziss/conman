<#
.SYNOPSIS
    One-time install of the containerd stack inside WSL that conman runs on.

.DESCRIPTION
    Idempotent. Safe to re-run; installed components are skipped, not reinstalled.
    Does what docs/windows-containerd/SETUP.md describes:

      1. ensure a WSL2 Ubuntu distro exists
      2. install nerdctl-full 2.4.3 (containerd + nerdctl + BuildKit + CNI + runc)
         with the release SHA256 verified BEFORE extraction (this lands in
         /usr/local as root - an unverified archive is how you get a rootkit)
      3. apt packages nerdctl's bridge networking needs (iptables, iproute2, uidmap)
      4. symlink /opt/cni/bin -> /usr/local/libexec/cni (tarball installs to the
         wrong dir for CNI's own lookup path)
      5. systemd units: enable containerd, create+enable buildkit, add the
         containerd ExecStartPost drop-in that creates /run/containerd/fifo
         (fresh tmpfs each VM start, and containerd does not mkdir it)
      6. /opt/conman-dev with a generated secrets .env (mode 600)

    No administrator rights needed. After this, run start-conman.ps1.

.EXAMPLE
    .\setup-windows.ps1
    .\setup-windows.ps1 -Distro Ubuntu-24.04
#>
[CmdletBinding()]
param(
    [string]$Distro = 'Ubuntu',
    [string]$NerdctlFullVersion = '2.4.3'
)

$ErrorActionPreference = 'Stop'

function ConvertTo-WslPath([string]$WindowsPath) {
    # Done in PowerShell, not wslpath: PowerShell eats backslashes in native
    # args, so wslpath receives "C:Users..." and reports a confusing "not found".
    $full = [IO.Path]::GetFullPath($WindowsPath)
    if ($full -notmatch '^[A-Za-z]:\\') { throw "Not a Windows path: $WindowsPath" }
    $drive = $full.Substring(0, 1).ToLowerInvariant()
    $rest = $full.Substring(2) -replace '\\', '/'
    $wsl = "/mnt/$drive$rest"
    if ($wsl -match "'") { throw "Path contains a quote, refusing: $wsl" }
    return $wsl
}

function Invoke-WslRoot([string]$Command) {
    # Commands travel as a FILE: PowerShell expands $vars and mangles quotes
    # inside `wsl -- bash -c "..."`, silently changing what bash receives.
    $tmp = Join-Path $env:TEMP 'conman-setup-cmd.sh'
    [IO.File]::WriteAllText($tmp, ($Command -replace "`r`n", "`n"))
    $p = ConvertTo-WslPath $tmp
    # nerdctl/apt write ordinary progress to stderr; with ErrorActionPreference
    # Stop PowerShell promotes any native stderr line into a terminating error.
    $prev = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        return (wsl -d $Distro -u root -- bash -c "tr -d '\r' < '$p' > /tmp/conman-setup-cmd.sh; exec bash -e /tmp/conman-setup-cmd.sh" 2>&1)
    } finally {
        $ErrorActionPreference = $prev
    }
}

# ---------------------------------------------------------------- 1. distro
Write-Host "==> [1/6] WSL distro '$Distro'" -ForegroundColor Cyan
# wsl.exe emits UTF-16 and PowerShell keeps the NUL bytes - always strip them
# before matching output.
$installed = ((wsl --list --quiet 2>$null) -replace "`0", '') -split "`r?`n" |
    Where-Object { $_.Trim() -like "$Distro*" }
if (-not $installed) {
    Write-Host "    not present - installing (no admin needed)"
    wsl --install -d $Distro --no-launch
    if ($LASTEXITCODE -ne 0) { throw "wsl --install failed with exit $LASTEXITCODE" }
    # First start runs the distro's own initialization.
    wsl -d $Distro -- true
}
$verLine = (((wsl -l -v) -replace "`0", '') | Where-Object { $_ -match "\b$([regex]::Escape($Distro))\b" })
Write-Host "    $(( $verLine | Out-String ).Trim())"
if ($verLine -notmatch '\s2\s*$') {
    throw "Distro '$Distro' is not WSL version 2 - containerd needs systemd + a VM. Convert with: wsl --set-version $Distro 2"
}
$systemd = ((wsl -d $Distro -u root -- systemctl is-system-running) -join '').Trim()
if ($systemd -notin @('running', 'degraded')) {
    throw "systemd is not active in $Distro (is-system-running=$systemd). Add [boot] systemd=true to /etc/wsl.conf, run 'wsl --shutdown', wait 15s, retry."
}
Write-Host "    systemd: $systemd" -ForegroundColor DarkGray

# --------------------------------------------------- 2. nerdctl-full stack
Write-Host "==> [2/6] containerd runtime stack (nerdctl-full $NerdctlFullVersion)" -ForegroundColor Cyan
$existing = ((wsl -d $Distro -u root -- containerd --version 2>$null) -join "`n")
if ($existing -match 'containerd') {
    Write-Host "    already installed: $(($existing -split "`n")[0])" -ForegroundColor DarkGray
} else {
    # $NerdctlFullVersion interpolates on the PowerShell side; the bash body is
    # single-quoted in the file so nothing else expands there.
    Invoke-WslRoot @"
set -e
V='$NerdctlFullVersion'
T="nerdctl-full-\$V-linux-amd64.tar.gz"
[ -f /tmp/\$T ] || curl -fL --retry 3 -o /tmp/\$T "https://github.com/containerd/nerdctl/releases/download/v\$V/\$T"
[ -f /tmp/SHA256SUMS ] || curl -fsSL -o /tmp/SHA256SUMS "https://github.com/containerd/nerdctl/releases/download/v\$V/SHA256SUMS"
cd /tmp && grep "\$T" SHA256SUMS | sha256sum --check
tar -C /usr/local -xzf /tmp/\$T
containerd --version | head -1
"@
}

# ------------------------------------------------------- 3. host packages
Write-Host "==> [3/6] host packages (iptables, iproute2, uidmap)" -ForegroundColor Cyan
Invoke-WslRoot @'
need=0
for p in iptables ip route uidmap; do command -v "$p" >/dev/null || need=1; done
if [ "$need" = 1 ]; then
  apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq iptables iproute2 uidmap
else
  echo "already present"
fi
'@

# --------------------------------------------------------- 4. CNI symlink
Write-Host "==> [4/6] CNI plugin dir" -ForegroundColor Cyan
Invoke-WslRoot @'
if [ ! -e /opt/cni/bin ]; then
  mkdir -p /opt/cni
  ln -sfn /usr/local/libexec/cni /opt/cni/bin
  echo "symlinked /opt/cni/bin -> /usr/local/libexec/cni"
else
  echo "present: $(ls /opt/cni/bin | wc -l) plugins"
fi
'@

# --------------------------------------------------------- 5. systemd units
Write-Host "==> [5/6] systemd units (containerd, buildkit, FIFO drop-in)" -ForegroundColor Cyan
Invoke-WslRoot @'
set -e
if [ ! -f /etc/systemd/system/buildkit.service ]; then
  cat >/etc/systemd/system/buildkit.service <<'UNIT'
[Unit]
Description=BuildKit
After=network.target

[Service]
ExecStart=/usr/local/bin/buildkitd

[Install]
WantedBy=multi-user.target
UNIT
fi
mkdir -p /etc/systemd/system/containerd.service.d
created=0
if [ ! -f /etc/systemd/system/containerd.service.d/fifo-dir.conf ]; then
  cat >/etc/systemd/system/containerd.service.d/fifo-dir.conf <<'DROPIN'
[Service]
# /run is a fresh tmpfs every boot and containerd never creates its exec FIFO
# directory; the conman agent opens FIFOs by host path and fails without it.
ExecStartPost=/bin/sh -c 'mkdir -p /run/containerd/fifo; chmod 700 /run/containerd/fifo'
DROPIN
  created=1
fi
systemctl daemon-reload
systemctl enable --now containerd buildkit
if [ "$created" = 1 ]; then
  # Restart once to apply the new drop-in. WARNING for anyone editing this:
  # restarting containerd recreates containerd.sock, and a *running* agent
  # container still holds the old socket inode - it then logs "connection
  # refused" forever. So restart the agent container whenever containerd
  # restarts (TROUBLESHOOTING.md#agent-logs-connection-refused-after-a-containerd-restart).
  systemctl restart containerd
  nerdctl --address /run/containerd/containerd.sock -n default restart conman-containerd-agent 2>/dev/null || true
fi
mkdir -p /run/containerd/fifo && chmod 700 /run/containerd/fifo
printf 'containerd=%s buildkit=%s\n' "$(systemctl is-active containerd)" "$(systemctl is-active buildkit)"
'@

# ----------------------------------------------------- 6. deploy dir + env
Write-Host "==> [6/6] /opt/conman-dev and secrets" -ForegroundColor Cyan
Invoke-WslRoot @'
set -e
mkdir -p /opt/conman-dev /var/lib/conman-agent/logs /var/lib/conman-agent/bin /var/lib/conman /var/lib/nerdctl /etc/cni/net.d
cd /opt/conman-dev
if [ ! -f .env ]; then
  cat >.env <<EOF
SECRET_KEY=$(openssl rand -hex 32)
MASTER_API_KEY=$(openssl rand -hex 32)
AGENT_TOKEN=$(openssl rand -hex 32)
ADMIN_PASSWORD=$(openssl rand -base64 24 | tr -d '/+=' | cut -c1-20)
ADMIN_EMAIL=admin@example.com
CONMAN_PORT=5173
EOF
  chmod 600 .env
  echo ".env generated (mode 600)"
else
  echo ".env already present - left untouched"
fi
'@

Write-Host "`nSetup complete. Next:" -ForegroundColor Green
Write-Host "  .\start-conman.ps1                 # start the stack, wait for the dashboard"
Write-Host "  .\keep-conman.ps1 -Action Register  # keep it up across reboots"
