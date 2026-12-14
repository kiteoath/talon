package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSaveStartMinimized(t *testing.T) {
	dir := t.TempDir()
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_x", Name: "n", StartMinimized: true}); err != nil {
		t.Fatal(err)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !v.StartMinimized || v.Hub != "ws://h/hub" || v.Token != "tln_x" || v.Name != "n" {
		t.Fatalf("values = %+v", v)
	}
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_x", Name: "n"}); err != nil {
		t.Fatal(err)
	}
	v, _ = Load(dir)
	if v.StartMinimized {
		t.Fatal("start_minimized was not removed")
	}
}

func TestSaveNodeTokenPreservesOtherSettings(t *testing.T) {
	dir := t.TempDir()
	if err := SaveNode(dir, Values{
		Hub: "ws://h/hub", Token: "tln_old", Name: "n", PairCode: "ABCD-1234", StartMinimized: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := SaveNodeToken(dir, "tln_p_new"); err != nil {
		t.Fatal(err)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.Token != "tln_p_new" || v.Hub != "ws://h/hub" || v.Name != "n" || !v.StartMinimized {
		t.Fatalf("values = %+v", v)
	}
	if v.PairCode != "ABCD-1234" {
		t.Fatalf("pair_code = %q", v.PairCode)
	}
}

func TestSaveNodePairCodeRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_x", Name: "n", PairCode: "ABCD-1234"}); err != nil {
		t.Fatal(err)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.PairCode != "ABCD-1234" {
		t.Fatalf("pair_code = %q", v.PairCode)
	}
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_x", Name: "n"}); err != nil {
		t.Fatal(err)
	}
	v, _ = Load(dir)
	if v.PairCode != "" {
		t.Fatalf("pair_code was not removed: %q", v.PairCode)
	}
}

func TestGeneratePairTokenPrefix(t *testing.T) {
	token, err := GeneratePairToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(token) < len("tln_p_")+40 || token[:len("tln_p_")] != "tln_p_" {
		t.Fatalf("token = %q", token)
	}
}

func TestSaveNodePreservesHubToken(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(dir), []byte("node_token = \"tln_hub\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_x", Name: "n"}); err != nil {
		t.Fatal(err)
	}
	v, _ := Load(dir)
	if v.NodeToken != "tln_hub" {
		t.Fatalf("node_token = %q", v.NodeToken)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.toml")); err != nil {
		t.Fatal(err)
	}
}

func TestDashboardURLSurvivesHubAndNodeSaves(t *testing.T) {
	dir := t.TempDir()
	handWritten := "node_token = \"tln_hub\"\n" +
		"dashboard_url = \"https://dashboard.example/ui\"\n"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(dir), []byte(handWritten), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveHub(dir, "tln_new"); err != nil {
		t.Fatal(err)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.NodeToken != "tln_new" || v.DashboardURL != "https://dashboard.example/ui" {
		t.Fatalf("after SaveHub: %+v", v)
	}
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_x", Name: "n"}); err != nil {
		t.Fatal(err)
	}
	v, _ = Load(dir)
	if v.DashboardURL != "https://dashboard.example/ui" {
		t.Fatalf("after SaveNode dashboard_url = %q", v.DashboardURL)
	}
}

func TestCUADriverPathRoundTripAndSurvivesSaves(t *testing.T) {
	dir := t.TempDir()
	const driver = `C:\tools\cua-driver\cua-driver.exe`
	if err := SaveNode(dir, Values{
		Hub: "ws://h/hub", Token: "tln_x", Name: "n", CUADriverPath: driver,
	}); err != nil {
		t.Fatal(err)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.CUADriverPath != driver {
		t.Fatalf("cua.driver_path = %q", v.CUADriverPath)
	}
	if err := SaveNodeToken(dir, "tln_p_new"); err != nil {
		t.Fatal(err)
	}
	v, _ = Load(dir)
	if v.CUADriverPath != driver {
		t.Fatalf("cua.driver_path after SaveNodeToken = %q", v.CUADriverPath)
	}
	if err := SaveHub(dir, "tln_hub"); err != nil {
		t.Fatal(err)
	}
	v, _ = Load(dir)
	if v.CUADriverPath != driver {
		t.Fatalf("cua.driver_path after SaveHub = %q", v.CUADriverPath)
	}
}

func TestPolicyFieldsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := Values{
		Hub: "ws://h/hub", Token: "tln_x", Name: "n",
		DisabledCaps:       []string{"computer.act", "shell.exec"},
		ShellAllowlist:     []string{"echo", "cat"},
		ShellDenylist:      []string{"curl"},
		FsAllowPaths:       []string{`C:\Temp\allowed`, "/tmp/allowed"},
		ExecTimeoutSeconds: 12,
		AllowElevated:      true,
	}
	if err := SaveNode(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.DisabledCaps) != 2 || got.DisabledCaps[0] != "computer.act" || got.DisabledCaps[1] != "shell.exec" {
		t.Fatalf("disabled_caps = %v", got.DisabledCaps)
	}
	if len(got.ShellAllowlist) != 2 || got.ShellAllowlist[0] != "echo" || got.ShellAllowlist[1] != "cat" {
		t.Fatalf("shell_allowlist = %v", got.ShellAllowlist)
	}
	if len(got.ShellDenylist) != 1 || got.ShellDenylist[0] != "curl" {
		t.Fatalf("shell_denylist = %v", got.ShellDenylist)
	}
	if len(got.FsAllowPaths) != 2 || got.FsAllowPaths[0] != `C:\Temp\allowed` || got.FsAllowPaths[1] != "/tmp/allowed" {
		t.Fatalf("fs_allow_paths = %v", got.FsAllowPaths)
	}
	if got.ExecTimeoutSeconds != 12 || !got.AllowElevated {
		t.Fatalf("timeout=%d elevated=%v", got.ExecTimeoutSeconds, got.AllowElevated)
	}

	// Connection/pair saves construct Values without policy fields; those saves
	// must preserve the existing policy rather than silently resetting it.
	if err := SaveNode(dir, Values{Hub: "ws://new/hub", Token: "tln_new", Name: "n2"}); err != nil {
		t.Fatal(err)
	}
	got, _ = Load(dir)
	if len(got.DisabledCaps) != 2 || got.ExecTimeoutSeconds != 12 || !got.AllowElevated || len(got.FsAllowPaths) != 2 {
		t.Fatalf("policy lost by SaveNode: %+v", got)
	}
	// SaveHub may share the data directory and must preserve node policy too.
	if err := SaveHub(dir, "tln_hub"); err != nil {
		t.Fatal(err)
	}
	got, _ = Load(dir)
	if len(got.DisabledCaps) != 2 || len(got.ShellAllowlist) != 2 {
		t.Fatalf("policy lost by SaveHub: %+v", got)
	}
}

