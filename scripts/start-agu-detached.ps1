<#
.SYNOPSIS
  以独立后台进程（脱离当前终端/IDE）启动 AGU 服务与公网反向隧道，支持 10 小时以上通宵无人值守。

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File .\scripts\start-agu-detached.ps1
  powershell -ExecutionPolicy Bypass -File .\scripts\start-agu-detached.ps1 -Restart
  powershell -ExecutionPolicy Bypass -File .\scripts\start-agu-detached.ps1 -NoTunnel
#>
param(
  [string]$DataDir = ".local",
  [string]$SshHost = "agu-relay",
  [int]$Port = 17890,
  [switch]$NoTunnel,
  [switch]$Restart
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $RepoRoot

$BinPath = Join-Path $RepoRoot "bin\agu.exe"
if (-not (Test-Path $BinPath)) {
  throw "未找到 $BinPath，请先构建 AGU。"
}

$LogDir = Join-Path $RepoRoot "$DataDir\logs"
New-Item -ItemType Directory -Force -Path $LogDir | Out-Null

if ($Restart) {
  & (Join-Path $PSScriptRoot "stop-agu.ps1") -DataDir $DataDir -SshHost $SshHost
  Start-Sleep -Milliseconds 600
}

# Refresh PATH so child agy / node / git / go tools are discoverable in detached sessions
$env:PATH = [System.Environment]::GetEnvironmentVariable("Path", "Machine") + ";" + [System.Environment]::GetEnvironmentVariable("Path", "User")

# 1. Start AGU server if not already healthy on loopback
$serverRunning = $false
try {
  $resp = Invoke-WebRequest -UseBasicParsing -Uri "http://127.0.0.1:$Port/api/health" -TimeoutSec 2
  if ($resp.StatusCode -eq 200) { $serverRunning = $true }
} catch {}

if ($serverRunning) {
  Write-Host "[AGU] 后端已在 http://127.0.0.1:$Port 运行中，跳过重复启动。"
} else {
  $srvOut = Join-Path $LogDir "agu-server.out.log"
  $srvErr = Join-Path $LogDir "agu-server.err.log"
  $p = Start-Process -FilePath $BinPath `
    -ArgumentList @("serve", "--lan", "--data-dir", $DataDir) `
    -WorkingDirectory $RepoRoot `
    -WindowStyle Hidden `
    -RedirectStandardOutput $srvOut `
    -RedirectStandardError $srvErr `
    -PassThru
  Set-Content -Path (Join-Path $LogDir "agu-server.pid") -Value $p.Id

  $ok = $false
  for ($i = 0; $i -lt 25; $i++) {
    Start-Sleep -Milliseconds 400
    try {
      $resp = Invoke-WebRequest -UseBasicParsing -Uri "http://127.0.0.1:$Port/api/health" -TimeoutSec 2
      if ($resp.StatusCode -eq 200) { $ok = $true; break }
    } catch {}
  }
  if (-not $ok) {
    throw "AGU 后端启动超时，请检查日志：$srvErr"
  }
  Write-Host "[AGU] 独立后台服务已启动 (PID=$($p.Id)) -> http://127.0.0.1:$Port"
}

# 2. Start reverse SSH tunnel if enabled and not already running
if (-not $NoTunnel) {
  $existingTunnel = Get-CimInstance Win32_Process -Filter "Name='powershell.exe'" |
    Where-Object { $_.CommandLine -like "*agu-tunnel.ps1*" }
  if ($existingTunnel) {
    Write-Host "[AGU] 公网反向隧道守护已在运行中 (PID=$(($existingTunnel | Select-Object -First 1).ProcessId))。"
  } else {
    $tunOut = Join-Path $LogDir "agu-tunnel.out.log"
    $tunErr = Join-Path $LogDir "agu-tunnel.err.log"
    $tp = Start-Process -FilePath "powershell.exe" `
      -ArgumentList @("-NoProfile", "-ExecutionPolicy", "Bypass", "-File", (Join-Path $PSScriptRoot "agu-tunnel.ps1"), "-SshHost", $SshHost, "-LocalPort", "$Port", "-RemotePort", "$Port") `
      -WorkingDirectory $RepoRoot `
      -WindowStyle Hidden `
      -RedirectStandardOutput $tunOut `
      -RedirectStandardError $tunErr `
      -PassThru
    Set-Content -Path (Join-Path $LogDir "agu-tunnel.pid") -Value $tp.Id
    Write-Host "[AGU] 公网反向隧道守护已启动 (PID=$($tp.Id)) -> $SshHost"
  }
}

Write-Host "[AGU] 日志目录：$LogDir"
Write-Host "[AGU] 停止命令：powershell -ExecutionPolicy Bypass -File .\scripts\stop-agu.ps1"
