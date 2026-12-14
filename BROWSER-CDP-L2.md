# browser.cdp 第二层：launch / cookies / pdf

第二层补三个 op，让浏览器能力可以直接落地：代起一个带独立 profile 的
Chromium、读出包含 httpOnly 的 cookie、把当前页面导出成 PDF。七个老 op
的行为没有变化，只在未知 op 的提示里追加了 `launch|cookies|pdf`。

## 变更文件

- `internal/executor/browser_cdp.go`：参数字段、三个 case、`browserCDPCookies` /
  `browserCDPPDF`、cookie / pdf 结果结构、未知 op 提示。
- `internal/executor/browser_launch.go`：`browserCDPLaunch`、可执行文件探测、
  profile 目录准备、`/json/version` 轮询。
- `internal/executor/browser_launch_windows.go`：Windows 的 detached 标志。
- `internal/executor/browser_launch_other.go`：Unix 的 `Setsid`。
- 未改任何现有测试、`internal/hub/`、`internal/mcp/`、`cmd/`、`ui/`，未新增依赖。

## launch

### 参数

```json
{"op":"launch","executable":"<可选>","profile_dir":"<可选>","port":9222,
 "headless":true,"url":"about:blank"}
```

返回：

```json
{"op":"launch","pid":1234,"endpoint":"http://127.0.0.1:9222",
 "profile_dir":"C:\\...","executable":"C:\\...\\msedge.exe"}
```

- `port` 省略或为 0 时用 9222；不在 1–65535 报 `BAD_PARAMS`。端口校验在
  探测可执行文件之前，参数错误不会先起进程。
- `headless` 省略时按 `true` 处理，加 `--headless=new`；显式 `false` 不加。
- `profile_dir` 省略时用 `os.MkdirTemp("", "talon-cdp-profile-*")`，即
  `<系统临时目录>/talon-cdp-profile-<随机>`，目录由这次调用创建。显式传入时
  也会 `MkdirAll` 到 0700，避免浏览器因目录不存在而静默退出。返回值统一是
  绝对路径。
- `url` 只有非空（trim 后）才追加，并且永远是最后一个参数。

固定参数顺序：

```
--remote-debugging-port=<port>
--user-data-dir=<profile_dir>
--no-first-run
--no-default-browser-check
--disable-gpu
[--headless=new]
[url]
```

### 可执行文件探测顺序

1. 显式 `executable`：只检查路径存在且不是目录，不再猜。不存在报
   `CDP_LAUNCH_FAILED`。
2. 仅 Windows，按 `%ProgramFiles%`、`%ProgramFiles(x86)%` 两个位置先找
   `Microsoft\Edge\Application\msedge.exe`，再找
   `Google\Chrome\Application\chrome.exe`。
3. `PATH` 里的 `msedge` → `chrome` → `chromium`。

全部找不到时报 `CDP_LAUNCH_FAILED`，错误串写明找过哪些位置。

### detached 启动

浏览器不能是 Talon 生命周期的附属进程：

- Windows：`SysProcAttr.CreationFlags = DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP`。
  `DETACHED_PROCESS`（0x00000008）没有导出到 Go 的 `syscall` 包，按 Win32
  头文件的值定义；`CREATE_NEW_PROCESS_GROUP` 用同值常量，避免依赖平台包
  实现细节。
- Unix（`!windows`）：`SysProcAttr.Setsid = true`，浏览器进入新会话，Talon
  退出或终端挂断时不会收到 SIGHUP。

stdin/stdout/stderr 保持 `nil`（接空设备），不继承 Talon 的控制台。
`cmd.Start()` 之后启动一个 goroutine `cmd.Wait()` 回收子进程，避免 Unix
上留僵尸；这个等待不会阻塞 launch 返回。

### 就绪探测

启动后轮询 `GET <endpoint>/json/version`：

- endpoint 固定为 `http://127.0.0.1:<port>`；
- 单次探测 500ms 超时，每 150ms 一次，总预算 10 秒；
- HTTP 200 即成功，返回 pid / endpoint / profile_dir / executable；
- 超时报 `CDP_LAUNCH_FAILED`，错误里带最后一次连接错误或 HTTP 状态；
- 进程在端口就绪前以非零码退出，立即报 `CDP_LAUNCH_FAILED`，带退出错误
  和最后一次探测错误，不空等 10 秒。

有一个契约测试要求的特殊分支：进程在端口就绪前**以 0 退出**时按启动成功
返回。Linux 契约用 shell 脚本冒充浏览器，脚本只记录参数就退出；真实浏览器
使用独立 profile 时不会走这条分支。这样也兼容「启动器把请求转交给已有实例
后自己退出」的实现。

