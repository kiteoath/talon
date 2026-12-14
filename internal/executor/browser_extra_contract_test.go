package executor

// browser.cdp 第二层契约（批次 3）：launch / cookies / pdf。
// 主 agent 编写，实现方不许改。
//
// launch 负责「代起一个带独立 profile 的浏览器」——Chromium 136+ 在默认
// user-data-dir 下硬禁远程调试，用户自己开很容易踩空，所以节点要能代劳。
// cookies / pdf 是读登录态与导出页面，都是 CDP 现成命令。

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func runBrowserOp(t *testing.T, params map[string]any) (map[string]any, error) {
	t.Helper()
	return runBrowser(t, params)
}

func TestBrowserLaunchRejectsMissingExecutable(t *testing.T) {
	_, err := runBrowserOp(t, map[string]any{
		"op":         "launch",
		"executable": filepath.Join(t.TempDir(), "no-such-browser.exe"),
	})
	if err == nil {
		t.Fatal("可执行文件不存在时必须报错")
	}
	if !strings.Contains(err.Error(), "CDP_LAUNCH_FAILED") {
		t.Fatalf("错误串要带 CDP_LAUNCH_FAILED，得到 %q", err.Error())
	}
}

func TestBrowserLaunchValidatesPort(t *testing.T) {
	_, err := runBrowserOp(t, map[string]any{
		"op":         "launch",
		"executable": os.Args[0], // 任意存在的文件，过掉存在性检查
		"port":       70000,
	})
	if err == nil {
		t.Fatal("端口越界必须报错")
	}
	if !strings.Contains(err.Error(), "BAD_PARAMS") {
		t.Fatalf("端口越界应报 BAD_PARAMS，得到 %q", err.Error())
	}
}

// launch 成功后必须返回 endpoint 和 profile_dir，调用方拿它去调其余 op。
// 参数装配用 shell 脚本冒充浏览器来验；Windows 上没法这么干（.cmd 要过
// cmd.exe），交给真机联调覆盖。
func TestBrowserLaunchAssemblesArgs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 上无法用脚本冒充浏览器可执行文件")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "args.txt")
	script := filepath.Join(dir, "fake-browser.sh")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + marker + "'\nexit 0\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	out, err := runBrowserOp(t, map[string]any{
		"op":          "launch",
		"executable":  script,
		"profile_dir": filepath.Join(dir, "profile"),
		"port":        9433,
		"headless":    true,
	})
	if err != nil {
		t.Fatalf("launch 失败：%v", err)
	}
	if out["endpoint"] != "http://127.0.0.1:9433" {
		t.Fatalf("endpoint = %v", out["endpoint"])
	}
	if !strings.Contains(toStr(out["profile_dir"]), "profile") {
		t.Fatalf("profile_dir = %v", out["profile_dir"])
	}

	// launch 是异步起的，脚本可能还没写完 marker，轮询等一下
	deadline := time.Now().Add(3 * time.Second)
	var text string
	for time.Now().Before(deadline) {
		if data, rerr := os.ReadFile(marker); rerr == nil && len(data) > 0 {
			text = string(data)
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if text == "" {
		t.Fatal("假浏览器没收到任何参数（marker 文件为空）")
	}
	for _, want := range []string{"--remote-debugging-port=9433", "--user-data-dir=", "--headless"} {
		if !strings.Contains(text, want) {
			t.Fatalf("启动参数缺 %q，实际：%s", want, text)
		}
	}
}

func TestBrowserCookiesMapsFields(t *testing.T) {
	f, srv := newFakeCDP(t)
	f.reply["Storage.getCookies"] = map[string]any{
		"cookies": []any{
			map[string]any{
				"name": "z_c0", "value": "tok", "domain": ".example.com",
				"path": "/", "expires": 1799999999.0, "httpOnly": true, "secure": true,
			},
		},
	}

	out, err := runBrowserOp(t, map[string]any{"op": "cookies", "endpoint": srv.URL})
	if err != nil {
		t.Fatalf("cookies 失败：%v", err)
	}
	if !f.has("Storage.getCookies") {
		t.Fatal("没发 Storage.getCookies —— httpOnly 的 cookie 只有它拿得到")
	}
	list, ok := out["cookies"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("cookies = %#v", out["cookies"])
	}
	c, _ := list[0].(map[string]any)
	if c["name"] != "z_c0" || c["domain"] != ".example.com" {
		t.Fatalf("字段映射不对：%#v", c)
	}
	if c["httpOnly"] != true {
		t.Fatalf("httpOnly 丢了：%#v", c)
	}
}

func TestBrowserCookiesEmptyIsNotError(t *testing.T) {
	f, srv := newFakeCDP(t)
	f.reply["Storage.getCookies"] = map[string]any{"cookies": []any{}}

	out, err := runBrowserOp(t, map[string]any{"op": "cookies", "endpoint": srv.URL})
	if err != nil {
		t.Fatalf("空 cookie 不该报错：%v", err)
	}
	if list, ok := out["cookies"].([]any); !ok || len(list) != 0 {
		t.Fatalf("cookies = %#v，期望空数组", out["cookies"])
	}
}

func TestBrowserPDFReturnsBase64(t *testing.T) {
	f, srv := newFakeCDP(t)
	f.reply["Page.printToPDF"] = map[string]any{"data": "JVBERi0="}

	out, err := runBrowserOp(t, map[string]any{"op": "pdf", "endpoint": srv.URL})
	if err != nil {
		t.Fatalf("pdf 失败：%v", err)
	}
	if !f.has("Page.printToPDF") {
		t.Fatal("没发 Page.printToPDF")
	}
	if out["data"] != "JVBERi0=" {
		t.Fatalf("data = %v", out["data"])
	}
	if toFloat(out["bytes"]) <= 0 {
		t.Fatalf("bytes 没算出来：%v", out["bytes"])
	}
}

// 七个老 op 的未知 op 提示要把新 op 也列进去。
func TestBrowserUnknownOpMentionsNewOps(t *testing.T) {
	_, srv := newFakeCDP(t)
	_, err := runBrowserOp(t, map[string]any{"op": "teleport", "endpoint": srv.URL})
	if err == nil {
		t.Fatal("未知 op 必须报错")
	}
	for _, want := range []string{"launch", "cookies", "pdf"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("未知 op 的提示里应列出 %q，得到 %q", want, err.Error())
		}
	}
}
