# 浏览器运行时：chromium / playwright

本轮撤销了 `chrome-headless-shell` 整条链路。原因很直接：headless shell 只能
无头运行，而 Talon 需要「无头和有头都能选」。现在只保留两个**完整**浏览器
运行时：

| 运行时 | 来源 | 无头 | 有头 |
|---|---|---|---|
| `chromium` | Chrome for Testing 的完整 `chrome` 构建 | ✅ `--headless=new` | ✅ |
| `playwright` | Playwright 自己的 chromium | ✅ `--headless=new` | ✅ |

## 1. 配置

`config.toml` 里有五个浏览器键：

```toml
browser_runtime = ""        # "" = 自动探测 | chromium | playwright
browser_executable = ""     # 手动指定路径，优先级高于 runtime
browser_profile_dir = ""    # CDP profile 目录；"" = 自动候选
browser_sandbox = false     # false（默认）= 启动加 --no-sandbox；true = 保留 Chromium 沙箱
browser_proxy = ""          # browser.ensure 下载代理；"" = 读环境变量
```

- `browser_runtime` 空串不写回；`chromium` / `playwright` 以外的值在保存时
  直接报错，文件保持原样。
- `browser_executable` 非空时优先于 runtime。路径不存在时 launch 直接
  `CDP_LAUNCH_FAILED`，不会回退到 runtime 或自动探测。
- `browser_profile_dir` 非空时优先于自动候选目录，并且是权威的：launch 会
  `MkdirAll` 后写探针文件实测可写，不可写直接 `CDP_LAUNCH_FAILED`，不会
  静默回退。空串才走 `<data-dir>/tmp` → 用户缓存 → 系统临时目录。
- `browser_sandbox` 与另外几个键同一风格：只有 `true` 写回，`false` 不写。
  `SaveNode` / `SaveHub` 保留已存在的 `true`；需要显式关掉时用
  `SaveBrowserSettings` 的 `sandbox` 参数。
- 旧文件里的 `browser_headless_shell` 不再解析；保存浏览器设置时会顺手删掉
  这个遗留键。
- `SaveBrowserSettings(dir, executable, runtime, profileDir string, sandbox ...bool)`
  只改这几个键；空 executable / profileDir / runtime 会删除对应键。省略
  `sandbox` 时保留文件里已有的 `browser_sandbox`，传 `true` 写入、传 `false`
  删除。
- `SaveNode` / `SaveHub` 会保留已保存的浏览器选择（含 profile 目录和下载
  代理），普通连接设置保存不会把这些清掉。
- `browser_proxy` 非空时保存，空串不写回。设置页保存 / 清空它用的是
  `SaveBrowserSettingsWithProxy`；旧的 `SaveBrowserSettings` 签名保持不变，
  并且不会碰已有的 `browser_proxy`。

## 下载代理

`browser.ensure` 只在下发版本查询和下载浏览器包时使用代理；`launch` 启动
浏览器时不会自动加 `--proxy-server`，代理配置不影响浏览器自身的网络策略。

### 优先级

下载时代理按以下顺序解析，第一个 `TrimSpace` 后非空的值生效：

| # | 来源 | 说明 |
|---|---|---|
| 1 | `config.browser_proxy` | 设置页「下载代理」；启动时由 `executor.SetBrowserProxy` 注入。显式配置优先于环境变量，适合计划任务拉起的 hub / talon-ui——它们通常继承不到用户 shell 里的 `HTTPS_PROXY` |
| 2 | `HTTPS_PROXY` | 进程环境变量 |
| 3 | `HTTP_PROXY` | 进程环境变量 |
| 4 | 直连 | 以上都没有时不使用任何代理 |

解析后的值由 `executor.resolveEnsureProxy` 统一处理，版本查询、Chrome for
Testing 下载和 `npx playwright install chromium` 都使用同一份结果。代理为空
时 HTTP 客户端明确直连，不会在解析之后又隐式继承环境变量。

### 配置示例

```toml
browser_proxy = "http://127.0.0.1:7897"
```

- 留空（或删掉该键）表示未配置，继续读 `HTTPS_PROXY` / `HTTP_PROXY`。
- 保存后需要重启 `talon node` / `talon hub` / `talon-ui`，对应进程才会重新
  注入配置。设置页保存后也会立即刷新当前 UI 进程的默认值。
- 支持带认证的 URL（例如 `http://user:pass@127.0.0.1:7897`），但错误提示里
  只显示 `host:port`，不会回显凭据。
