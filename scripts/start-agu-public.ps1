<#
.SYNOPSIS
  一键启动 AGU 本地服务（局域网 + 本机）以及公网 HTTPS 反向隧道。
  请在 ~/.ssh/config 中配置对应的 SSH Host（默认 agu-relay），或通过 -SshHost 指定。
#>
param(
  [string]$SshHost = $(if ($env:AGU_SSH_HOST) { $env:AGU_SSH_HOST } else { "agu-relay" }),
  [string]$PublicUrl = $(if ($env:AGU_PUBLIC_URL) { $env:AGU_PUBLIC_URL } else { "" }),
  [string]$DataDir = ".local"
)

$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

if (-not (Get-Process -Name "agu" -ErrorAction SilentlyContinue)) {
  Write-Host "正在启动 AGU 服务端..."
  Start-Process -FilePath (Join-Path $root "bin\agu.exe") -ArgumentList @("serve", "--lan", "--data-dir", $DataDir) -WorkingDirectory $root -WindowStyle Minimized
  Start-Sleep -Seconds 2
} else {
  Write-Host "AGU 服务端已在运行中。"
}

if ($PublicUrl) {
  Write-Host "正在启动公网反向隧道 -> $PublicUrl (SSH Host: $SshHost) ..."
} else {
  Write-Host "正在启动公网反向隧道 -> SSH Host: $SshHost ..."
}
& (Join-Path $PSScriptRoot "agu-tunnel.ps1") -SshHost $SshHost
