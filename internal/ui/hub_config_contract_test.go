package ui

// hub 配置保存的契约测试（阶段 A）。由主 agent 编写，实现方不许修改。
//
// 覆盖：端口只读、可选键能落盘并被 config.Load 读回、未知键与 node 侧键一个不丢。
// 依赖 hub_test.go 里已有的夹具（newTestHub 等），实现方不许改那个文件。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"talon/internal/config"
)

// writeConfigText 直接落一份 config.toml 文本，用来构造「含未知键」的现场。
func writeConfigText(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path(dir), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readConfigText(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(config.Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const hubFixtureToml = `# fixture
node_token = "tln_hub_secret"
hub = "wss://example/talon-hub"
token = "tln_node_token"
name = "my-node"
node_id = "n_deadbeef"
port = 18790
fail_threshold = 5
fail_window = "5m"
lockout = "15m"
trusted_proxies = ["127.0.0.1"]
custom_key = "keep-me"
`

func TestSaveHubConfigRejectsPortChange(t *testing.T) {
	dir := t.TempDir()
	writeConfigText(t, dir, hubFixtureToml)
	c := NewCore(dir)
	h := NewHub(c)

	cfg := h.GetHubConfig()
	cfg.Port = 19999
	res := h.SaveHubConfig(cfg)
	if res.OK {
		t.Fatal("改端口必须被拒（端口只能靠 --port 与重启改）")
	}
	if !strings.Contains(res.Message, "8888") && !strings.Contains(res.Message, "端口") {
		t.Fatalf("拒绝原因要说清是端口问题，得到 %q", res.Message)
	}

	cfg.Port = 18790
	cfg.FailThreshold = 9
	cfg.FailWindow = "10m"
	cfg.Lockout = "1h"
	cfg.TrustedProxies = []string{"127.0.0.1", "10.0.0.5"}
	if res := h.SaveHubConfig(cfg); !res.OK {
		t.Fatalf("正常保存失败：%s", res.Message)
	}

	v, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.FailThreshold != 9 || v.FailWindow != "10m" || v.Lockout != "1h" {
		t.Fatalf("阈值/窗口/封禁没写回：%+v", v)
	}
	if len(v.TrustedProxies) != 2 || v.TrustedProxies[1] != "10.0.0.5" {
		t.Fatalf("trusted_proxies 没写回：%v", v.TrustedProxies)
	}
	if v.HubPort != 18790 {
		t.Fatalf("port 被动了：%d", v.HubPort)
	}
}

func TestSaveHubConfigDoesNotTouchNodeSide(t *testing.T) {
	dir := t.TempDir()
	writeConfigText(t, dir, hubFixtureToml)
	c := NewCore(dir)
	h := NewHub(c)

	cfg := h.GetHubConfig()
	cfg.FailThreshold = 3
	if res := h.SaveHubConfig(cfg); !res.OK {
		t.Fatalf("保存失败：%s", res.Message)
	}

	text := readConfigText(t, dir)
	for _, want := range []string{
		`node_token = "tln_hub_secret"`,
		`hub = "wss://example/talon-hub"`,
		`token = "tln_node_token"`,
		`name = "my-node"`,
		`node_id = "n_deadbeef"`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("node 侧键被改动，缺少 %s\n---\n%s", want, text)
		}
	}
}

// 未知键（本包不认识的 TOML 行）必须原样保留，否则用户手写的配置会被吃掉。
func TestSaveHubConfigPreservesUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	writeConfigText(t, dir, hubFixtureToml)
	c := NewCore(dir)
	h := NewHub(c)

	cfg := h.GetHubConfig()
	cfg.Lockout = "30m"
	if res := h.SaveHubConfig(cfg); !res.OK {
		t.Fatalf("保存失败：%s", res.Message)
	}

	if text := readConfigText(t, dir); !strings.Contains(text, `custom_key = "keep-me"`) {
		t.Fatalf("未知键被吃掉了：\n%s", text)
	}
}

// 空值不该把已有键清空（阈值类字段留空 = 不改）。
func TestSaveHubConfigEmptyValuesKeepExisting(t *testing.T) {
	dir := t.TempDir()
	writeConfigText(t, dir, hubFixtureToml)
	c := NewCore(dir)
	h := NewHub(c)

	cfg := h.GetHubConfig()
	cfg.FailThreshold = 0
	cfg.FailWindow = ""
	cfg.Lockout = ""
	if res := h.SaveHubConfig(cfg); !res.OK {
		t.Fatalf("保存失败：%s", res.Message)
	}

	v, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.FailThreshold != 5 || v.FailWindow != "5m" || v.Lockout != "15m" {
		t.Fatalf("空值把已有配置清掉了：%+v", v)
	}
}

// 保存成功后要能立刻被 GetHubConfig 读回（同一进程内）。
func TestSaveHubConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	writeConfigText(t, dir, hubFixtureToml)
	c := NewCore(dir)
	h := NewHub(c)

	cfg := h.GetHubConfig()
	cfg.FailThreshold = 11
	cfg.FailWindow = "2m"
	cfg.Lockout = "45m"
	cfg.PublicURL = "https://hub.example"
	if res := h.SaveHubConfig(cfg); !res.OK {
		t.Fatalf("保存失败：%s", res.Message)
	}

	got := h.GetHubConfig()
	if got.FailThreshold != 11 || got.FailWindow != "2m" || got.Lockout != "45m" {
		t.Fatalf("回读不一致：%+v", got)
	}
	if got.PublicURL != "https://hub.example" {
		t.Fatalf("public_url 回读不一致：%q", got.PublicURL)
	}
	if filepath.Base(got.ConfigPath) != "config.toml" {
		t.Fatalf("ConfigPath 不对：%q", got.ConfigPath)
	}
}
