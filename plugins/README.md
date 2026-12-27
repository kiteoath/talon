# plugins/ — 给各个 agent 用的 Talon 插件

一个 agent 一个目录，各自独立可装/可发。本仓库是**唯一源码**；装到 agent 里的那几份都是「安装产物」，不要手改。

| 目录 | 宿主 | 形态 |
|---|---|---|
| `hermes/` | Hermes Agent | `plugin.yaml` + `__init__.py`（10 个 `talon_*` 工具）+ `dashboard/plugin_api.py`（插件后端）+ `desktop/plugin.js`（桌面面板） |
| `dsh/` | DeepSeek Harness | cordis 插件包：host 半边注册工具，client 半边（`dsh.client`）提供同款 UI |

## Hermes

```powershell
# 装 / 更新（GitHub 源，需要能访问 github；直连不通时设 HTTPS_PROXY）
hermes plugins install kiteoath/talon/plugins/hermes --enable
hermes plugins update talon

# 开发期：直接从本地仓库装（会有一条 insecure/local URL 警告，不拦）
hermes plugins install "file:///C:/Projects/talon#plugins/hermes" --force --enable
```

- 安装目录：`%LOCALAPPDATA%\hermes\plugins\talon\` —— **目录名必须叫 `talon`**（Hermes 要求安装目录名 = 插件 id，也就是 `plugin.yaml` 的 `name`）。
- `desktop/` 半边由 Hermes 的 unified-package 机制自动 materialize 到 `%LOCALAPPDATA%\hermes\desktop-plugins\talon\`，不要手拷。
- 改了 `dashboard/plugin_api.py`（后端）要重启 gateway 才生效；`plugin.js` 是热加载。
- 版本跟 Talon 主版本走（`plugin.yaml` 的 `version`）。

## dsh

```powershell
# 仓库根下执行（pnpm 把它 link 进 profile，并在 dsh.profile.bundles 追加 talon-dsh-plugin）
dsh plugin --profile coder add ./plugins/dsh   # 工具（headless / coder profile）
dsh plugin --profile web add ./plugins/dsh     # 带 Web UI 的 profile

dsh --profile coder --dump-config | Select-String talon   # 验证：应出现 id: talon 行
dsh plugin --profile coder remove talon-dsh-plugin        # 卸载
```

- 包名 `talon-dsh-plugin`，见 `plugins/dsh/README.md`（10 个 `talon_*` 工具 + Web Client 的 Talon 管理页）。
- 桌面版（Electron）用 `desktop` profile，CLI 拒装：手动 `cd ~/.dsh/profiles/desktop && pnpm add link:C:/Projects/talon/plugins/dsh`，再把 `talon-dsh-plugin` 追加到 `package.json` 的 `dsh.profile.bundles`，重启桌面版即可（侧栏 Talon 已验证）。
- 装法是 `link:` 到本目录，改插件代码后重启 dsh 即生效，不用重装。

## 约定

- 插件通过 hub 的 HTTP 管理 API（默认 `http://127.0.0.1:18790`，令牌取 `config.toml` 的 `node_token`，可用 `TALON_HUB_URL` / `TALON_HUB_TOKEN` 覆盖）工作，**不直接碰 hub 的数据文件**。
- 新增一个 agent 的插件：建 `plugins/<agent>/`，在 README 里写清「怎么装、怎么更新、依赖什么」。
