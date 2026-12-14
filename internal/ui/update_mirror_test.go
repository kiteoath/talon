package ui

import (
	"os"
	"strings"
	"testing"

	"talon/internal/config"
	"talon/internal/updatefeed"
)

func TestUpdateMirrorSettingsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c := NewCore(dir)

	info := c.GetUpdateMirror()
	if info.Mirror != updatefeed.GitHub || !info.Valid {
		t.Fatalf("default info = %+v", info)
	}
	if len(info.Options) != 2 {
		t.Fatalf("options = %+v", info.Options)
	}
	for _, opt := range info.Options {
		if opt.Current != (opt.Name == updatefeed.GitHub) {
			t.Fatalf("current marker on %q is wrong: %+v", opt.Name, info.Options)
		}
		if opt.BaseURL == "" {
			t.Fatalf("option %q has no base URL", opt.Name)
		}
	}

	saved := c.SaveUpdateMirror(updatefeed.AtomGit)
	if saved.Mirror != updatefeed.AtomGit || !strings.Contains(saved.Message, "已保存") {
		t.Fatalf("save result = %+v", saved)
	}
	if got := NewCore(dir).GetUpdateMirror().Mirror; got != updatefeed.AtomGit {
		t.Fatalf("reloaded mirror = %q", got)
	}

	rejected := c.SaveUpdateMirror("foo")
	if rejected.Mirror != updatefeed.AtomGit || !strings.Contains(rejected.Message, "未保存") {
		t.Fatalf("invalid save result = %+v", rejected)
	}

	if err := os.WriteFile(config.Path(dir), []byte("update_mirror = \"foo\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	invalid := c.GetUpdateMirror()
	if invalid.Mirror != updatefeed.GitHub || invalid.Valid {
		t.Fatalf("invalid config info = %+v", invalid)
	}
	if !strings.Contains(invalid.Message, "foo") || !strings.Contains(invalid.Message, "github") {
		t.Fatalf("invalid config message = %q", invalid.Message)
	}
}
