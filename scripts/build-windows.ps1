param(
  [string]$Version = "dev"
)
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$env:CGO_ENABLED = "0"

# Desktop shell MUST use -H windowsgui so Windows launches it as a GUI
# subsystem app without allocating a console / terminal window.
go build -trimpath -ldflags "-s -w -H windowsgui -X main.version=$Version" -o bin\vane-desktop.exe ./cmd/vane-desktop

# Headless daemon intentionally keeps the console subsystem for CLI usage.
go build -trimpath -ldflags "-s -w -X main.version=$Version" -o bin\vane-daemon.exe ./cmd/vane-daemon

Write-Host "Built bin\vane-desktop.exe (GUI subsystem) and bin\vane-daemon.exe"
