<#
.SYNOPSIS
  AGU 公网反向隧道守护脚本（基于 Windows 内置 OpenSSH，零额外端口、零杀软误报，断线自动重连）。

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File .\scripts\agu-tunnel.ps1
  powershell -ExecutionPolicy Bypass -File .\scripts\agu-tunnel.ps1 -SshHost agu-relay -LocalPort 17890 -RemotePort 17890
#>
param(
  [string]$SshHost = "agu-relay",
  [int]$LocalPort = 17890,
  [int]$RemotePort = 17890
)

$ErrorActionPreference = "Continue"
$backoff = 2

Write-Host ("[{0}] AGU 反向隧道守护启动: 127.0.0.1:{1} -> {2} (127.0.0.1:{3})" -f (Get-Date -Format "HH:mm:ss"), $LocalPort, $SshHost, $RemotePort)

while ($true) {
  $started = Get-Date
  Write-Host ("[{0}] 正在建立 SSH 反向隧道 -> {1} ..." -f ($started.ToString("HH:mm:ss")), $SshHost)

  & ssh.exe `
    -o BatchMode=yes `
    -o ExitOnForwardFailure=yes `
    -o ServerAliveInterval=10 `
    -o ServerAliveCountMax=2 `
    -o TCPKeepAlive=yes `
    -o ConnectTimeout=10 `
    -o Compression=no `
    -N `
    -R ("127.0.0.1:{0}:127.0.0.1:{1}" -f $RemotePort, $LocalPort) `
    $SshHost

  $code = $LASTEXITCODE
  $elapsed = ((Get-Date) - $started).TotalSeconds
  if ($elapsed -ge 30) {
    $backoff = 2
  } else {
    $backoff = [Math]::Min($backoff * 2, 15)
  }
  Write-Host ("[{0}] 隧道断开 (exit={1}, 持续 {2:N0}s)，{3} 秒后自动重连..." -f (Get-Date -Format "HH:mm:ss"), $code, $elapsed, $backoff)
  Start-Sleep -Seconds $backoff
}
