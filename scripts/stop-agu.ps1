<#
.SYNOPSIS
  优雅停止独立后台运行的 AGU 服务与公网反向隧道进程。
#>
param(
  [string]$DataDir = ".local",
  [string]$SshHost = "agu-relay"
)

$ErrorActionPreference = "Continue"
$RepoRoot = Split-Path -Parent $PSScriptRoot
$LogDir = Join-Path $RepoRoot "$DataDir\logs"

# Stop tunnel watchdog scripts first
Get-CimInstance Win32_Process -Filter "Name='powershell.exe'" |
  Where-Object { $_.CommandLine -like "*agu-tunnel.ps1*" } |
  ForEach-Object {
    Write-Host "[AGU] 停止隧道守护 PID=$($_.ProcessId)"
    Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue
  }

# Stop reverse ssh tunnel targeting SshHost
Get-CimInstance Win32_Process -Filter "Name='ssh.exe'" |
  Where-Object { $_.CommandLine -like "*17890*" -and $_.CommandLine -like "*$SshHost*" } |
  ForEach-Object {
    Write-Host "[AGU] 停止 SSH 隧道 PID=$($_.ProcessId)"
    Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue
  }

# Stop AGU server process(es)
Get-CimInstance Win32_Process -Filter "Name='agu.exe'" |
  Where-Object { $_.CommandLine -like "*serve*" } |
  ForEach-Object {
    Write-Host "[AGU] 停止 AGU 服务 PID=$($_.ProcessId)"
    Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue
  }

foreach ($f in @("agu-server.pid", "agu-tunnel.pid")) {
  $p = Join-Path $LogDir $f
  if (Test-Path $p) { Remove-Item -Force $p -ErrorAction SilentlyContinue }
}
Write-Host "[AGU] 已停止完成。"
