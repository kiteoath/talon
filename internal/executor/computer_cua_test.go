//go:build windows || linux

package executor

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

var integrationFake struct {
	once sync.Once
	exe  string
	err  error
}

func integrationFakeDriver(t *testing.T) string {
	t.Helper()
	integrationFake.once.Do(func() {
		_, file, _, _ := runtime.Caller(0)
		root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
		dir, err := os.MkdirTemp("", "talon-executor-fake-cua-")
		if err != nil {
			integrationFake.err = err
			return
		}
		name := "fake-cua-driver"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		exe := filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", exe, "./internal/cuaplugin/testdata/fake-cua-mcp")
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			integrationFake.err = err
			t.Logf("build output: %s", out)
			return
		}
		integrationFake.exe = exe
	})
	if integrationFake.err != nil {
		t.Fatalf("build fake driver: %v", integrationFake.err)
	}
	return integrationFake.exe
}

func TestComputerActCUAProtocol(t *testing.T) {
	dir := t.TempDir()
	scenario := map[string]any{
		"version": "0.52.0",
		"status":  "running",
		"windows": []any{
			map[string]any{"pid": 408, "window_id": 132214, "title": "HBuilder X", "is_on_screen": true},
		},
		"trees": map[string]any{
			"408:132214": map[string]any{
				"elements": []any{
					map[string]any{"index": 1, "role": "Button", "label": "重新获取", "frame": map[string]any{"x": 1, "y": 2, "width": 3, "height": 4}, "actions": []any{"invoke"}},
					map[string]any{"index": 2, "role": "MenuItem", "label": "重新获取", "frame": map[string]any{"x": 5, "y": 6, "width": 7, "height": 8}, "actions": []any{"invoke"}},
					map[string]any{"index": 3, "role": "Button", "label": "刷新", "actions": []any{"invoke"}},
				},
			},
		},
	}
	data, _ := json.Marshal(scenario)
	scenarioPath := filepath.Join(dir, "scenario.json")
	if err := os.WriteFile(scenarioPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_CUA_SCENARIO", scenarioPath)

	ConfigureCUA(dir, integrationFakeDriver(t))
	defer func() {
		CloseCUA()
		cuaManagerMu.Lock()
		cuaManager = nil
		cuaManagerMu.Unlock()
	}()

	var treeOut strings.Builder
	res, err := Run(context.Background(), "computer.act",
		json.RawMessage(`{"action":"tree","window":"HBuilder X"}`),
		func(ch Chunk) { treeOut.Write(ch.Data) })
	if err != nil {
		t.Fatalf("tree Run: %v (output %s)", err, treeOut.String())
	}
	if res.ExitCode != 0 {
		t.Fatalf("tree exit = %d", res.ExitCode)
	}
	var tree map[string]any
	if err := json.Unmarshal([]byte(treeOut.String()), &tree); err != nil {
		t.Fatalf("tree JSON: %v (%s)", err, treeOut.String())
	}
	if tree["ok"] != true || tree["action"] != "tree" || tree["snapshot_id"] != "s00000001" {
		t.Fatalf("tree response = %s", treeOut.String())
	}
	if strings.Contains(treeOut.String(), "RAW MARKDOWN") {
		t.Fatalf("raw markdown leaked: %s", treeOut.String())
	}
	window, _ := tree["window"].(map[string]any)
	if int(window["pid"].(float64)) != 408 {
		t.Fatalf("tree window = %+v", window)
	}
	elements, _ := tree["elements"].([]any)
	if len(elements) != 3 {
		t.Fatalf("tree elements = %d", len(elements))
	}

	var clickOut strings.Builder
	res, err = Run(context.Background(), "computer.act",
		json.RawMessage(`{"action":"click","window":"HBuilder X","element":"重新获取"}`),
		func(ch Chunk) { clickOut.Write(ch.Data) })
	if err == nil {
		t.Fatal("ambiguous click returned nil error")
	}
	if res.ExitCode != 1 {
		t.Fatalf("ambiguous exit = %d", res.ExitCode)
	}
	var clickErr map[string]any
	if err := json.Unmarshal([]byte(clickOut.String()), &clickErr); err != nil {
		t.Fatalf("error JSON: %v (%s)", err, clickOut.String())
	}
	if clickErr["error"] != "ELEMENT_AMBIGUOUS" || clickErr["code"] != "ELEMENT_AMBIGUOUS" {
		t.Fatalf("error response = %s", clickOut.String())
	}
	candidates, _ := clickErr["candidates"].([]any)
	if len(candidates) != 2 {
		t.Fatalf("candidates = %d, want 2 (%s)", len(candidates), clickOut.String())
	}

	var uniqueOut strings.Builder
	res, err = Run(context.Background(), "computer.act",
		json.RawMessage(`{"action":"click","window":"HBuilder X","element":"重新获取","role":"Button"}`),
		func(ch Chunk) { uniqueOut.Write(ch.Data) })
	if err != nil {
		t.Fatalf("unique click Run: %v (%s)", err, uniqueOut.String())
	}
	if res.ExitCode != 0 {
		t.Fatalf("unique click exit = %d (%s)", res.ExitCode, uniqueOut.String())
	}
	var unique map[string]any
	if err := json.Unmarshal([]byte(uniqueOut.String()), &unique); err != nil {
		t.Fatalf("unique click JSON: %v (%s)", err, uniqueOut.String())
	}
	if unique["ok"] != true || unique["action"] != "click" {
		t.Fatalf("unique click response = %s", uniqueOut.String())
	}
	element, _ := unique["element"].(map[string]any)
	if element["label"] != "重新获取" || element["role"] != "Button" {
		t.Fatalf("unique click element = %+v", element)
	}
}
