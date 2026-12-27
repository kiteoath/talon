# 桌面操作 computer.act（⑧c）

## 状态

已完成并验收。`SendInput` 注入，Windows only。

## 接口

见 `PROTOCOL.md` 第 5.7 节：

```
computer.act
  {"action":"click","x":100,"y":200,"button":"left","count":1}
  {"action":"type","text":"hello 世界"}
  {"action":"key","keys":"ctrl+a"}
  {"action":"scroll","x":100,"y":200,"delta":-3}
  {"action":"drag","from_x":10,"from_y":10,"to_x":200,"to_y":200,"duration_ms":300}
→ {"ok":true,"action":"click","screen":{"width":1440,"height":900}}
```

## 实现要点

| 点 | 做法 |
|---|---|
| 注入 | `SendInput`，鼠标绝对坐标按虚拟桌面归一化；键盘用扫描码，非 ASCII 走 `KEYEVENTF_UNICODE` |
| 锁屏 | 每个 action 前 `OpenInputDesktop` 探测，失败返回 `DESKTOP_LOCKED`（exit 1），不注入任何东西 |
| 原子性 | 包级互斥锁，组合键与拖拽不会与并发调用交错 |
| 拖拽 | 按下 → 至少 10 步插值移动 → 抬起，中途失败也会释放左键 |
| 平台 | 仅 Windows 声明能力；非 Windows 返回 `unsupported platform` |

改动文件：`internal/executor/{executor.go,computer_windows.go,computer_other.go,computer_windows_test.go}`、`internal/ui/app.go`（能力中文描述）。

## 验收

`scripts/verify/verify-computer.py` + `scripts/verify/verify-computer-harness.ps1`：起一个 WinForms 窗口（自己写控件屏幕坐标），用 `computer.act` 真点、真打字、真按键，再读窗口状态确认：

```
12/12 通过  ALL PASS
  ✓ click 命中按钮（窗口标题变 clicked-ok）
  ✓ type 输入 "hello 世界"（中文经 KEYEVENTF_UNICODE 正确落进 TextBox）
  ✓ key ctrl+a / alt+f4（窗口被关闭，进程 rc=0）
  ✓ scroll 返回 ok
  ✓ 缺 y 参数被拒（invalid params）
  ✓ caps 含 computer.act
```

生产冒烟（连 18790，只用安全动作）：click 桌面角落、key esc、参数校验，`21/21 ALL PASS`。

回归：`scripts/verify/verify.py` 21/21、`scripts/verify/verify-pty.py` 13/13、`scripts/verify/verify-proc.py` 14/14、`go test ./...` 全绿、Linux 交叉编译通过。

## 已知限制

真实锁屏状态的端到端未实测（锁屏后无人解锁会破坏后续自测）。覆盖方式：`OpenInputDesktop` 探测在当前桌面返回成功，锁屏分支由单测 `TestComputerActLocked` 验证输出 `DESKTOP_LOCKED` 且 exit 1。
