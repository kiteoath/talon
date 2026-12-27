# notify（二期 ②）

## 状态

已完成并验收。当前环境实际使用**托盘气泡**通道（`method: bubble`）。

## 接口

见 `PROTOCOL.md` 第 5.8 节：

```
notify {"title":"...","body":"...","sound":true,"duration":"short"}
→ {"ok":true,"method":"bubble|toast|msg","duration_ms":36}
```

## 实现要点

| 点 | 做法 |
|---|---|
| 通道优先级 | WinRT toast → 托盘气泡（`Shell_NotifyIcon`）→ `msg.exe`，失败逐级降级 |
| 返回 | 实际用到的通道写进 `method`，`duration_ms` 是整次调用耗时 |
| 超长 | 标题 64 / 正文 256 字符截断，不报错 |
| 超时 | 5 秒上限，不等通知消失 |
| 无通道 | `NOTIFY_UNAVAILABLE` + exit 1 |
| 平台 | 仅 Windows 声明能力；非 Windows 返回 `unsupported platform` |

改动文件：`internal/executor/{executor.go,notify.go,notify_windows.go,notify_other.go,notify_windows_test.go}`。

## 验收

`scripts/verify/verify-notify.py`（随机端口 + 临时目录）：

```
9/9 通过  ALL PASS
  ✓ caps 含 notify
  ✓ notify 返回 ok，method=bubble，36ms
  ✓ 截图确认气泡真的弹出（notify-shot.png：Talon 验收 / notify 通道自测）
  ✓ 超长标题/正文截断不报错
  ✓ 缺 title → invalid params
  ✓ 连发 5 条 5/5、0.13s、hub 不崩
```

生产冒烟（连 18790）：`{"ok":true,"method":"bubble","duration_ms":23}`。

回归：`scripts/verify/verify.py` 21/21、`scripts/verify/verify-pty.py` 13/13、`scripts/verify/verify-proc.py` 14/14、`scripts/verify/verify-computer.py` 12/12、`scripts/verify/verify-pair.py` 11/11。

## 关于 dsh 的阻塞报告

dsh 的沙箱里没有 Explorer / ShellExperienceHost（`Shell_NotifyIcon` 被拒、`msg.exe` Error 5、toast 无 package identity），因此它写了 `BLOCKED-NOTIFY.md`。本机交互桌面有 Explorer，实际验收在我这边完成，托盘气泡通道可用。

这也说明一件有用的事：**notify 能否用取决于目标机有没有桌面外壳**，在无 Explorer 的纯服务会话里应该返回 `NOTIFY_UNAVAILABLE`，而不是假装成功。
