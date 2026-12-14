# Build Talon's CLI and Wails settings UI on Windows.
# Usage:
#   .\deploy\build-windows.ps1
#   .\deploy\build-windows.ps1 -Wails C:\path\to\wails.exe
param(
  [string]$Wails = "wails"
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
  if (-not (Get-Command $Wails -ErrorAction SilentlyContinue)) {
    throw "wails not found: $Wails. Install it with: go install github.com/wailsapp/wails/v2/cmd/wails@latest"
  }

  Write-Host "==> go build -o talon.exe ./cmd/talon"
  go build -o talon.exe ./cmd/talon
  if ($LASTEXITCODE -ne 0) { throw "CLI build failed" }

  Write-Host "==> wails build -clean"
  Push-Location (Join-Path $root "cmd\talon-ui")
  try {
    & $Wails build -clean
    if ($LASTEXITCODE -ne 0) { throw "UI build failed" }
  } finally {
    Pop-Location
  }

  $ui = Join-Path $root "cmd\talon-ui\build\bin\talon-ui.exe"
  if (-not (Test-Path $ui)) { throw "UI binary missing: $ui" }
  Write-Host ""
  Write-Host "Built:"
  Write-Host "  $(Join-Path $root 'talon.exe')"
  Write-Host "  $ui"
} finally {
  Pop-Location
}