- 设置页的字段是「下载代理（可选）」，placeholder 为
  `http://127.0.0.1:7897`；清空并保存会删除 `browser_proxy` 键。

### 失败提示的含义

- 没有任何代理时，错误会附带：

  ```text
  网络失败，可在设置页「下载代理」填 http://127.0.0.1:7897 后重试（对应 config.toml 的 browser_proxy）
  ```

  这表示当前是直连失败；先配置 `browser_proxy`（或给启动进程设置
  `HTTPS_PROXY`）再重试。

- 使用了代理仍然失败时，错误会附带「当前使用代理 `<host:port>`」：

  ```text
  网络失败，当前使用代理 127.0.0.1:7897，请检查代理是否可用
  ```

  此时应确认代理进程在监听、端口正确，并且代理本身能访问
  `storage.googleapis.com` / `googlechromelabs.github.io`。错误里不会出现
  用户名密码。

## 2. `launch` 的四层优先级

| # | 来源 | source | 行为 |
|---|---|---|---|
| 1 | `params.executable` | `explicit` | 显式给就用；文件不存在 → `CDP_LAUNCH_FAILED` |
| 2 | `config.browser_executable` | `config` | 同上，不静默回退 |
| 3 | `config.browser_runtime = "chromium"` | `runtime-chromium` | 找 `<data-dir>/browsers/chromium/` 下的 `chrome.exe` / `chrome`；没有 → `CDP_LAUNCH_FAILED` 并提示 `talon browser ensure chromium` |
| 3 | `config.browser_runtime = "playwright"` | `runtime-playwright` | 先找 `<data-dir>/browsers/playwright/`，再找系统 ms-playwright 缓存；没有 → `CDP_LAUNCH_FAILED` 并提示 `talon browser ensure playwright` |
| 4 | 自动探测 | `auto` | 现有 Edge / Chrome / Chromium 探测顺序 |

`browser_runtime` 非法（例如 `firefox`）时选择函数直接报错，不会静默当作
自动探测。

**无头 / 有头**：由 `launch` 的 `headless` 参数控制。两个运行时都是完整
浏览器，`headless=true` 统一追加 `--headless=new`，`headless=false` 不追加。
不再有任何针对 headless shell 的特例。

## 3. `ensure`：按运行时下载

```json
{"op":"ensure","runtime":"chromium"}
```

成功结果：

```json
{
  "op": "ensure",
  "runtime": "chromium",
  "path": "<data-dir>/browsers/chromium/chrome.exe",
  "version": "131.0.6778.85",
  "bytes": 169869312,
  "already": false
}
```

已安装时不会发网络请求，直接返回 `already: true`（`bytes` 是可执行文件大小）。

### chromium

1. 版本：`https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions.json`
   的 `channels.Stable.version`。
2. 下载：`https://storage.googleapis.com/chrome-for-testing-public/<ver>/<plat>/chrome-<plat>.zip`
   （完整 chrome 构建，Windows win64 约 162 MB；**不是** headless shell）。
3. `archive/zip` 解压到 `<data-dir>/browsers/chromium/`，剥掉 zip 的
   `chrome-<plat>/` 顶层目录。Windows 产物是 `chrome.exe`，Linux 是 `chrome`，
   macOS 是 app bundle 里的 Chromium / Google Chrome for Testing。
4. 版本写入 `<data-dir>/browsers/chromium/.version`（旁路文件，写失败不影响
   安装成功）。
5. 探测时兼容两种布局：扁平布局 `chromium/chrome.exe`，以及手工解压的
   `chromium/<plat>-*/chrome.exe`。
6. 幂等：发现可用 chrome 二进制就直接返回 `already: true`。

### 版本检测（`browser check`）

`ensure` 只判断「有没有装」，不会因为远端出了新版就动本地运行时。需要知道
装的是不是最新时用 `check`：

```bash
talon browser check              # 默认 chromium
talon browser check playwright   # 可选
```

- 读 `https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions.json`
  的 `channels.Stable.version`。
- Chromium 的本地版本取 `<data-dir>/browsers/chromium/.version`，也就是
  `ChromiumStatus` 返回、`browser status` JSON 里的 `chromiumVersion`。
- 输出一行：`chromium: 已装 x.y.z / 最新 a.b.c / 需要升级`；未安装时是
  `未安装 / 最新 a.b.c / 无需升级（没装不算错）`。
