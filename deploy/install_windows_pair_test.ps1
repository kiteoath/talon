# Talon Windows 安装脚本 —— -Pair / -Hub / -Name 集成测试
#
# 用法（在任意目录，使用 Windows PowerShell 5.1）：
#   powershell -ExecutionPolicy Bypass -File deploy\install_windows_pair_test.ps1
#
# 覆盖：
#   1. 非法配对码 → 非 0 退出，且 InstallDir 未被创建
#   2. Hub 不可达 → 非 0 退出，已装文件仍在
#   3. 配对成功 → config.toml 的 hub/token/name 正确，其它键保留
#   4. 令牌只打印前 10 位
#   5. 不给 -Pair 时行为不变（不生成 config.toml、不启动节点）
#   6. -Upgrade -Pair → 替换 exe 后用新码更新配置并保留其它键
#
# 测试不连真实 Hub：用 TcpListener 起一个只接受一次 POST /pair 的本地 HTTP
# 服务；talon.exe 用仓库内编译的假节点代替，假节点复用 internal/config 的
# SaveNode 写配置。install-windows.ps1 本身仍然只调用 `node --pair`，不自己
# 发 HTTP。

$ErrorActionPreference = "Stop"
$here = Split-Path -Parent $PSCommandPath
$repoRoot = Split-Path -Parent $here
$installer = Join-Path $here "install-windows.ps1"

$script:FailureCount = 0
$script:CheckCount = 0

function Check {
  param([bool]$Condition, [string]$Name)
  $script:CheckCount++
  if ($Condition) {
    Write-Host ("  [PASS] {0}" -f $Name) -ForegroundColor Green
  } else {
    Write-Host ("  [FAIL] {0}" -f $Name) -ForegroundColor Red
    $script:FailureCount++
  }
}

function Check-Eq {
  param($Expected, $Actual, [string]$Name)
  if ("$Expected" -ne "$Actual") {
    Write-Host ("         期望=[{0}] 实际=[{1}]" -f $Expected, $Actual) -ForegroundColor Yellow
  }
  Check ("$Expected" -eq "$Actual") $Name
}

function Check-Like {
  param([string]$Text, [string]$Pattern, [string]$Name)
  $ok = $Text -match $Pattern
  if (-not $ok) { Write-Host ("         未匹配：{0}" -f $Pattern) -ForegroundColor Yellow }
  Check $ok $Name
}

function Get-TomlValue {
  param([string]$Path, [string]$Key)
  if (-not (Test-Path -LiteralPath $Path)) { return "" }
  $text = [System.IO.File]::ReadAllText($Path).TrimStart([char]0xFEFF)
  $m = [regex]::Match($text, '(?m)^[ \t]*' + [regex]::Escape($Key) + '[ \t]*=[ \t]*"([^"]*)"')
  if ($m.Success) { return $m.Groups[1].Value }
  $m = [regex]::Match($text, '(?m)^[ \t]*' + [regex]::Escape($Key) + '[ \t]*=[ \t]*([^\s#]+)')
  if ($m.Success) { return $m.Groups[1].Value }
  return ""
}

function Join-CommandLine {
  param([string[]]$Items)
  return (($Items | ForEach-Object {
    if ($_ -match '[\s"]') { '"' + ($_ -replace '"', '\"') + '"' } else { $_ }
  }) -join " ")
}

function New-PairListener {
  $l = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, 0)
  $l.Start()
  return $l
}

function Get-ListenerPort {
  param([System.Net.Sockets.TcpListener]$Listener)
  return ([System.Net.IPEndPoint]$Listener.LocalEndpoint).Port
}

function Get-ClosedPort {
  $l = New-PairListener
  $p = Get-ListenerPort $l
  $l.Stop()
  return $p
}

