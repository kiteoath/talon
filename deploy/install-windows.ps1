# Talon Windows 安装 / 升级脚本
#
# 用法（PowerShell，建议管理员）：
#   powershell -ExecutionPolicy Bypass -File install-windows.ps1
#   powershell -ExecutionPolicy Bypass -File install-windows.ps1 -InstallDir "D:\Talon" -NoAutostart
#   powershell -ExecutionPolicy Bypass -File install-windows.ps1 -Pair 'XXXX-XXXX'
#   powershell -ExecutionPolicy Bypass -File install-windows.ps1 -Pair 'XXXX-XXXX' -Hub "https://dashboard.kites.zone/talon-hub" -Name "my-node"
#   powershell -ExecutionPolicy Bypass -File install-windows.ps1 -Upgrade
#   powershell -ExecutionPolicy Bypass -File install-windows.ps1 -Upgrade -Pair 'XXXX-XXXX'
#
# 全新安装：
#   1. 把当前目录的 talon.exe / talond.exe / talon-ui.exe / talon-version.json 复制到安装目录
#   2. 可选写 HKCU Run 实现登录自启（不需要管理员）
#   3. 创建开始菜单快捷方式
#   4. 生成 uninstall-windows.ps1 的副本到安装目录
#   5. 给了 -Pair 时，用配对码换发本机专属令牌、写入 config.toml，并拉起 talond.exe node
#
# 升级（-Upgrade）：
#   · 保留 config.toml 与 logs\，只替换 exe / talon-version.json
#   · 旧文件先改名为 .bak，任一步失败就全部改回去
#   · 默认不动自启项；只有显式传 -Autostart 才重写
#   · 不重建快捷方式
#   · 可叠加 -Pair：替换完 exe 后用新码重新配对，更新 config.toml 的 hub/token/name，其它键保留
#
# 幂等：重复执行会覆盖程序文件，不动 config.toml（-Pair 除外）与 logs/

param(
  [string]$InstallDir = "C:\Programs\talon",
  [string]$Pair = "",
  [string]$Hub = "",
  [string]$Name = "",
  [switch]$NoAutostart,
  [switch]$Autostart,
  [switch]$Upgrade
)

$ErrorActionPreference = "Stop"
$src = $PSScriptRoot

function Say($msg) { Write-Host $msg }
function Fail($msg) { Write-Host "错误：$msg" -ForegroundColor Red; exit 1 }

# 只读取 config.toml 里的一个字符串键。节点自己负责写配置，这里只做校验和
# 读取已有 hub；不手工拼 TOML。兼容 Notepad 写出的 UTF-8 BOM。
function Get-ConfigValue {
  param([string]$Path, [string]$Key)
  if (-not (Test-Path -LiteralPath $Path)) { return "" }
  try {
    $text = [System.IO.File]::ReadAllText($Path)
  } catch {
    return ""
  }
  $text = $text.TrimStart([char]0xFEFF)
  $m = [regex]::Match($text, '(?m)^[ \t]*' + [regex]::Escape($Key) + '[ \t]*=[ \t]*"([^"]*)"')
  if ($m.Success) { return $m.Groups[1].Value }
  return ""
}

# 日志里即使出现令牌也只保留前缀，绝不把完整值带到控制台。
function Protect-SecretText {
  param([string]$Text)
  if (-not $Text) { return $Text }
  return [regex]::Replace($Text, 'tln_[A-Za-z0-9_-]+', 'tln_***')
}

# -Hub 缺省时读已有 config.toml 的 hub；都没有才用公网默认值。
function Resolve-PairHub {
  param([string]$InstallDir, [string]$Explicit)
  $h = $Explicit.Trim()
  if ($h -ne "") { return $h }
  $saved = Get-ConfigValue (Join-Path $InstallDir "config.toml") "hub"
  if ($saved -ne "") { return $saved }
  return "https://dashboard.kites.zone/talon-hub"
}

