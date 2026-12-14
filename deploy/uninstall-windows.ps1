# Talon Windows 卸载脚本
#
# 用法：
#   powershell -ExecutionPolicy Bypass -File uninstall-windows.ps1
#   powershell -ExecutionPolicy Bypass -File uninstall-windows.ps1 -PurgeData   # 连配置一起删
#
# 行为：停进程 → 删自启 → 删快捷方式 → 删程序目录（-PurgeData 时连 config.toml 一起）

param(
  [string]$InstallDir = "C:\Programs\talon",
  [switch]$PurgeData
)

$ErrorActionPreference = "Continue"

function Say($msg) { Write-Host $msg }

Say ("卸载目录：{0}" -f $InstallDir)

# ---- 停进程 ----
$procs = Get-CimInstance Win32_Process -Filter "Name='talon.exe' OR Name='talond.exe' OR Name='talon-ui.exe'" -ErrorAction SilentlyContinue |
  Where-Object { $_.ExecutablePath -and $_.ExecutablePath.StartsWith($InstallDir, [StringComparison]::OrdinalIgnoreCase) }
if ($procs) {
  Say "停止正在运行的 Talon…"
  $procs | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  Start-Sleep -Seconds 2
}

# ---- 删自启 ----
$runKey = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Run"
if (Get-ItemProperty -Path $runKey -Name "TalonNode" -ErrorAction SilentlyContinue) {
  Remove-ItemProperty -Path $runKey -Name "TalonNode" -ErrorAction SilentlyContinue
  Say "  已清除登录自启 TalonNode"
}

# ---- 删计划任务（如果曾经注册过）----
schtasks /End /TN "TalonNode" 2>$null | Out-Null
schtasks /Delete /TN "TalonNode" /F 2>$null | Out-Null
schtasks /Delete /TN "Talon Hub" /F 2>$null | Out-Null

# ---- 删快捷方式 ----
$startMenu = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs\Talon"
if (Test-Path $startMenu) {
  Remove-Item $startMenu -Recurse -Force
  Say "  已删除开始菜单快捷方式"
}

# ---- 删目录 ----
if (Test-Path $InstallDir) {
  if ($PurgeData) {
    Remove-Item $InstallDir -Recurse -Force
    Say "  已删除程序目录与配置"
  } else {
    # 保留 config.toml 与 logs/
    Get-ChildItem $InstallDir -Force | Where-Object {
      $_.Name -notin @("config.toml", "logs")
    } | Remove-Item -Recurse -Force -ErrorAction SilentlyContinue
    Say ("  已删除程序文件，保留配置与日志：{0}" -f $InstallDir)
    Say "  如需彻底删除，加 -PurgeData 重跑。"
  }
} else {
  Say "  目录不存在，跳过"
}

Say ""
Say "卸载完成。"