- 退出码：`0` = 已是最新或没装，`1` = 有新版可升，`2` = 版本查询失败
  （网络 / 代理 / 文件格式错误；stderr 带可读原因）。
- `playwright` 用另一份远端文件：npm 上最新 `playwright-core` 包里的
  `browsers.json`（`https://unpkg.com/playwright-core@latest/browsers.json`），
  取 `name == "chromium"` 的 `revision` 与 `browserVersion`。本地值取缓存路径
  里的 `chromium-<revision>`，按 revision 数字比较；`browserVersion` 只用于
  输出「最新 revision 1259（Chromium 160.0.8195.19）」里的括号说明。
- `check` 只读版本，**绝不下载、不替换**运行时；安装仍然只能由用户显式调用
  `talon browser ensure ...`。
- `check` 默认只查 chromium；Playwright 的远端文件不可达时，设置页仍会显示
  Chromium 的结果，Playwright 行只显示「版本查询失败」原因，不会误报可升级。
- 设置页「插件」的 Chromium / Playwright 行在已安装且落后时，版本号旁显示
  黄色「可升级」徽章和「最新 …」。打开页面会自动检查一次，也可以点
  「检查更新」手动重试；检查失败只在卡片里显示一行原因，不影响其它操作。

### playwright

不碰 Playwright 的 CDN，探测顺序：

1. `<data-dir>/browsers/playwright/`（Talon 自己目录，之前装过的）。
2. 系统 ms-playwright 缓存：
   - Linux：`~/.cache/ms-playwright/chromium-*/chrome-linux/chrome`
     （也支持 `XDG_CACHE_HOME` 与 `PLAYWRIGHT_BROWSERS_PATH`）
   - Windows：`%LOCALAPPDATA%\ms-playwright\chromium-*\chrome-win\chrome.exe`
   - macOS：`~/Library/Caches/ms-playwright/chromium-*/chrome-mac/Chromium.app/Contents/MacOS/Chromium`
3. 都没有时，如果 PATH 里有 `npx`：
   ```text
   npx -y playwright@latest install chromium
   ```
   由 Playwright 自己处理下载和缓存，Talon 只负责调用与安装后复探。
4. 没有 `npx` → `CDP_ENSURE_FAILED`，提示先安装 Node，或手动运行
   `npx playwright install chromium`。

### 失败与超时

- 所有 ensure 失败统一是 `CDP_ENSURE_FAILED`。
- 版本查询 30 秒超时；下载 / npx 5 分钟超时；UI 的
  `EnsureBrowserRuntime` 整体也是 5 分钟。
- 网络失败（HTTP 非 200、连接错误、npx 下载失败）按是否解析到代理附带
  对应提示：未配置时点出 `browser_proxy`，已配置时显示当前代理的
  `host:port`，详见「下载代理」一节。

## 4. Playwright 来源标注

`FindPlaywrightExecutableWithSource(dataDir) (path, source)` 在返回可执行文件
的同时返回来源，`FindPlaywrightExecutable` 只是丢掉 source 的薄包装。来源有
三个值：

| source | 命中的目录 | 含义 |
|---|---|---|
| `bundled` | `<data-dir>/browsers/playwright/` | Talon 自己下载的运行时 |
| `env` | `PLAYWRIGHT_BROWSERS_PATH` 指向的目录（进程环境或注册表） | 环境变量指定的目录，浏览器可能由其他工具提供 |
| `cache` | Playwright 默认缓存 | `%LOCALAPPDATA%\ms-playwright` / `~/.cache/ms-playwright` / `~/Library/Caches/ms-playwright` |

- `PLAYWRIGHT_BROWSERS_PATH` 为空或 `"0"` 时视为没设，与原有探测逻辑一致；
  变量还会回退到注册表读取，顺序见第 5 节。
- 只要命中该环境变量指向的目录就判 `env`，哪怕目录本身也叫 `ms-playwright`。
- 目录相等按 `filepath.Clean` 归一化后比较（Windows 下忽略大小写），尾斜杠
  不会改变判定。
- 什么都没找到时 path 与 source 都为空。
- `browser status` 与设置页的 `playwrightSource` 字段：未安装时为空串；已安装
  但判不出来源时回退为 `cache`。

当 `browser_runtime = "playwright"` 且来源是 `env` 时，`message` 会追加
「来自 PLAYWRIGHT_BROWSERS_PATH（可能由其他工具提供）」，避免把别处提供的
chromium 误认为 Playwright 已独立安装。设置页 Playwright 行的路径下方也会
按来源显示对应小字：