func TestSavePolicyClearsAndPreservesOtherKeys(t *testing.T) {
	dir := t.TempDir()
	handWritten := "node_token = \"tln_hub\"\n" +
		"hub = \"ws://h/hub\"\n" +
		"token = \"tln_x\"\n" +
		"name = \"box\"\n" +
		"# operator comment\n" +
		"disabled_caps = [\"computer.act\"]\n"
	if err := os.WriteFile(Path(dir), []byte(handWritten), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SavePolicy(dir, Values{
		DisabledCaps:       []string{"shell.exec"},
		ShellAllowlist:     []string{"echo"},
		ShellDenylist:      []string{"dir"},
		FsAllowPaths:       []string{`C:\Temp`},
		ExecTimeoutSeconds: 9,
		AllowElevated:      true,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# operator comment") ||
		!strings.Contains(string(raw), `node_token = "tln_hub"`) ||
		!strings.Contains(string(raw), `hub = "ws://h/hub"`) {
		t.Fatalf("SavePolicy rewrote unrelated keys:\n%s", raw)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.DisabledCaps) != 1 || got.DisabledCaps[0] != "shell.exec" {
		t.Fatalf("disabled_caps = %v", got.DisabledCaps)
	}
	if len(got.ShellAllowlist) != 1 || got.ShellAllowlist[0] != "echo" ||
		len(got.ShellDenylist) != 1 || got.ShellDenylist[0] != "dir" ||
		len(got.FsAllowPaths) != 1 || got.FsAllowPaths[0] != `C:\Temp` ||
		got.ExecTimeoutSeconds != 9 || !got.AllowElevated {
		t.Fatalf("policy after SavePolicy = %+v", got)
	}
	// Empty values clear the keys completely (empty = unrestricted).
	if err := SavePolicy(dir, Values{}); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(Path(dir))
	for _, key := range []string{"disabled_caps", "shell_allowlist", "shell_denylist", "fs_allow_paths", "exec_timeout_seconds", "allow_elevated"} {
		if strings.Contains(string(raw), key) {
			t.Fatalf("key %q was not cleared:\n%s", key, raw)
		}
	}
	if !strings.Contains(string(raw), `hub = "ws://h/hub"`) {
		t.Fatalf("unrelated key lost after clear:\n%s", raw)
	}
}

func TestLoadIgnoresSysInfoInDisabledCaps(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir), []byte(`disabled_caps = ["sys.info", "computer.act", "SYS.INFO"]`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.DisabledCaps) != 1 || v.DisabledCaps[0] != "computer.act" {
		t.Fatalf("disabled_caps = %v, want only computer.act", v.DisabledCaps)
	}
	// Even a direct caller asking SavePolicy to disable sys.info cannot persist it.
	if err := SavePolicy(dir, Values{DisabledCaps: []string{"sys.info", "shell.exec"}}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(Path(dir))
	if strings.Contains(string(raw), "sys.info") {
		t.Fatalf("sys.info was persisted: %s", raw)
	}
	v, _ = Load(dir)
	if len(v.DisabledCaps) != 1 || v.DisabledCaps[0] != "shell.exec" {
		t.Fatalf("disabled_caps after save = %v", v.DisabledCaps)
	}
}

func TestMergeDisabledCapsUnion(t *testing.T) {
	got := MergeDisabledCaps(
		[]string{"shell.exec", "sys.info"},
		[]string{"shell.exec", "computer.act"},
	)
	want := []string{"computer.act", "shell.exec"}
	if len(got) != len(want) {
		t.Fatalf("merged = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("merged = %v, want %v", got, want)
		}
	}
	// Either side disabling is enough; protected caps never appear.
	if got := MergeDisabledCaps(nil, []string{"fs.write"}); len(got) != 1 || got[0] != "fs.write" {
		t.Fatalf("hub-only union = %v", got)
	}
	if got := MergeDisabledCaps([]string{"fs.write"}, nil); len(got) != 1 || got[0] != "fs.write" {
		t.Fatalf("local-only union = %v", got)
	}
}