function Get-PairErrorDetail {
  param([string]$OutLog, [string]$ErrLog, [string]$LogText)
  $parts = New-Object System.Collections.Generic.List[string]
  foreach ($p in @($ErrLog, $OutLog)) {
    if (Test-Path -LiteralPath $p) {
      $line = Get-Content -LiteralPath $p -ErrorAction SilentlyContinue |
        Where-Object { $_.Trim() -ne "" } | Select-Object -Last 1
      if ($line) { $parts.Add($line.Trim()) }
    }
  }
  if ($LogText) {
    $line = ($LogText -split "`r?`n") |
      Where-Object { $_ -match 'connection ended:|dial |HTTP 401|HTTP 403|authentication rejected|cannot save the dedicated token|cannot write config\.toml' } |
      Select-Object -Last 1
    if ($line) { $parts.Add($line.Trim()) }
  }
  return (Protect-SecretText ($parts -join " | "))
}

# 读取日志文件在本次配对期间新追加的部分，避免上次失败的旧错误干扰判断。
function Get-NewLogText {
  param([string]$LogsDir, [string]$BaselinePath, [long]$BaselineLength)
  if (-not (Test-Path -LiteralPath $LogsDir)) { return "" }
  $logFile = Get-ChildItem -LiteralPath $LogsDir -Filter "talon-*.log" -File -ErrorAction SilentlyContinue |
    Sort-Object LastWriteTime -Descending | Select-Object -First 1
  if (-not $logFile) { return "" }
  if ($BaselinePath -eq $logFile.FullName -and $logFile.Length -ge $BaselineLength) {
    try {
      $fs = [System.IO.File]::Open($logFile.FullName, [System.IO.FileMode]::Open,
        [System.IO.FileAccess]::Read, [System.IO.FileShare]::ReadWrite)
      try {
        [void]$fs.Seek($BaselineLength, [System.IO.SeekOrigin]::Begin)
        $reader = New-Object System.IO.StreamReader($fs)
        return $reader.ReadToEnd()
      } finally {
        $fs.Dispose()
      }
    } catch {
      return ""
    }
  }
  return (Get-Content -LiteralPath $logFile.FullName -Raw -ErrorAction SilentlyContinue)
}