| source | 显示 |
|---|---|
| `bundled` | `由 Talon 下载` |
| `env` | `来自 PLAYWRIGHT_BROWSERS_PATH（其他工具提供）` |
| `cache` | `Playwright 默认缓存` |
| 空 / 未安装 | 不显示 |

## 5. 环境变量解析顺序

Playwright 探测不能只看进程环境。进程的环境块是**启动者传下来的**：同一个
`talon.exe`，从 Hermes 的 shell 启动时能看到 `PLAYWRIGHT_BROWSERS_PATH`，被
计划任务直接拉起的 `talon-ui.exe` 却继承不到。如果只读 `os.Getenv`，同一台
机器上的两个入口就会得出「已安装」和「未安装」两种结论——这是探测器本身的
缺陷，不是启动方式的问题。

因此 `PLAYWRIGHT_BROWSERS_PATH` 每次探测都按下列顺序实时解析：

| # | 来源 | 用途 |
|---|---|---|
| 1 | 进程环境（`os.Getenv`） | 临时覆盖优先；`os.Setenv`、shell 里 `export` / `set` 的值立即生效 |
| 2 | `HKEY_CURRENT_USER\Environment` | 当前用户的持久配置，入口无关 |
| 3 | `HKEY_LOCAL_MACHINE\SYSTEM\CurrentControlSet\Control\Session Manager\Environment` | 整机配置，入口无关 |

规则：

- 任意一级的值 `TrimSpace` 后非空、且不等于 `"0"`，就采用它并停止向下找。
- 空值或 `"0"` 视为该级未设（`"0"` 在 Playwright 里表示用默认缓存），继续
  看下一级。
- `REG_SZ` 原样使用；`REG_EXPAND_SZ` 会展开 `%USERPROFILE%` 这类变量后再返回。
- 注册表键不存在、打开/读取失败、值类型不是 `REG_SZ` / `REG_EXPAND_SZ`，一律
  当作未设，绝不因为注册表读不到而中断探测。
- 每调用一次探测就读一次，**不在进程启动时缓存**。CLI 和 UI 都不需要重启就
  能看到注册表的变化。
- 非 Windows 平台没有注册表回退，等价于只有第 1 级；Linux/macOS 的环境变量
  由启动者（例如 systemd unit）自行配置。

命中注册表里的值同样标注为 `source=env`：它仍然表示「`PLAYWRIGHT_BROWSERS_PATH`
指定的目录，浏览器可能由其他工具提供」，只是这个变量未必在进程环境里。

## 6. CLI 与 UI 后端

```text
talon browser status
talon browser list
talon browser ensure chromium
talon browser ensure playwright
talon browser check [chromium|playwright]
```

`browser status` 的 JSON 字段：

```json
{
  "executable": "",
  "profileDir": "",
  "proxy": "",
  "runtime": "chromium",
  "candidates": [],
  "autoPath": "",
  "chromiumInstalled": true,
  "chromiumPath": ".../browsers/chromium/chrome.exe",
  "chromiumVersion": "131.0.6778.85",
  "playwrightInstalled": false,
  "playwrightPath": "",
  "playwrightVersion": "",
  "playwrightSource": "",
  "message": "..."
}
```

`playwrightVersion` 是 Playwright 缓存目录里的 chromium revision（例如
`1259`），不是 Chrome 版本；Talon 自己的 `browsers/playwright` 目录没有
revision，此时为空。

UI 后端方法：

```go
func (c *Core) GetBrowserSettings() BrowserSettings
func (c *Core) SaveBrowserSettings(executable, runtime, profileDir string, proxy ...string) BrowserSettings
func (c *Core) EnsureBrowserRuntime(runtime string) ActionResult
func (c *Core) CheckBrowserUpdates() BrowserUpdateCheck
```

`CheckBrowserUpdates` 是设置页「可升级」徽章的后端：分别读取 Chrome for
Testing 的 Stable 版本和 Playwright 的 `browsers.json`，返回 `chromium` /
`playwright` 两个 `BrowserCheckResult`；只有两边都查询失败时才填 `error`，
单边失败体现在对应结果的 `message` 里。它只读不下载。

`SaveBrowserSettings` 的 `proxy` 是可选参数：传入时保存 / 清空
`browser_proxy`，省略时保留已有值（老调用方不受影响）。Wails 绑定层的
`App.SaveBrowserSettings` 固定接收第四个参数 `proxy`。

