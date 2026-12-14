package ui

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"talon/internal/audit"
	"talon/internal/config"
)

func capabilityByName(caps []Capability, name string) (Capability, bool) {
	for _, c := range caps {
		if c.Name == name {
			return c, true
		}
	}
	return Capability{}, false
}

func TestCapabilityPolicySaveAndRead(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, config.Values{Hub: "ws://h/hub", Token: "tln_x", Name: "box"})
	c := NewCore(dir)

	// Disabling a capability persists immediately to config.toml.
	res := c.SetCapabilityEnabled("shell.exec", false)
	if !res.OK {
		t.Fatalf("disable failed: %+v", res)
	}
	values, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(values.DisabledCaps) != 1 || values.DisabledCaps[0] != "shell.exec" {
		t.Fatalf("disabled_caps = %v", values.DisabledCaps)
	}
	if values.Hub != "ws://h/hub" || values.Token != "tln_x" {
		t.Fatalf("unrelated config keys changed: %+v", values)
	}
	caps := c.GetCapabilities()
	shell, ok := capabilityByName(caps, "shell.exec")
	if !ok {
		t.Fatal("GetCapabilities omitted shell.exec; editable list must include disabled caps")
	}
	if shell.Enabled || shell.DisabledBy != "local" {
		t.Fatalf("shell row = %+v", shell)
	}
	sysInfo, ok := capabilityByName(caps, "sys.info")
	if !ok || !sysInfo.Enabled || !sysInfo.Locked {
		t.Fatalf("sys.info row = %+v", sysInfo)
	}

	// sys.info cannot be disabled.
	res = c.SetCapabilityEnabled("sys.info", false)
	if res.Message == "" || !strings.Contains(res.Message, "sys.info") {
		t.Fatalf("sys.info disable message = %q", res.Message)
	}
	values, _ = config.Load(dir)
	if len(values.DisabledCaps) != 1 || values.DisabledCaps[0] != "shell.exec" {
		t.Fatalf("sys.info was persisted: %v", values.DisabledCaps)
	}

	// Re-enabling removes it from disabled_caps.
	res = c.SetCapabilityEnabled("shell.exec", true)
	if !res.OK {
		t.Fatalf("enable failed: %+v", res)
	}
	values, _ = config.Load(dir)
	if len(values.DisabledCaps) != 0 {
		t.Fatalf("disabled_caps after enable = %v", values.DisabledCaps)
	}
}

func TestCapabilityPolicyDetailSaves(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, config.Values{Hub: "ws://h/hub", Token: "tln_x", Name: "box"})
	c := NewCore(dir)

	if r := c.SaveShellPolicy([]string{"echo", " "}, []string{"rm"}); !r.OK {
		t.Fatalf("save shell: %+v", r)
	}
	if r := c.SaveFsAllowPaths([]string{`C:\Temp`, "", "/tmp"}); !r.OK {
		t.Fatalf("save fs: %+v", r)
	}
	if r := c.SaveExecPolicy(15, true); !r.OK {
		t.Fatalf("save exec: %+v", r)
	}
	values, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(values.ShellAllowlist) != 1 || values.ShellAllowlist[0] != "echo" ||
		len(values.ShellDenylist) != 1 || values.ShellDenylist[0] != "rm" ||
		len(values.FsAllowPaths) != 2 || values.ExecTimeoutSeconds != 15 || !values.AllowElevated {
		t.Fatalf("saved policy = %+v", values)
	}
	policy := c.GetCapabilityPolicy()
	if !policy.OK || len(policy.ShellAllowlist) != 1 || policy.FsAllowPaths[1] != "/tmp" || policy.ExecTimeoutSeconds != 15 || !policy.AllowElevated {
		t.Fatalf("GetCapabilityPolicy = %+v", policy)
	}
	// Negative timeout clamps to the default 0.
	if r := c.SaveExecPolicy(-5, false); !r.OK || r.ExecTimeoutSeconds != 0 || r.AllowElevated {
		t.Fatalf("negative timeout result = %+v", r)
	}
	// Empty lists clear the keys.
	if r := c.SaveShellPolicy(nil, nil); !r.OK {
		t.Fatalf("clear shell: %+v", r)
	}
	values, _ = config.Load(dir)
	if len(values.ShellAllowlist) != 0 || len(values.ShellDenylist) != 0 {
		t.Fatalf("shell lists not cleared: %+v", values)
	}
}

func TestCapabilitiesHUBDisabledUnion(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, config.Values{Hub: "ws://127.0.0.1:18790/hub", Token: "tln_test", Name: "box"})
	mux := http.NewServeMux()
	mux.HandleFunc("/nodes", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tln_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id": "n_abc", "name": "box", "online": true, "status": "approved",
			"disabled_caps": []string{"fs.write", "shell.exec"},
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Local config disables shell.exec too; fs.write is Hub-only.
	if r := NewCore(dir).SetCapabilityEnabled("shell.exec", false); !r.OK {
		t.Fatalf("local disable failed: %+v", r)
	}
	c := NewCore(dir)
	c.HubAPI = srv.URL
	caps := c.GetCapabilities()
	fsWrite, ok := capabilityByName(caps, "fs.write")
	if !ok || fsWrite.Enabled || fsWrite.DisabledBy != "hub" {
		t.Fatalf("fs.write under Hub disabled = %+v", fsWrite)
	}
	shell, _ := capabilityByName(caps, "shell.exec")
	if shell.Enabled || shell.DisabledBy != "both" {
		t.Fatalf("shell.exec under local+Hub disabled = %+v", shell)
	}
}

func TestAuditLogAndCSVExport(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	entries := []audit.Entry{
		{Time: now.Add(-2 * time.Minute), Source: "local", Action: "sys.info", Duration: 4, Result: "ok"},
		{Time: now.Add(-1 * time.Minute), Source: "hub:n_abc", Action: "shell.exec", Duration: 12, Result: `denied: command "rm" is not in shell_allowlist`},
	}
	for _, e := range entries {
		if err := audit.Append(dir, e); err != nil {
			t.Fatal(err)
		}
	}
	c := NewCore(dir)
	got := c.GetAuditLog(200)
	if len(got) != 2 || got[0].Source != "hub:n_abc" || got[1].Action != "sys.info" {
		t.Fatalf("GetAuditLog = %+v", got)
	}

	res := c.ExportAuditCSV()
	if !res.OK {
		t.Fatalf("export failed: %+v", res)
	}
	if filepath.Dir(res.Path) != filepath.Join(dir, "exports") {
		t.Fatalf("export dir = %q", res.Path)
	}
	base := filepath.Base(res.Path)
	if !strings.HasPrefix(base, "audit-") || !strings.HasSuffix(base, ".csv") {
		t.Fatalf("export name = %q", base)
	}
	f, err := os.Open(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("csv rows = %d, want 3: %v", len(rows), rows)
	}
	wantHeader := []string{"时间", "来源", "动作", "耗时(ms)", "结果"}
	for i := range wantHeader {
		if rows[0][i] != wantHeader[i] {
			t.Fatalf("header = %v, want %v", rows[0], wantHeader)
		}
	}
	if rows[1][1] != "hub:n_abc" || rows[1][2] != "shell.exec" || rows[1][3] != "12" || !strings.HasPrefix(rows[1][4], "denied:") {
		t.Fatalf("first data row = %v", rows[1])
	}
}

func TestExportAuditCSVRejectsEmpty(t *testing.T) {
	c := NewCore(t.TempDir())
	res := c.ExportAuditCSV()
	if res.OK || res.Message == "" {
		t.Fatalf("empty export = %+v", res)
	}
}