function Read-HttpRequest {
  param([System.IO.Stream]$Stream)
  $reader = New-Object System.IO.StreamReader($Stream, [System.Text.Encoding]::ASCII, $false, 1024, $true)
  $line = $reader.ReadLine()
  if (-not $line) { return $null }
  $headers = @{}
  while ($true) {
    $h = $reader.ReadLine()
    if ($null -eq $h -or $h -eq "") { break }
    $i = $h.IndexOf(":")
    if ($i -gt 0) { $headers[$h.Substring(0, $i).Trim().ToLowerInvariant()] = $h.Substring($i + 1).Trim() }
  }
  $len = 0
  if ($headers.ContainsKey("content-length")) { $len = [int]$headers["content-length"] }
  $body = ""
  if ($len -gt 0) {
    $buf = New-Object char[] $len
    $read = 0
    while ($read -lt $len) {
      $n = $reader.Read($buf, $read, $len - $read)
      if ($n -le 0) { break }
      $read += $n
    }
    if ($read -gt 0) { $body = -join $buf[0..($read - 1)] }
  }
  return [pscustomobject]@{ Line = $line; Headers = $headers; Body = $body }
}

function Write-HttpJson {
  param([System.IO.Stream]$Stream, [int]$Status, [string]$Reason, [string]$Json)
  $body = [System.Text.Encoding]::UTF8.GetBytes($Json)
  $head = "HTTP/1.1 $Status $Reason`r`nContent-Type: application/json`r`nContent-Length: $($body.Length)`r`nConnection: close`r`n`r`n"
  $hb = [System.Text.Encoding]::ASCII.GetBytes($head)
  $Stream.Write($hb, 0, $hb.Length)
  $Stream.Write($body, 0, $body.Length)
  $Stream.Flush()
}

# 启动安装器；如果给了 Listener，就等待假节点发来一次 POST /pair 并返回令牌。
function Invoke-Installer {
  param(
    [string[]]$Arguments,
    [System.Net.Sockets.TcpListener]$Listener = $null,
    [string]$Token = "",
    [int]$TimeoutMs = 60000
  )
  $psi = New-Object System.Diagnostics.ProcessStartInfo
  $psi.FileName = (Get-Command powershell.exe).Source
  $psi.Arguments = Join-CommandLine (@("-NoProfile", "-ExecutionPolicy", "Bypass", "-File", $pkgInstaller) + $Arguments)
  $psi.UseShellExecute = $false
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true
  $psi.CreateNoWindow = $true
  # 快捷方式写到临时 APPDATA，避免污染当前用户的开始菜单。
  $psi.EnvironmentVariables["APPDATA"] = $fakeAppData

  $proc = [System.Diagnostics.Process]::Start($psi)
  $served = $false
  $request = $null

  if ($Listener) {
    $deadline = (Get-Date).AddSeconds(20)
    while (-not $Listener.Pending()) {
      if ($proc.HasExited) { break }
      if ((Get-Date) -gt $deadline) { break }
      Start-Sleep -Milliseconds 50
    }
    if ($Listener.Pending()) {
      $client = $Listener.AcceptTcpClient()
      try {
        $stream = $client.GetStream()
        $request = Read-HttpRequest -Stream $stream
        Write-HttpJson -Stream $stream -Status 200 -Reason "OK" -Json ('{"ok":true,"token":"' + $Token + '"}')
        $served = $true
      } finally {
        $client.Close()
      }
    }
  }

  if (-not $proc.WaitForExit($TimeoutMs)) {
    try { $proc.Kill() } catch {}
    $proc.WaitForExit(5000) | Out-Null
  }
  # 安装器拉起的假节点会继承安装器的 stdout 管道；先清掉它再 ReadToEnd，
  # 否则测试会一直等到假节点自己退出。节点是否拉起由 marker 文件断言。
  Stop-TestProcesses
  $stdout = $proc.StandardOutput.ReadToEnd()
  $stderr = $proc.StandardError.ReadToEnd()
  return [pscustomobject]@{
    ExitCode = $proc.ExitCode
    Output   = ($stdout + "`n" + $stderr)
    Served   = $served
    Request  = $request
  }
}

function Show-InstallerFailure {
  param($Result)
  if ($Result -and $Result.ExitCode -ne 0) {
    Write-Host "  ---- 安装器输出 ----" -ForegroundColor DarkYellow
    Write-Host $Result.Output -ForegroundColor DarkYellow
    Write-Host "  --------------------" -ForegroundColor DarkYellow
  }
}