hub 角色的「配置」页（`PageHubConfig.uvue`）也有「本机浏览器」卡片，因为
hub 自带的 `local` 节点同样会执行 `browser.cdp` / `browser.ensure`。它只复用
上面这两个方法，不新增后端写入路径，包含：

- 下载代理（`proxy`）；
- 浏览器运行时（`runtime`）：自动探测 / Chromium / Playwright；
- CDP profile 目录（`profile_dir`）。

保存 / 清除语义与 node 的插件页一致：空串删除对应键；不可写的 profile 目录
由后端拒绝，页面原样显示失败原因。hub 页面的提示写的是重启 `talon hub`。

## 7. 哪条路没走通

- **Playwright CDN 直下**：`cdn.playwright.dev` 的构建包会 307 跳到
  `playwright.download.prss.microsoft.com`，随后返回 HTTP 400（即使带
  `User-Agent: Playwright/...` 也一样）。因此 `playwright` 运行时**不做**
  Talon 自己的下载，只探测本地缓存并让 `npx playwright install` 自己处理。
- **headless shell**：已整体删除，不再下载、不再解析配置、不再有专门的
  launch 分支；两个完整运行时统一使用 `--headless=new`。

## 8. Chromium 启动参数与 profile 目录

Windows Server 2022 上真机复现过两个互相独立的启动失败。两者都不影响 Edge，
因为 Edge 不经过 `browserLaunchArgs` 的 Chromium 专用默认值。

### 8.1 默认 profile 目录：不要用 `os.TempDir()`

旧实现省略 `params.profile_dir` 时用 `os.TempDir()` 建
`talon-cdp-profile-*`。这台机器在 Hermes 终端下 `os.TempDir()` 解析到
`C:\Users\Administrator\AppData\Local\Temp\1`，Chromium 无法在里面创建
ProcessSingleton 锁文件：

```text
Lock file can not be created: 拒绝访问。 (0x5)
Failed to create a ProcessSingleton for your profile directory.
exit 21
```

现在默认目录按以下顺序选择，每个候选都 `MkdirAll` 后**实际写一个探针文件**
再删掉，只有真正可写才使用：

| # | 候选 | 说明 |
|---|---|---|
| 1 | `<data-dir>/tmp/cdp-profile-<random>` | 默认；data-dir 一定是 Talon 可写的，也方便清理 |
| 2 | `os.UserCacheDir()/talon/cdp-profiles/cdp-profile-<random>` | data-dir 不可写时退到用户缓存 |
| 3 | `os.TempDir()/cdp-profile-<random>` | 最后兜底；某些受限终端下可能仍不可写 |

- 每次创建新 profile 时顺手删除 `<data-dir>/tmp/` 下超过 7 天的
  `cdp-profile-*` 目录；清理失败只忽略，不影响 launch。
- 只清理这一处、只清理这个前缀，不会碰用户缓存和系统临时目录里的目录。
- 调用方显式传 `params.profile_dir` 时行为不变：只 `MkdirAll`，不改路径、
  不做自动清理。

### 8.2 默认沙箱：Server 2022 上必须加 `--no-sandbox`

同机、同可写 profile、Chrome for Testing 159.0.8154.59，保留默认沙箱时浏览器
在 CDP 端口就绪前直接崩溃：

```text
CDP_LAUNCH_FAILED: browser exited before CDP endpoint was ready: exit status 0xffff7001
```

退出码是 `0x80000003`（STATUS_BREAKPOINT），而且 Crashpad 没有留下记录。加上
`--no-sandbox` 后同一个二进制立刻返回 `Chrome/159.0.8154.59` 的 `/json/version`。

因此 `browserLaunchArgs` 默认追加 `--no-sandbox`。需要真正沙箱隔离的部署可以：

```toml
browser_sandbox = true
```

此时不加 `--no-sandbox`，其余参数（端口、profile、headless、URL）不变。进程内
的开关由 `executor.SetBrowserSandbox(bool)` 注入；它必须在该进程
`SetBrowserDefaults` 之后调用，因为后者会把包括该开关在内的默认值重置为
`false`。

### 8.3 `browser_profile_dir`：ProcessSingleton 的目录逃生口

同一台 Windows Server 2022 上还有第二种、与沙箱无关的失败。Chrome for
Testing 159.0.8154.59、同样的 `--no-sandbox --headless=new --disable-gpu`
参数，只改 `--user-data-dir`，实测结果如下：

