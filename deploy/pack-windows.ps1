# Talon Windows 分发包构建脚本
#
# 用法（在仓库根执行）：
#   powershell -ExecutionPolicy Bypass -File deploy\pack-windows.ps1
#   powershell -ExecutionPolicy Bypass -File deploy\pack-windows.ps1 -SkipBuild
#
# 产物：dist\talon-<version>-windows-amd64.zip
#   talon.exe                 节点/CLI 主程序
#   talond.exe                后台节点（GUI 子系统）
#   talon-ui.exe              设置界面
#   talon-version.json        版本信息（检查更新用）
#   install-windows.ps1       安装脚本（同目录，需同包分发）
#   uninstall-windows.ps1     卸载脚本
#   README.txt                安装说明
#   SHA256SUMS                包内每个文件的 sha256（talon update 校验用）
#
# SHA256SUMS 的格式是 `<sha256>  <文件名>`，覆盖除它自身以外的所有文件；
# `talon update` 会逐个比对，少一个或对不上都中止升级。
#
# 前置：talon.exe / talond.exe 在仓库根，talon-ui.exe 在 cmd\talon-ui\build\bin\

param(
  [switch]$SkipBuild
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
  $versionJson = Join-Path $root "deploy\talon-version.json"
  if (-not (Test-Path $versionJson)) { throw "缺少 deploy\talon-version.json" }
  $version = (Get-Content $versionJson -Raw | ConvertFrom-Json).version
  if (-not $version) { throw "talon-version.json 里没有 version 字段" }

  $cli = Join-Path $root "talon.exe"
  $daemon = Join-Path $root "talond.exe"
  $ui  = Join-Path $root "cmd\talon-ui\build\bin\talon-ui.exe"

  if (-not $SkipBuild) {
    Write-Host "==> go build -o talon.exe ./cmd/talon"
    & go build -o talon.exe ./cmd/talon
    if ($LASTEXITCODE -ne 0) { throw "CLI 构建失败" }

    # 后台节点用 GUI 子系统编译，登录自启时不弹控制台窗口。
    Write-Host "==> go build -ldflags `"-H windowsgui`" -o talond.exe ./cmd/talon"
    & go build -ldflags "-H windowsgui" -o talond.exe ./cmd/talon
    if ($LASTEXITCODE -ne 0) { throw "后台节点构建失败" }
  }

  foreach ($p in @($cli, $daemon, $ui)) {
    if (-not (Test-Path $p)) { throw "缺少产物：$p" }
  }

  $stage = Join-Path $root "dist\_stage-windows"
  if (Test-Path $stage) { Remove-Item $stage -Recurse -Force }
  New-Item -ItemType Directory -Path $stage -Force | Out-Null

  Copy-Item $cli $stage
  Copy-Item $daemon $stage
  Copy-Item $ui  $stage
  Copy-Item $versionJson $stage
  foreach ($name in @("install-windows.ps1", "uninstall-windows.ps1")) {
    $src = Join-Path $root "deploy\$name"
    if (-not (Test-Path $src)) { throw "缺少 deploy\$name" }
    # PowerShell 5.1 按 ANSI 解析无 BOM 的脚本，中文会乱码并炸出语法错误
    $bytes = [System.IO.File]::ReadAllBytes($src)
    if (-not ($bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF)) {
      throw "$name 缺少 UTF-8 BOM，PowerShell 5.1 会按 ANSI 解析导致乱码与语法错误"
    }
    Copy-Item $src $stage
  }

  $readme = @"
Talon $version · Windows x64 免安装包

一、安装（全新）
  1. 解压到任意目录（建议 C:\Programs\talon）
  2. 右键 PowerShell「以管理员身份运行」，cd 到解压目录，执行：
       powershell -ExecutionPolicy Bypass -File install-windows.ps1
  3. 按提示选择是否开机自启

二、升级
  优先用节点自带的 talon update（下载、校验、替换、重启全自动）：
       talon.exe update --check
       talon.exe update
  也可以在解压本安装包后手工升级（保留 config.toml 与 logs\）：
       powershell -ExecutionPolicy Bypass -File install-windows.ps1 -Upgrade
  -Upgrade 只替换 exe；失败会把 .bak 改回来，不会重写自启项。

三、安装后
  节点设置：  开始菜单「Talon」→「打开节点设置」，或 talon.exe ui --data-dir <安装目录>
  Hub 管理：  开始菜单「Talon」→「打开 Hub 管理」
  版本/自检： talon.exe doctor --data-dir <安装目录>

四、卸载
  先停止进程，再执行 uninstall-windows.ps1（会删自启项、快捷方式、程序目录）
  配置文件 config.toml 默认保留，加 -PurgeData 一并删除。

五、注意
  · 需要 Windows 10/11 或 Windows Server 2016+
  · talon.exe 是命令行工具（有控制台）；talond.exe 是后台节点（GUI 子系统，登录自启时
    ***不会有任何黑色窗口***），两者功能相同，日常自启用 talond.exe。
  · 设置界面依赖 WebView2（Win11 自带；Win10 可能需装
    https://developer.microsoft.com/microsoft-edge/webview2/ ）
  · 防火墙需放行节点对外端口（默认按配置）
  · SHA256SUMS 是升级校验文件，不要删。
"@
  Set-Content -Path (Join-Path $stage "README.txt") -Value $readme -Encoding UTF8

  # 包内每个文件一行 `<sha256>  <文件名>`，供 `talon update` 校验。SHA256SUMS
  # 自己不在清单里，避免自引用。
  $sumsPath = Join-Path $stage "SHA256SUMS"
  $lines = Get-ChildItem -Path $stage -File |
    Where-Object { $_.Name -ne "SHA256SUMS" } |
    Sort-Object Name |
    ForEach-Object {
      $hash = (Get-FileHash -Algorithm SHA256 -Path $_.FullName).Hash.ToLowerInvariant()
      "$hash  $($_.Name)"
    }
  [System.IO.File]::WriteAllText($sumsPath, (($lines -join "`n") + "`n"), (New-Object System.Text.UTF8Encoding($false)))
  Write-Host "==> SHA256SUMS"
  $lines | ForEach-Object { Write-Host "    $_" }

  $outDir = Join-Path $root "dist"
  New-Item -ItemType Directory -Path $outDir -Force | Out-Null
  $zip = Join-Path $outDir "talon-$version-windows-amd64.zip"
  if (Test-Path $zip) { Remove-Item $zip -Force }

  Compress-Archive -Path (Join-Path $stage "*") -DestinationPath $zip -CompressionLevel Optimal
  Remove-Item $stage -Recurse -Force

  $size = (Get-Item $zip).Length
  Write-Host ""
  Write-Host "产物：$zip"
  Write-Host ("大小：{0:N0} 字节（{1:N1} MB）" -f $size, ($size / 1MB))
} finally {
  Pop-Location
}
