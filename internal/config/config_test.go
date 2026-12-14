package config

import (
	"os"
	"path/filepath"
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