| `--user-data-dir` 所在目录 | 结果 |
|---|---|
| `C:\Programs\...` | 失败：`Lock file can not be created: 拒绝访问。 (0x5)` / `Failed to create a ProcessSingleton for your profile directory.`，`exit 21` |
| `C:\ProgramData\...` | 同上 |
| `C:\` | 同上 |
| `%USERPROFILE%\...` | 同上 |
| `%LOCALAPPDATA%\...` | 同上 |
| `%TEMP%\1\...`（Hermes 终端下的 `os.TempDir()`） | 同上 |
| `C:\Projects\talon\tmp\...` | 成功，`GET /json/version` 返回 `Chrome/159.0.8154.59` |

失败时 Chromium 在 CDP 端口就绪前就退出（进程退出码 21），Talon 侧表现为
`CDP_LAUNCH_FAILED: browser exited before CDP endpoint was ready: exit status
21`。

已排除的方向：sandbox（已加 `--no-sandbox`）、ACL（把 `C:\Projects\talon`
的 ACL 完整克隆到目标目录仍失败，含 CREATOR OWNER / ALL APPLICATION PACKAGES
/ 具体 AppContainer SID）、Defender（排除为空、受控文件夹访问关闭、ASR 0
条）、cwd（固定 cwd 只换 `--user-data-dir` 仍失败）、junction / 符号链接
（两个目录都是普通目录、同卷 NTFS）。**根因没有定位到**，所以不能把
`C:\Projects` 写死；它只是这台机器上可用的一个例子，别的机器完全可能相反。

Talon 提供配置逃生口：

```toml
# Windows 路径在 TOML 基本字符串里要写成双反斜杠；
# 设置页保存时由 strconv.Quote 负责转义。
browser_profile_dir = "C:\\Projects\\talon\\tmp"
```

- 空串（默认）= 继续走 8.1 的三级候选。
- 非空 = 直接作为 Chromium 的 `--user-data-dir`，优先级低于调用方
  `params.profile_dir`、高于自动候选。
- launch 会先 `MkdirAll`，再写一个 `.talon-write-probe-*` 探针文件并删除。
  不可写时返回明确的 `CDP_LAUNCH_FAILED`，错误里带
  `browser_profile_dir "..."` 和 `not falling back to automatic profile
  directories`；**不会静默换目录**。
- 进程启动时由 `executor.SetBrowserProfileDir(cfg.BrowserProfileDir)` 注入。
  `talon node`、`talon hub`（内置本地节点也在 hub 进程里执行 launch）和
  `talon-ui` 都会注入；改完配置要重启对应进程。
- 设置页「CDP profile 目录（可选）」输入框保存的就是这个键；留空保存会删除
  该键。保存时后端也会创建并探测目录，不可写直接拒绝保存。
- 固定 profile 目录会被同一台机器上的多次 launch 共享，并发启动会争抢
  ProcessSingleton 锁；需要并行会话时给单次调用传不同的
  `params.profile_dir`。

## 9. 自测

```bash
go build ./...
go vet ./...
go test ./... -count=1
GOOS=linux GOARCH=amd64 go build ./...
```

`browser check` 的约定测试在 `internal/executor/browser_check_test.go`：用
`httptest` 假造版本服务，覆盖同版本（退出码 0）、有新版（1）、本地没装（0）、
远端不可达（可读错误）和 Playwright revision 比较。`--version` / `-v` /
`version` 的干净输出在 `cmd/talon/version_flag_test.go`。

构建、vet、`go test ./...` 与 Linux 交叉构建均通过；`TestCDPProfileDirFromConfig`
/ `TestCDPProfileDirConfigUnwritableFails` / `TestCDPProfileDirExplicitWins`
等契约测试全绿。真实 Chrome 的 CDP 验证仍被本会话的 DSH 进程沙箱挡住
（Chrome 创建命名管道 / `OpenProcess` 返回 0x5），记录在 `BLOCKED.md`。
同一 hub `browser.cdp` 路径已用 argv 替身验证：配置的 profile 目录
`C:\Projects\talon\tmp` 原样传给 `--user-data-dir`，返回了 `endpoint`，argv
包含 `--no-sandbox`。

真实 162 MB Chrome for Testing 下载与 Playwright npx 安装属于联网操作，未在
单元测试中执行；本地已有运行时的幂等路径、配置写回、四层选择与
`--headless=new` 参数由契约测试覆盖。