# 用节点自己的 --pair 走配对握手。节点会自己写 config.toml（hub/token/node_id/name），
# 脚本只负责传参和轮询确认，绝不自己发 HTTP /pair，也不手工拼 TOML。
# 返回新令牌；失败返回 $null。失败时不删除任何已安装文件。
function Invoke-TalonPairing {
  param(
    [string]$InstallDir,
    [string]$Code,
    [string]$Hub,
    [string]$NodeName
  )

  $talon = Join-Path $InstallDir "talon.exe"
  $configPath = Join-Path $InstallDir "config.toml"
  $logsDir = Join-Path $InstallDir "logs"
  $tmpDir = Join-Path $InstallDir "tmp"
  foreach ($d in @($logsDir, $tmpDir)) {
    if (-not (Test-Path -LiteralPath $d)) { New-Item -ItemType Directory -Path $d -Force | Out-Null }
  }

  # 升级场景下 config.toml 里已有旧 token；轮询必须确认令牌被换发，
  # 否则会把旧令牌误判成配对成功。
  $beforeToken = Get-ConfigValue $configPath "token"
  $stamp = "{0}-{1}" -f (Get-Date -Format "yyyyMMdd-HHmmss-fff"), ([guid]::NewGuid().ToString("N").Substring(0, 8))
  $outLog = Join-Path $tmpDir "pair-$stamp.out.log"
  $errLog = Join-Path $tmpDir "pair-$stamp.err.log"

  # 记录现有节点日志末尾，成功后只分析本次新增内容。
  $logBaselinePath = ""
  $logBaselineLength = 0
  if (Test-Path -LiteralPath $logsDir) {
    $baselineFile = Get-ChildItem -LiteralPath $logsDir -Filter "talon-*.log" -File -ErrorAction SilentlyContinue |
      Sort-Object LastWriteTime -Descending | Select-Object -First 1
    if ($baselineFile) {
      $logBaselinePath = $baselineFile.FullName
      $logBaselineLength = $baselineFile.Length
    }
  }

  Say "正在用配对码连接 Hub（最多等 45 秒）…"
  Say ("  配对 Hub：{0}" -f $Hub)

  $pairArgs = @("node", "--data-dir", ('"{0}"' -f $InstallDir), "--pair", $Code)
  # 节点连哪个 Hub 由 config.toml 的 hub 决定；刚安装还没有配置时，
  # 必须把解析出的地址一并传给节点，否则它会停在「待配置」。
  if ($Hub) { $pairArgs += @("--hub", ('"{0}"' -f $Hub)) }
  if ($NodeName) { $pairArgs += @("--name", ('"{0}"' -f $NodeName)) }

  try {
    $proc = Start-Process -FilePath $talon -ArgumentList $pairArgs -PassThru -WindowStyle Hidden `
      -RedirectStandardOutput $outLog -RedirectStandardError $errLog -ErrorAction Stop
  } catch {
    Say ("错误：无法启动配对进程 {0}：{1}" -f $talon, $_.Exception.Message)
    Say ("  已安装的文件保留在 {0}，不会删除。" -f $InstallDir)
    return $null
  }

  $deadline = (Get-Date).AddSeconds(45)
  $token = ""
  $ok = $false
  while ((Get-Date) -lt $deadline) {
    Start-Sleep -Seconds 1
    $token = Get-ConfigValue $configPath "token"
    if ($token -and $token -ne $beforeToken) { $ok = $true; break }
    if ($proc.HasExited) {
      # 进程可能刚写完 config.toml 就退出，再读一次再判失败。
      $token = Get-ConfigValue $configPath "token"
      if ($token -and $token -ne $beforeToken) { $ok = $true }
      break
    }
  }

  # 临时配对进程只用于换令牌；成功或失败都不能让它继续常驻。
  if (-not $proc.HasExited) {
    Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
    try { $proc.WaitForExit(3000) | Out-Null } catch {}
  }

  $logText = Get-NewLogText -LogsDir $logsDir -BaselinePath $logBaselinePath -BaselineLength $logBaselineLength
  $errText = ""
  if (Test-Path -LiteralPath $errLog) { $errText = (Get-Content -LiteralPath $errLog -Raw -ErrorAction SilentlyContinue) }
  $detail = Get-PairErrorDetail -OutLog $outLog -ErrLog $errLog -LogText $logText
  $allText = "$logText`n$errText"

  $configWriteFailed = ($allText -match 'cannot save the dedicated token|cannot write config\.toml')
  $invalidCode = ($allText -match 'authentication rejected|HTTP 401|HTTP 403')

  if ($ok) {
    # 令牌出现还不够：节点必须同时落盘 hub 与 name，才说明整份配置写成功。
    $cfgHub = Get-ConfigValue $configPath "hub"
    $cfgName = Get-ConfigValue $configPath "name"
    if (-not $cfgHub -or -not $cfgName) {
      Say "错误：配对握手成功，但节点写入 config.toml 失败。"
      Say "  Hub 可能已为该节点登记新令牌，本机却没有完整保存。"
      Say "  请到 Hub 管理页删除该节点或重置令牌后重试。"
      Say ("  已安装的文件保留在 {0}，不会删除。" -f $InstallDir)
      return $null
    }

    $shown = $token.Substring(0, [Math]::Min(10, $token.Length)) + "…"
    Say ("配对成功，已换发本机专属令牌（{0}），并写入 config.toml。" -f $shown)
    Remove-Item -LiteralPath $outLog, $errLog -Force -ErrorAction SilentlyContinue
    return $token
  }

  if ($configWriteFailed) {
    Say "错误：配对握手成功，但节点写入 config.toml 失败。"
    Say "  Hub 可能已为该节点登记新令牌，本机却没有保存。"
    Say "  请到 Hub 管理页删除该节点或重置令牌后重试。"
    if ($detail) { Say ("  详细信息：{0}" -f $detail) }
  } elseif ($invalidCode) {
    Say "错误：配对码无效或已过期。"
    Say "  可重跑本脚本并加 -Pair <新的配对码>，或打开「节点设置」手工填写。"
    if ($detail) { Say ("  详细信息：{0}" -f $detail) }
  } else {
    Say ("错误：无法连接 Hub：{0}" -f $Hub)
    if ($detail) { Say ("  详细信息：{0}" -f $detail) }
    Say "  可检查网络与 Hub 地址后重跑 -Pair，或打开「节点设置」手工填写。"
  }
  Say ("  已安装的文件保留在 {0}，不会删除。" -f $InstallDir)
  return $null
}

# 配对成功后拉起常驻节点；进程立刻退出也算启动失败，要明确报错并返回非 0。
function Start-TalonNode {
  param([string]$InstallDir)
  $daemon = Join-Path $InstallDir "talond.exe"
  if (-not (Test-Path -LiteralPath $daemon)) {
    Say ("错误：找不到后台节点 {0}，无法启动。" -f $daemon)
    return $false
  }
  $logsDir = Join-Path $InstallDir "logs"
  if (-not (Test-Path -LiteralPath $logsDir)) { New-Item -ItemType Directory -Path $logsDir -Force | Out-Null }
  $nodeOut = Join-Path $logsDir "node-start.out.log"
  $nodeErr = Join-Path $logsDir "node-start.err.log"
  try {
    # 重定向 stdio，避免常驻进程继承安装器的控制台/管道句柄。
    $nodeProc = Start-Process -FilePath $daemon -ArgumentList @("node", "--data-dir", ('"{0}"' -f $InstallDir)) `
      -PassThru -WindowStyle Hidden -RedirectStandardOutput $nodeOut -RedirectStandardError $nodeErr -ErrorAction Stop
  } catch {
    Say ("错误：后台节点启动失败：{0}" -f $_.Exception.Message)
    return $false
  }
  Start-Sleep -Seconds 2
  if ($nodeProc.HasExited) {
    Say ("错误：后台节点启动后立即退出（退出码 {0}）。" -f $nodeProc.ExitCode)
    $reason = ""
    if (Test-Path -LiteralPath $nodeErr) {
      $reason = Get-Content -LiteralPath $nodeErr -ErrorAction SilentlyContinue |
        Where-Object { $_.Trim() -ne "" } | Select-Object -Last 1
    }
    if ($reason) { Say ("  详细信息：{0}" -f (Protect-SecretText $reason.Trim())) }
    Say ("  可手动运行：`"{0}`" node --data-dir `"{1}`" 查看原因。" -f $daemon, $InstallDir)
    return $false
  }
  Say ("节点已启动（PID {0}）。" -f $nodeProc.Id)
  return $true
}

