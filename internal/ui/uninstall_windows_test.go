//go:build windows

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetUninstallInfoWithScript(t *testing.T) {
	root := t.TempDir()
	installDir := filepath.Join(root, "install")
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(installDir, "talon.exe")
	script := filepath.Join(installDir, "uninstall-windows.ps1")
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("# uninstall\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	c := NewCore(dataDir)
	c.NodeExe = exe
	info := c.GetUninstallInfo()
	if !info.Available {
		t.Fatalf("uninstall not available: %+v", info)
	}
	if info.Mode != "windows-script" {
		t.Fatalf("mode = %q", info.Mode)
	}
	if got, _ := filepath.Abs(script); info.ScriptPath != got {
		t.Fatalf("script path = %q, want %q", info.ScriptPath, got)
	}
	if !strings.Contains(info.Detail, "config.toml") || !strings.Contains(info.Detail, "logs") {
		t.Fatalf("detail does not explain kept data: %q", info.Detail)
	}

	var gotExe, gotDir string
	var gotArgs []string
	c.startUninstallFn = func(fileExe string, args []string, dir string, env []string) (int, error) {
		gotExe, gotArgs, gotDir = fileExe, append([]string{}, args...), dir
		return 4242, nil
	}
	res := c.RunUninstall(true)
	if !res.OK {
		t.Fatalf("RunUninstall(keep) failed: %+v", res)
	}
	if !strings.EqualFold(gotExe, "powershell.exe") {
		t.Fatalf("launcher = %q", gotExe)
	}
	if !strings.EqualFold(gotDir, installDir) {
		t.Fatalf("workdir = %q, want %q", gotDir, installDir)
	}
	joined := strings.Join(gotArgs, " ")
	if !strings.Contains(joined, "-File") || !strings.Contains(joined, script) {
		t.Fatalf("args missing script: %v", gotArgs)
	}
	if !strings.Contains(joined, "-InstallDir") || !strings.Contains(joined, installDir) {
		t.Fatalf("args missing install dir: %v", gotArgs)
	}
	if strings.Contains(joined, "-PurgeData") {
		t.Fatalf("keepConfig=true passed -PurgeData: %v", gotArgs)
	}

	gotArgs = nil
	res = c.RunUninstall(false)
	if !res.OK {
		t.Fatalf("RunUninstall(purge) failed: %+v", res)
	}
	if !strings.Contains(strings.Join(gotArgs, " "), "-PurgeData") {
		t.Fatalf("keepConfig=false did not pass -PurgeData: %v", gotArgs)
	}
}

func TestGetUninstallInfoWithoutScript(t *testing.T) {
	root := t.TempDir()
	installDir := filepath.Join(root, "portable")
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(installDir, "talon.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewCore(dataDir)
	c.NodeExe = exe
	info := c.GetUninstallInfo()
	if info.Available {
		t.Fatalf("portable install reported available uninstall: %+v", info)
	}
	if info.ScriptPath != "" || info.Mode != "manual" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if !strings.Contains(info.Detail, "未找到卸载脚本（可能是绿色安装），请手工删除安装目录") {
		t.Fatalf("detail = %q", info.Detail)
	}
	if res := c.RunUninstall(true); res.OK {
		t.Fatalf("RunUninstall succeeded without script: %+v", res)
	}
}