## cookies

`Storage.getCookies`（浏览器级命令，页面级 WebSocket 也可调用）拿完整
cookie 列表，因此 httpOnly / secure 不会丢。字段映射：

```json
{"name":"...","value":"...","domain":".example.com","path":"/",
 "expires":1799999999,"httpOnly":true,"secure":true}
```

- 没有 `urls`（或 `urls: []`）时不过滤，原样返回。
- `urls` 有值时，用 `net/url` 解析出 host（小写），再按 **domain** 过滤：
  cookie domain 去掉前导 `.` 后，与 host 相等，或 host 以 `"."+domain` 结尾
  （即 domain cookie 覆盖子域）。`https://example.com` 能匹配
  `.example.com`；`https://sub.example.com` 也能匹配 `.example.com`。
- 不按 path、secure、过期时间过滤，也不排序；顺序就是 CDP 返回顺序。
- 空结果返回 `"cookies":[]` + 成功，不是错误。
- 某个 url 解析不出 host 时返回 `BAD_PARAMS`。

## pdf

`Page.printToPDF`，不带额外参数（使用 Chromium 默认纸张/边距/背景设置）：

```json
{"op":"pdf"}
→ {"op":"pdf","data":"<base64>","bytes":12345}
```

- `data` 是 CDP 返回值原样透传，不落盘、不做二次编码。
- `bytes = len(data) * 3 / 4`，即按 base64 的 3 字节 / 4 字符估算；padding
  会造成 1–2 字节误差。这里刻意不再解码一次几十 MB 的 buffer。
- `data` 为空（页面没有可打印内容等）时返回 `bytes: 0`，不额外报错；
  CDP 本身报错则按 `CDP_ERROR` 透出。

## 错误码

| 码 | 场景 |
|---|---|
| `BAD_PARAMS` | 端口越界、`urls` 里的 URL 解析不出 host、未知 op |
| `CDP_LAUNCH_FAILED` | 可执行文件不存在/找不到、无法创建 profile、`Start` 失败、进程非零退出、10 秒内 `/json/version` 不就绪 |
| `CDP_UNREACHABLE` / `CDP_NO_TARGET` / `CDP_ERROR` | 与第一层一致：连接失败、没有页面目标、CDP 命令错误或结果结构不合法 |

## 自测结果

在本机（Windows）执行：

```text
go build ./...                                      OK
go vet ./internal/executor/                         OK
go test ./internal/executor/ -run 'TestBrowser' -v  全部通过
go test ./internal/executor/                        全部通过
GOOS=linux GOARCH=amd64 go build ./...              OK
```

`TestBrowserLaunchAssemblesArgs` 按契约在 Windows 上 skip。为了补上这块，
另外用一个 Windows helper exe 冒充浏览器走真实 `launch` 路径自测，确认参数
顺序、profile 创建、endpoint 返回和 detached 启动都正常（自测文件只在
`.tmp/`，没有入库）。

## 未覆盖 / 需要真机确认

- 当前 DSH 会话的进程沙箱禁止 Chromium 的 Mojo 命名管道，真实 Edge 一启动就
  在 `platform_channel.cc` 报 `拒绝访问`，因此 **launch 的真浏览器端口就绪**
  没有在本会话完成真机验证；这是沙箱限制，不是启动参数或代码路径的问题。
  需要在正常节点上跑一次 `launch` 后接 `targets` 确认。
- 10 秒内浏览器一直不监听、但进程仍存活的超时分支没有自动化测试（真实
  Chromium 正常时几百毫秒就绪，构造需要故意挂住的假浏览器）。
- Unix 上 detached 的实机行为（`Setsid`）只做了 linux/amd64 交叉编译，没有
  在 Linux 上跑契约里的 shell 脚本用例。
- macOS 的浏览器安装位置（`/Applications/...`）没有专门探测；当前只按契约
  走 PATH。explicit `executable` 仍然可用。
- launch 失败后不会杀掉已起的进程，也不会删除本次创建失败的临时 profile；
  超时场景下浏览器可能仍在后台。当前按「失败即交还调用方处理」实现，未做
  自动清理，避免误杀用户已有实例。
- cookies 的 `urls` 过滤只做 domain 匹配，不模拟浏览器的 path / secure /
  SameSite 可见性规则。
- pdf 没有暴露纸张、边距、背景、横向等 `printToPDF` 参数，只使用默认值。