function Start-PairingAndNode {
  param([string]$InstallDir, [string]$Code)
  $resolvedHub = Resolve-PairHub -InstallDir $InstallDir -Explicit $Hub
  $nodeName = $Name.Trim()
  if ($nodeName -eq "") {
    $nodeName = $env:COMPUTERNAME
    if (-not $nodeName) { $nodeName = [System.Environment]::MachineName }
  }
  $token = Invoke-TalonPairing -InstallDir $InstallDir -Code $Code -Hub $resolvedHub -NodeName $nodeName
  if (-not $token) { return $false }
  if (-not (Start-TalonNode -InstallDir $InstallDir)) { return $false }
  Say ("  Hub：{0}" -f $resolvedHub)
  Say ("  节点名：{0}" -f $nodeName)
  return $true
}

# ---- 配对码格式校验：必须在任何安装动作之前 ----
$Pair = $Pair.Trim()
if ($Pair -ne "") {
  if ($Pair -notmatch '^[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}$') {
    Fail ("配对码格式非法：{0}（应为 XXXX-XXXX，由 0-9/A-F 组成）。未做任何安装。" -f $Pair)
  }
  $Pair = $Pair.ToUpperInvariant()
}

# ---- 前置检查 ----
foreach ($fileName in @("talon.exe", "talond.exe", "talon-ui.exe", "talon-version.json")) {
  if (-not (Test-Path (Join-Path $src $fileName))) {
    Fail "安装包不完整，缺少 $fileName（请确认所有文件解压在同一目录）"
  }
}

