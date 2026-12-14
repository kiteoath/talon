package executor

// 进程树清理契约（第八批修复）。主 agent 编写，实现方不许改。
//
// 背景：`exec.CommandContext` 在 ctx 到期时只 kill 直接子进程。
// 实测 `cmd /c ping -n 60 127.0.0.1` 配 --timeout 3s，超时后 ping.exe 仍在跑，
// 父进程已死 —— 孙进程脱管。
//
// 本测试起一棵「外层 → 孙进程」的树，让外层超时，断言孙进程也被清掉。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// treeCommand 返回一段「起一个长命孙进程、把它的 PID 写进 pidFile、外层自己睡」的命令。
func treeCommand(pidFile string) string {
	if runtime.GOOS == "windows" {
		// ping 到一个 TEST-NET 地址，保证它真的挂 60 秒而不是秒回。
		return fmt.Sprintf(
			`$p = Start-Process -PassThru -FilePath ping -ArgumentList '-n','60','192.0.2.1'; `+
				`$p.Id | Set-Content -Path '%s'; Start-Sleep -Seconds 60`, pidFile)
	}
	// sh 里 `&` 起的是孙进程，$! 是它的 pid
	return fmt.Sprintf(`sleep 60 & echo $! > '%s'; wait`, pidFile)
}

func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return 0
}

func TestShellExecTimeoutKillsProcessTree(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")

	params, _ := json.Marshal(map[string]any{
		"command":    treeCommand(pidFile),
		"timeout_ms": 3000,
	})
	res, _ := Run(context.Background(), "shell.exec", params, nil)
	if !res.TimedOut {
		t.Fatalf("期望超时（TimedOut=true），实际 exit=%d", res.ExitCode)
	}

	grandchild := readPIDFile(t, pidFile)
	if grandchild == 0 {
		t.Skip("没拿到孙进程 PID（命令可能还没起完），跳过——不算通过")
	}

	// 给 kill 一点时间落地
	time.Sleep(1500 * time.Millisecond)
	if processAlive(grandchild) {
		// 收拾现场，别把孤儿留在机器上
		killPID(grandchild)
		t.Fatalf("孙进程 pid=%d 在超时后仍存活 —— 进程树没被清理", grandchild)
	}
}

// 命令正常结束（没超时）时不能误杀，也不能因为加了进程树管理而出错。
func TestShellExecNormalExitUnaffected(t *testing.T) {
	params, _ := json.Marshal(map[string]any{
		"command":    "echo tree-ok",
		"timeout_ms": 15000,
	})
	var buf []byte
	res, err := Run(context.Background(), "shell.exec", params, func(ch Chunk) {
		buf = append(buf, ch.Data...)
	})
	if err != nil {
		t.Fatalf("正常命令报错：%v", err)
	}
	if res.ExitCode != 0 || res.TimedOut {
		t.Fatalf("exit=%d timedOut=%v", res.ExitCode, res.TimedOut)
	}
	if !strings.Contains(string(buf), "tree-ok") {
		t.Fatalf("输出丢了：%q", buf)
	}
}

// 非零退出码要原样透传，不能被进程树逻辑吞掉。
func TestShellExecNonZeroExitStillReported(t *testing.T) {
	cmd := "exit 7"
	if runtime.GOOS == "windows" {
		cmd = "exit 7"
	}
	params, _ := json.Marshal(map[string]any{"command": cmd, "timeout_ms": 15000})
	res, err := Run(context.Background(), "shell.exec", params, nil)
	if err != nil {
		t.Fatalf("不该返回 error：%v", err)
	}
	if res.ExitCode != 7 {
		t.Fatalf("exit=%d，期望 7", res.ExitCode)
	}
}