function Invoke-PairedInstall {  param(
    [string]$InstallDir,
    [string]$Code,
    [string]$NodeName,
    [string]$Token,
    [switch]$Upgrade
  )
  $listener = New-PairListener
  try {
    $port = Get-ListenerPort $listener
    $hubUrl = "http://127.0.0.1:$port/talon-hub"
    $args = @("-InstallDir", $InstallDir, "-NoAutostart", "-Pair", $Code, "-Hub", $hubUrl, "-Name", $NodeName)
    if ($Upgrade) { $args += "-Upgrade" }
    $res = Invoke-Installer -Arguments $args -Listener $listener -Token $Token
    $res | Add-Member -NotePropertyName HubUrl -NotePropertyValue $hubUrl
    return $res
  } finally {
    $listener.Stop()
  }
}

function Stop-TestProcesses {
  Get-CimInstance Win32_Process -ErrorAction SilentlyContinue |
    Where-Object { $_.ExecutablePath -and $_.ExecutablePath.StartsWith($work, [StringComparison]::OrdinalIgnoreCase) } |
    ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
}

# ---- 工作目录与清理 ----
$work = Join-Path ([System.IO.Path]::GetTempPath()) ("talon-pair-test-" + [guid]::NewGuid().ToString("N"))
$pkg = Join-Path $work "pkg"
$fakeAppData = Join-Path $work "appdata"
$buildDir = Join-Path $here ("pairtest_build_" + [guid]::NewGuid().ToString("N"))
$oldGoCache = $env:GOCACHE
$oldAppData = $env:APPDATA
$runKey = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Run"
$hadRunValue = $false
$oldRunValue = $null
$exitCode = 0

try {
  New-Item -ItemType Directory -Path $work -Force | Out-Null
  New-Item -ItemType Directory -Path $pkg -Force | Out-Null
  New-Item -ItemType Directory -Path $fakeAppData -Force | Out-Null
  New-Item -ItemType Directory -Path $buildDir -Force | Out-Null

  $runItem = Get-ItemProperty -Path $runKey -Name "TalonNode" -ErrorAction SilentlyContinue
  if ($runItem -and $runItem.PSObject.Properties["TalonNode"]) {
    $hadRunValue = $true
    $oldRunValue = $runItem.TalonNode
  }

  # ---- 编译假节点（复用仓库的 internal/config 写配置）----
  if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    throw "找不到 go 命令；本测试需要 Go 来编译测试用假节点"
  }
  $goSource = @'
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"talon/internal/config"
)

