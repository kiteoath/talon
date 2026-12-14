# 浏览器选择（已迁移到 chromium / playwright）

> 本文件描述旧版 `chrome-headless-shell` 选择逻辑，**已被撤销**。
> 当前实现见 [BROWSER-RUNTIME.md](BROWSER-RUNTIME.md)。

现行规则摘要：

- `browser_executable` 手动路径优先级最高；不存在时直接失败，不回退。
- `browser_runtime` 可选 `""`（自动探测）/ `chromium` / `playwright`。
- `chromium` 运行时使用 `<data-dir>/browsers/chromium/` 下的完整 Chrome for
  Testing 构建；`playwright` 运行时使用 `<data-dir>/browsers/playwright/`
  或系统 ms-playwright 缓存。
- `ensure` op 接受 `{"op":"ensure","runtime":"chromium"|"playwright"}`。
- 两个运行时都是完整浏览器，`headless=true` 时统一追加 `--headless=new`。
- 自动探测顺序仍是 Edge → Chrome → PATH 中的 msedge / chrome / chromium。

`source` 取值：`explicit` / `config` / `runtime-chromium` /
`runtime-playwright` / `auto`。
