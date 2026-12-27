# Talon — DeepSeek Harness (dsh) 插件

`talon-dsh-plugin` 是一个 dsh 组合包（bundle）：host 半边注册 10 个 `talon_*` 工具，client 半边在 dsh Web Client 里加一个 **Talon** 侧栏入口和节点管理页。功能与 `plugins/hermes/` 的 Hermes 面板对齐。

## 安装

在 Talon 仓库根目录：

```powershell
dsh plugin --profile coder add ./plugins/dsh
# 需要 Web UI 的 profile（例如 web）也装一份：
dsh plugin --profile web add ./plugins/dsh
```

安装后 `~/.dsh/profiles/<name>/package.json` 的 `dsh.profile.bundles` 会多出 `talon-dsh-plugin`，依赖里是 `link:` 到本目录。验证：

```powershell
dsh --profile coder --dump-config
# 配置里应出现 id: talon / name: talon-dsh-plugin 的插入行
```

桌面版（Electron）用自己的 `desktop` profile，`dsh plugin --profile desktop` 会被 CLI 拒（desktop 由 Electron 独占）——手动装：

```powershell
cd ~/.dsh/profiles/desktop
pnpm add link:C:/Projects/talon/plugins/dsh        # link 进 node_modules
# 再把 "talon-dsh-plugin" 追加到 package.json 的 dsh.profile.bundles 末尾
```
重启桌面版：侧栏出现 **Talon**，页面数据、执行、配对码弹窗都可用（Electron 把 `dsh-app://app` 的 fetch 转发到 desktop host 的 webServer，`/talon-api` 同源路由在桌面版一样通）。

卸载：

```powershell
dsh plugin --profile coder remove talon-dsh-plugin
```

## 配置（环境变量）

host 半边直接读进程环境，无需改 `cordis.patch.yml`：

| 变量 | 默认 | 说明 |
|---|---|---|
| `TALON_HUB_URL` | `http://127.0.0.1:18790` | Talon hub 管理 API 地址 |
| `TALON_HUB_TOKEN` | 读 `config.toml` 的 `node_token` | 覆盖令牌 |
| `TALON_DATA_DIR` | — | 优先查找 `config.toml` 的目录 |
| `TALON_INSTALL_BASE` | `https://dashboard.kites.zone` | 添加节点弹窗里的一键安装脚本域名 |

找不到 `TALON_HUB_TOKEN` 时，按顺序查找 `TALON_DATA_DIR`、`C:\Programs\talon`、`~/talon`、`/opt/talon`、`/usr/local/talon` 下的 `config.toml` 并读取 `node_token`。

## 10 个工具

名字、参数和说明对齐 `plugins/hermes/__init__.py` 的 `TOOLS` 表：

| 工具 | 说明 |
|---|---|
| `talon_nodes` | 列出节点、在线状态、平台、标签、能力 |
| `talon_exec` | 在节点上执行 shell 命令（PowerShell / bash） |
| `talon_fs_list` | 列出节点目录 |
| `talon_fs_read` | 读节点文件（offset/limit 分段，UTF-8 / 二进制判定） |
| `talon_fs_write` | 写节点文件（utf8/base64、append、mkdirs） |
| `talon_screenshot` | 截节点屏幕并保存本地，返回 `path` 给 `read_image` |
| `talon_browser` | 通过节点调试端口操作浏览器（tabs/open/snapshot/screenshot/evaluate/act） |
| `talon_process` | 后台进程托管（start/list/log/kill） |
| `talon_computer` | 鼠标键盘操作（click/type/key/scroll/drag） |
| `talon_notify` | 节点系统通知 |

每个工具都声明了 `output.schema`（规范 JSON 值，PTC / 程序调用可读）和 `output.render`（模型可读文本，例如 exec 带 `exit_code` / `duration_ms` / `output`）。截图保存到系统临时目录下的 `talon-shots/`，返回的 `path` 可直接交给 dsh 的 `read_image`。

## Web Client 半边（UI）

`package.json` 的 `dsh.client` 声明 `platform: web`，`exports["./client"]` 是手写的 lazy-CJS bundle（`window.__ModuleLoader__.load`）：

- 在 `sidebar.panellist` 注册 `Talon`（id `talon`），在 `main` 注册同 id 的管理页；
- 顶栏：hub 在线点、地址、protocol/version、刷新、+ 添加节点；
- 待批准节点区：批准连接 / 拒绝；
- 节点列表：状态、名称、平台、tags、能力（前 3 个 + N）；
- 节点详情：ID、状态、最后在线、标签、全部能力；
- 执行：命令框（Ctrl+Enter）、快捷命令、exit / 耗时 / 字符数 / 输出；
- 移除节点：二次确认，`local` 禁用；
- 添加节点弹窗：`POST /pair/code` 生成配对码 + Windows/Linux 一键安装命令。

### 数据通道

浏览器半边不持有 hub 令牌，也不直连 hub（避免 CORS）。host 半边在 `webServer` 存在时（`ctx.inject(['webServer'], ...)` 可选注入，无 GUI 的 profile 不受影响）注册同源前缀路由 `/talon-api`，把以下请求转发到 hub（令牌只在 host 进程读取）：

```
GET    /talon-api/health
GET    /talon-api/config
GET    /talon-api/nodes
POST   /talon-api/nodes/:id/approve
POST   /talon-api/nodes/:id/reject
DELETE /talon-api/nodes/:id
PATCH  /talon-api/nodes/:id/tags   -> hub PATCH /nodes/:id {tags}
POST   /talon-api/pair/code
POST   /talon-api/invoke
POST   /talon-api/admin/token/reset
```

路由优先用 `connection.requestRejection(req)` 做 dsh 的 Host/Origin + 浏览器会话校验；没有 `connection` 服务时只放行回环地址。

## 文件

| 文件 | 作用 |
|---|---|
| `package.json` | 组合包 manifest：`dsh.bundle.patch` + `dsh.client` + `engines.dsh` + `@deepseek-ai/dsh-tools` peer |
| `cordis.patch.yml` | 插入 `id: talon` 的插件行 |
| `index.js` | host 半边：10 个 `defineTool` + `/talon-api` 代理 + hub 令牌读取 |
| `client.js` | 浏览器半边：侧栏入口 + Talon 管理页 |
| `icon.svg` / `locale/*.json` | 插件管理器展示信息 |
| `README.md` | 本文件 |

## 已知限制

- 桌面版（Electron，`desktop` profile）已验证：侧栏 Talon、节点列表、执行、配对码弹窗都通（Electron 把 `dsh-app://app` 的 fetch 经主进程转发到 desktop host 的 webServer）。
- `/talon-api` 依赖 dsh 的 `webServer` 服务；无 Web 服务的 profile 只提供工具，不提供 UI 路由。
- 配对码弹窗里的安装脚本地址来自 `TALON_INSTALL_BASE` / `https://dashboard.kites.zone`，只做展示与复制，不在本地执行。