func main() {
	args := os.Args[1:]
	if len(args) == 0 || args[0] != "node" {
		fmt.Fprintln(os.Stderr, "fake talon: expected node subcommand")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("node", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "")
	pair := fs.String("pair", "", "")
	hub := fs.String("hub", "", "")
	name := fs.String("name", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		os.Exit(2)
	}
	if *dataDir == "" {
		fmt.Fprintln(os.Stderr, "fake talon: --data-dir is required")
		os.Exit(2)
	}

	// 安装器拉起常驻节点时没有 --pair：写一个标记并保持存活。
	if *pair == "" {
		_ = os.WriteFile(filepath.Join(*dataDir, "node-started.txt"), []byte("started\n"), 0o644)
		time.Sleep(90 * time.Second)
		return
	}

	rec, _ := json.Marshal(map[string]string{
		"pair": *pair, "hub": *hub, "name": *name, "data_dir": *dataDir,
	})
	_ = os.WriteFile(filepath.Join(*dataDir, "pair-args.json"), rec, 0o644)

	u, err := url.Parse(*hub)
	if err != nil || u.Host == "" {
		fmt.Fprintf(os.Stderr, "pair request failed: bad hub URL %q\n", *hub)
		os.Exit(1)
	}
	u.Path = "/pair"
	u.RawQuery = ""
	body, _ := json.Marshal(map[string]string{"code": *pair, "name": *name})
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(u.String(), "application/json", bytes.NewReader(body))
	if err != nil {
		fmt.Fprintf(os.Stderr, "pair request failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		fmt.Fprintf(os.Stderr, "pair rejected: HTTP %d %s\n", resp.StatusCode, strings.TrimSpace(string(msg)))
		os.Exit(1)
	}
	var result struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || result.Token == "" {
		fmt.Fprintln(os.Stderr, "pair rejected: invalid response")
		os.Exit(1)
	}

	// 复用真实节点的配置写入逻辑，验证 browser_proxy 等已有键确实被保留。
	v, err := config.Load(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot read config.toml: %v\n", err)
		os.Exit(1)
	}
	v.Hub = *hub
	v.Token = result.Token
	v.Name = *name
	if err := config.SaveNode(*dataDir, v); err != nil {
		fmt.Fprintf(os.Stderr, "cannot write config.toml: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("paired as %s\n", *name)
}
'@
  [System.IO.File]::WriteAllText((Join-Path $buildDir "main.go"), $goSource, (New-Object System.Text.UTF8Encoding($false)))

  $env:GOCACHE = Join-Path $work "gocache"
  Push-Location $repoRoot
  try {
    $goOut = & go build -o (Join-Path $buildDir "fake.exe") (Join-Path $buildDir "main.go") 2>&1
    $goExit = $LASTEXITCODE
  } finally {
    Pop-Location
  }
  if ($goExit -ne 0) {
    Write-Host ($goOut | Out-String)
    throw "测试用假节点编译失败"
  }

  Copy-Item (Join-Path $buildDir "fake.exe") (Join-Path $pkg "talon.exe") -Force
  Copy-Item (Join-Path $buildDir "fake.exe") (Join-Path $pkg "talond.exe") -Force
  Copy-Item (Join-Path $buildDir "fake.exe") (Join-Path $pkg "talon-ui.exe") -Force
  Set-Content -Path (Join-Path $pkg "talon-version.json") -Value '{"version":"0.0.0-test"}' -Encoding ASCII
  Copy-Item $installer (Join-Path $pkg "install-windows.ps1") -Force
  $pkgInstaller = Join-Path $pkg "install-windows.ps1"

  # ==================================================================
  # 1. 非法配对码：安装前就失败，InstallDir 不能被创建
  # ==================================================================
  Write-Host ""
  Write-Host "== 1. 非法配对码 ==" -ForegroundColor Cyan
  $dir = Join-Path $work "invalid-code"
  $r = Invoke-Installer -Arguments @("-InstallDir", $dir, "-NoAutostart", "-Pair", "NOT-A-CODE")
  Check ($r.ExitCode -ne 0) "退出非 0"
  Check (-not (Test-Path -LiteralPath $dir)) "InstallDir 未被创建"
  Check-Like $r.Output '配对码格式非法' "输出包含格式错误"
  Check-Like $r.Output '未做任何安装' "输出说明未做安装"

  # ==================================================================
  # 2. Hub 不可达：保留已装文件，非 0 退出
  # ==================================================================
  Write-Host ""
  Write-Host "== 2. Hub 不可达 ==" -ForegroundColor Cyan
  $dir = Join-Path $work "hub-down"
  $closedPort = Get-ClosedPort
  $badHub = "http://127.0.0.1:$closedPort/talon-hub"
  $r = Invoke-Installer -Arguments @("-InstallDir", $dir, "-NoAutostart", "-Pair", "AAAA-1111", "-Hub", $badHub)
  Check ($r.ExitCode -ne 0) "退出非 0"
  Check (Test-Path -LiteralPath (Join-Path $dir "talon.exe")) "talon.exe 仍在"
  Check (Test-Path -LiteralPath (Join-Path $dir "talond.exe")) "talond.exe 仍在"
  Check-Like $r.Output ([regex]::Escape($badHub)) "输出包含具体 Hub URL"
  Check-Like $r.Output '保留' "输出说明保留已装文件"
  $tokenAfterFail = Get-TomlValue (Join-Path $dir "config.toml") "token"
  Check ($tokenAfterFail -eq "") "失败时没有写入 token"
  Check (-not (Test-Path -LiteralPath (Join-Path $dir "node-started.txt"))) "失败时不启动节点"

  # ==================================================================
  # 3/4. 配对成功：配置三键正确、已有键保留、令牌只显示前 10 位
  # ==================================================================
  Write-Host ""
  Write-Host "== 3/4. 配对成功与令牌脱敏 ==" -ForegroundColor Cyan
  $dir = Join-Path $work "success"
  New-Item -ItemType Directory -Path $dir -Force | Out-Null
  @'
# 已有配置（UTF-8 带 BOM），配对时只能更新 hub/token/name
hub = "http://old.example/talon-hub"
token = "tln_old_should_be_replaced"
name = "old-name"
browser_proxy = "http://127.0.0.1:7890"
start_minimized = true
'@ | Set-Content -Path (Join-Path $dir "config.toml") -Encoding UTF8

  $successToken = "tln_p_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
  $r = Invoke-PairedInstall -InstallDir $dir -Code "abcd-1234" -NodeName "my-node" -Token $successToken
  Show-InstallerFailure $r
  Check ($r.ExitCode -eq 0) "退出 0"
  Check $r.Served "本地 Hub 收到 POST /pair"
  if ($r.Request) {
    Check-Like $r.Request.Line '^POST /pair ' "请求路径是 /pair"
    $reqBody = $r.Request.Body | ConvertFrom-Json
    Check-Eq "ABCD-1234" $reqBody.code "配对码已转大写后传给节点"
    Check-Eq "my-node" $reqBody.name "节点名传给节点"
  } else {
    Check $false "本地 Hub 收到 POST /pair"
  }
  $cfg = Join-Path $dir "config.toml"
  Check-Eq $r.HubUrl (Get-TomlValue $cfg "hub") "config.toml hub 正确"
  Check-Eq $successToken (Get-TomlValue $cfg "token") "config.toml token 正确"
  Check-Eq "my-node" (Get-TomlValue $cfg "name") "config.toml name 正确"
  Check-Eq "http://127.0.0.1:7890" (Get-TomlValue $cfg "browser_proxy") "已有 browser_proxy 保留"
  Check-Eq "true" (Get-TomlValue $cfg "start_minimized") "已有 start_minimized 保留"
  Check (Test-Path -LiteralPath (Join-Path $dir "node-started.txt")) "配对后拉起 talond.exe node"

  $argFile = Join-Path $dir "pair-args.json"
  Check (Test-Path -LiteralPath $argFile) "节点收到 node --pair 参数"
  if (Test-Path -LiteralPath $argFile) {
    $rec = Get-Content -LiteralPath $argFile -Raw | ConvertFrom-Json
    Check-Eq "ABCD-1234" $rec.pair "传给节点 --pair"
    Check-Eq $r.HubUrl $rec.hub "传给节点 --hub"
    Check-Eq "my-node" $rec.name "传给节点 --name"
  }

  Check ($r.Output -match [regex]::Escape("tln_p_abcd")) "打印令牌前 10 位"
  Check (-not $r.Output.Contains($successToken)) "完整令牌未打印"
  $printedTokens = [regex]::Matches($r.Output, 'tln_[A-Za-z0-9_-]+')
  $maxTokenLen = 0
  foreach ($m in $printedTokens) { if ($m.Value.Length -gt $maxTokenLen) { $maxTokenLen = $m.Value.Length } }
  Check ($maxTokenLen -le 10) ("控制台出现的令牌片段最长为 {0} 个字符" -f $maxTokenLen)

  $fullTokenInLogs = $false
  Get-ChildItem -LiteralPath $dir -Recurse -File -ErrorAction SilentlyContinue |
    Where-Object { $_.Name -like "*.log" } |
    ForEach-Object {
      if ((Get-Content -LiteralPath $_.FullName -Raw -ErrorAction SilentlyContinue) -match [regex]::Escape($successToken)) {
        $fullTokenInLogs = $true
      }
    }
  Check (-not $fullTokenInLogs) "日志文件不含完整令牌"

  # ==================================================================
  # 5. -Pair 缺省：行为不变，不生成 config.toml，不启动节点
  # ==================================================================
  Write-Host ""
  Write-Host "== 5. -Pair 缺省行为不变 ==" -ForegroundColor Cyan
  $dir = Join-Path $work "no-pair"
  $r = Invoke-Installer -Arguments @("-InstallDir", $dir, "-NoAutostart")
  Check ($r.ExitCode -eq 0) "退出 0"
  Check (Test-Path -LiteralPath (Join-Path $dir "talon.exe")) "已安装 talon.exe"
  Check (-not (Test-Path -LiteralPath (Join-Path $dir "config.toml"))) "未生成 config.toml"
  Check (-not (Test-Path -LiteralPath (Join-Path $dir "node-started.txt"))) "未启动节点"

  # ==================================================================
  # 6. -Upgrade -Pair：替换 exe 后更新配置，其它键保留
  # ==================================================================
  Write-Host ""
  Write-Host "== 6. -Upgrade -Pair ==" -ForegroundColor Cyan
  $dir = Join-Path $work "upgrade"
  $firstToken = "tln_p_FIRSTtoken0123456789abcdefghijklmnopqrstuvwxyz"
  $r = Invoke-PairedInstall -InstallDir $dir -Code "AAAA-1111" -NodeName "first-node" -Token $firstToken
  Show-InstallerFailure $r
  Check ($r.ExitCode -eq 0) "首次安装成功"
  $cfg = Join-Path $dir "config.toml"
  Check-Eq $firstToken (Get-TomlValue $cfg "token") "首次 token 已写入"
  Add-Content -Path $cfg -Value 'browser_proxy = "http://127.0.0.1:7891"' -Encoding UTF8
  Remove-Item -LiteralPath (Join-Path $dir "node-started.txt") -Force -ErrorAction SilentlyContinue
  Start-Sleep -Milliseconds 300

  $secondToken = "tln_p_SECONDtoken0123456789abcdefghijklmnopqrstuvwxyz"
  $r = Invoke-PairedInstall -InstallDir $dir -Code "bbbb-2222" -NodeName "second-node" -Token $secondToken -Upgrade
  Check ($r.ExitCode -eq 0) "升级 + 配对退出 0"
  Check $r.Served "升级时本地 Hub 收到 POST /pair"
  Check-Eq $r.HubUrl (Get-TomlValue $cfg "hub") "升级后 hub 已更新"
  Check-Eq $secondToken (Get-TomlValue $cfg "token") "升级后 token 已换发"
  Check-Eq "second-node" (Get-TomlValue $cfg "name") "升级后 name 已更新"
  Check-Eq "http://127.0.0.1:7891" (Get-TomlValue $cfg "browser_proxy") "升级后 browser_proxy 保留"
  Check (Test-Path -LiteralPath (Join-Path $dir "node-started.txt")) "升级后重新拉起节点"
  $upgradeRec = Get-Content -LiteralPath (Join-Path $dir "pair-args.json") -Raw | ConvertFrom-Json
  Check-Eq "BBBB-2222" $upgradeRec.pair "升级时配对码已转大写"
  Check (-not (Get-Content -LiteralPath $cfg -Raw).Contains($firstToken)) "旧 token 已被替换"
}
catch {
  Write-Host ""
  Write-Host ("测试异常：{0}" -f $_.Exception.Message) -ForegroundColor Red
  Write-Host ($_.ScriptStackTrace) -ForegroundColor DarkGray
  $script:FailureCount++
}
finally {
  try { Stop-TestProcesses } catch {}
  $env:GOCACHE = $oldGoCache
  $env:APPDATA = $oldAppData
  try {
    if ($hadRunValue) {
      New-Item -Path $runKey -Force | Out-Null
      Set-ItemProperty -Path $runKey -Name "TalonNode" -Value $oldRunValue
    } else {
      Remove-ItemProperty -Path $runKey -Name "TalonNode" -ErrorAction SilentlyContinue
    }
  } catch {}
  Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
  Remove-Item -LiteralPath $buildDir -Recurse -Force -ErrorAction SilentlyContinue
}

Write-Host ""
Write-Host ("检查项：{0}，失败：{1}" -f $script:CheckCount, $script:FailureCount)
if ($script:FailureCount -gt 0) {
  $exitCode = 1
  Write-Host "FAILED" -ForegroundColor Red
} else {
  Write-Host "ALL PASS" -ForegroundColor Green
}
exit $exitCode