$isAdmin = ([Security.Principal.WindowsPrincipal] [Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole(
  [Security.Principal.WindowsBuiltInRole]::Administrator)
Say ("模式：{0}" -f $(if ($Upgrade) { "升级（保留配置与日志）" } else { "全新安装" }))
Say ("安装目录：{0}" -f $InstallDir)
Say ("管理员权限：{0}" -f $(if ($isAdmin) { "是" } else { "否" }))

if ($Upgrade) {
  if (-not (Test-Path (Join-Path $InstallDir "talon.exe"))) {
    Fail "找不到 $InstallDir\talon.exe；这是全新安装目录，请去掉 -Upgrade"
  }
} else {
  # ---- 建目录 ----
  if (-not (Test-Path $InstallDir)) {
    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
  }
  foreach ($sub in @("logs", "tmp")) {
    $p = Join-Path $InstallDir $sub
    if (-not (Test-Path $p)) { New-Item -ItemType Directory -Path $p -Force | Out-Null }
  }
}

# ---- 停掉正在运行的实例（覆盖二进制前必须停）----
$running = Get-CimInstance Win32_Process -ErrorAction SilentlyContinue |
  Where-Object {
    $_.ExecutablePath -and
    (@("talon.exe", "talond.exe", "talon-ui.exe") -contains $_.Name.ToLowerInvariant()) -and
    $_.ExecutablePath.StartsWith($InstallDir, [StringComparison]::OrdinalIgnoreCase)
  }
if ($running) {
  Say "检测到正在运行的 Talon，先停止…"
  $running | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  Start-Sleep -Seconds 2
}

if ($Upgrade) {
  # ---- 升级：备份 → 替换 → 失败回滚 ----
  $names = @("talon.exe", "talond.exe", "talon-ui.exe", "talon-version.json")
  $actions = @()
  try {
    foreach ($fileName in $names) {
      $target = Join-Path $InstallDir $fileName
      $backup = "$target.bak"
      $hadOld = Test-Path $target
      if ($hadOld) {
        if (Test-Path $backup) { Remove-Item $backup -Force }
        Move-Item -LiteralPath $target -Destination $backup -Force
      }
      $actions += [pscustomobject]@{ Target = $target; Backup = $backup; HadOld = $hadOld }
      Copy-Item -LiteralPath (Join-Path $src $fileName) -Destination $target -Force
      Say ("  已升级 {0}" -f $fileName)
    }
  } catch {
    $reason = $_.Exception.Message
    Say "升级失败，开始回滚…"
    for ($i = $actions.Count - 1; $i -ge 0; $i--) {
      $a = $actions[$i]
      if (Test-Path -LiteralPath $a.Target) { Remove-Item -LiteralPath $a.Target -Force -ErrorAction SilentlyContinue }
      if ($a.HadOld -and (Test-Path -LiteralPath $a.Backup)) {
        Move-Item -LiteralPath $a.Backup -Destination $a.Target -Force -ErrorAction SilentlyContinue
      }
    }
    Fail "升级失败，已回滚旧文件：$reason"
  }
  foreach ($a in $actions) {
    if ($a.HadOld -and (Test-Path -LiteralPath $a.Backup)) {
      Remove-Item -LiteralPath $a.Backup -Force -ErrorAction SilentlyContinue
    }
  }

  # 自启项默认原样保留；只有显式 -Autostart 才重写。
  $daemon = Join-Path $InstallDir "talond.exe"
  $runKey = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Run"
  $nodeCmd = '"{0}" node --data-dir "{1}"' -f $daemon, $InstallDir
  if ($Autostart) {
    New-Item -Path $runKey -Force | Out-Null
    Set-ItemProperty -Path $runKey -Name "TalonNode" -Value $nodeCmd
    Say "  已重写登录自启：HKCU Run\TalonNode"
  } else {
    Say "  自启项未改动（需要重写时加 -Autostart）"
  }

  Say ""
  if ($Pair -ne "") {
    Say "正在用新的配对码更新节点配置…"
    if (-not (Start-PairingAndNode -InstallDir $InstallDir -Code $Pair)) { exit 1 }
    Say "升级完成：exe 已替换，config.toml 的 hub/token/name 已更新，其它键保留。"
    Say ("  程序目录：{0}" -f $InstallDir)
    exit 0
  }

  Say "升级完成。config.toml 与 logs\ 未改动。"
  Say ("  程序目录：{0}" -f $InstallDir)
  Say "  建议执行：talon.exe update --check 或重启节点后进入设置页确认连接。"
  exit 0
}

# ---- 全新安装：复制程序文件 ----
foreach ($fileName in @("talon.exe", "talond.exe", "talon-ui.exe", "talon-version.json")) {
  Copy-Item (Join-Path $src $fileName) (Join-Path $InstallDir $fileName) -Force
  Say ("  已安装 {0}" -f $fileName)
}
foreach ($fileName in @("uninstall-windows.ps1", "README.txt")) {
  $p = Join-Path $src $fileName
  if (Test-Path $p) { Copy-Item $p (Join-Path $InstallDir $fileName) -Force }
}

# ---- 自启 ----
$doAutostart = $Autostart
if (-not $NoAutostart -and -not $Autostart) {
  $ans = Read-Host "是否开机自启（登录后自动运行 talon node）？[Y/n]"
  $doAutostart = ($ans -eq "" -or $ans -match '^[Yy]')
}

$daemon = Join-Path $InstallDir "talond.exe"
$runKey = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Run"
# 自启用 talond.exe（GUI 子系统，无控制台窗口）；talon.exe 留给命令行使用。
$nodeCmd = '"{0}" node --data-dir "{1}"' -f $daemon, $InstallDir
if ($doAutostart) {
  New-Item -Path $runKey -Force | Out-Null
  Set-ItemProperty -Path $runKey -Name "TalonNode" -Value $nodeCmd
  Say "  已设置登录自启：HKCU Run\TalonNode"
} else {
  if (Get-ItemProperty -Path $runKey -Name "TalonNode" -ErrorAction SilentlyContinue) {
    Remove-ItemProperty -Path $runKey -Name "TalonNode" -ErrorAction SilentlyContinue
    Say "  已清除登录自启"
  }
}

# ---- 快捷方式 ----
$startMenu = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs\Talon"
if (-not (Test-Path $startMenu)) { New-Item -ItemType Directory -Path $startMenu -Force | Out-Null }
$ws = New-Object -ComObject WScript.Shell
$links = @(
  @{ Name = "打开节点设置"; Target = (Join-Path $InstallDir "talon.exe"); Args = ('ui --data-dir "{0}"' -f $InstallDir) },
  @{ Name = "打开 Hub 管理"; Target = (Join-Path $InstallDir "talon.exe"); Args = ('ui --role hub --data-dir "{0}"' -f $InstallDir) },
  @{ Name = "查看日志";       Target = "explorer.exe";                        Args = ('"{0}"' -f (Join-Path $InstallDir "logs")) }
)
foreach ($l in $links) {
  $lnk = $ws.CreateShortcut((Join-Path $startMenu ($l.Name + ".lnk")))
  $lnk.TargetPath = $l.Target
  $lnk.Arguments = $l.Args
  $lnk.WorkingDirectory = $InstallDir
  $lnk.IconLocation = (Join-Path $InstallDir "talon-ui.exe")
  $lnk.Save()
}
Say ("  已创建开始菜单快捷方式：{0}" -f $startMenu)

# ---- 桌面快捷方式（顶级入口，双击即开节点设置）----
# GetFolderPath('Desktop') 会自动处理 OneDrive 重定向；失败只提示不中断安装。
$desktop = [Environment]::GetFolderPath('Desktop')
if (-not [string]::IsNullOrWhiteSpace($desktop) -and (Test-Path $desktop)) {
  try {
    $desktopLnk = Join-Path $desktop "Talon 设置.lnk"
    $lnk = $ws.CreateShortcut($desktopLnk)
    $lnk.TargetPath = (Join-Path $InstallDir "talon.exe")
    $lnk.Arguments = ('ui --data-dir "{0}"' -f $InstallDir)
    $lnk.WorkingDirectory = $InstallDir
    $lnk.IconLocation = (Join-Path $InstallDir "talon-ui.exe")
    $lnk.Description = "Talon 节点设置：Hub 地址、令牌、开机自启"
    $lnk.Save()
    Say ("  已创建桌面快捷方式：{0}" -f $desktopLnk)
  } catch {
    Say ("  桌面快捷方式创建失败（不影响使用）：{0}" -f $_.Exception.Message)
  }
} else {
  Say "  未找到桌面目录，跳过桌面快捷方式（开始菜单仍可用）"
}

# ---- 配对（只有显式 -Pair 才走这里；否则行为与旧版完全一致）----
if ($Pair -ne "") {
  Say ""
  Say "开始用配对码接入 Hub…"
  if (-not (Start-PairingAndNode -InstallDir $InstallDir -Code $Pair)) { exit 1 }
}

# ---- 完成 ----
Say ""
if ($Pair -ne "") {
  Say "安装完成，节点已接入 Hub。"
  Say ("  程序目录：{0}" -f $InstallDir)
  Say "  配对令牌已写入 config.toml（控制台只显示前缀）。"
  Say "  后续可在开始菜单「Talon → 打开节点设置」里查看或修改。"
} else {
  Say "安装完成。"
  Say ("  程序目录：{0}" -f $InstallDir)
  Say ("  节点设置：{0}" -f (Join-Path $InstallDir "talon.exe"))
  Say "  下一步：打开「节点设置」填写 Hub 地址与令牌，或用配对码接入。"
}
if (-not $isAdmin) {
  Say "  提示：本次未以管理员运行，若要注册为系统级服务请用管理员身份重跑。"
}
