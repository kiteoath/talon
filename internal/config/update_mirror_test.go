package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateMirrorNormalization(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		want  string
		known bool
	}{
		{name: "default", raw: "", want: UpdateMirrorGitHub, known: true},
		{name: "atomgit", raw: "atomgit", want: UpdateMirrorAtomGit, known: true},
		{name: "github", raw: "github", want: UpdateMirrorGitHub, known: true},
		{name: "invalid", raw: "foo", want: UpdateMirrorGitHub, known: false},
		{name: "mixed case github", raw: "GitHub", want: UpdateMirrorGitHub, known: true},
		{name: "upper case atomgit", raw: "ATOMGIT", want: UpdateMirrorAtomGit, known: true},
		{name: "surrounding spaces", raw: "  atomgit \t", want: UpdateMirrorAtomGit, known: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, known := ParseUpdateMirror(tc.raw)
			if got != tc.want || known != tc.known {
				t.Fatalf("ParseUpdateMirror(%q) = (%q, %v), want (%q, %v)",
					tc.raw, got, known, tc.want, tc.known)
			}
			if normalize := NormalizeUpdateMirror(tc.raw); normalize != tc.want {
				t.Fatalf("NormalizeUpdateMirror(%q) = %q, want %q", tc.raw, normalize, tc.want)
			}
		})
	}
}

func TestLoadUpdateMirrorDefaultsAndInvalidValue(t *testing.T) {
	t.Run("missing key uses github", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(Path(dir), []byte("hub = \"ws://h/hub\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		v, err := Load(dir)
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if got := v.EffectiveUpdateMirror(); got != UpdateMirrorGitHub {
			t.Fatalf("effective mirror = %q, want github", got)
		}
		if _, known := ParseUpdateMirror(v.UpdateMirror); !known {
			t.Fatalf("empty update_mirror should be accepted")
		}
	})

	t.Run("atomgit preserved", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(Path(dir), []byte("update_mirror = \"atomgit\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		v, err := Load(dir)
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if v.EffectiveUpdateMirror() != UpdateMirrorAtomGit {
			t.Fatalf("effective mirror = %q", v.EffectiveUpdateMirror())
		}
	})

	t.Run("invalid value falls back without error", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(Path(dir), []byte("update_mirror = \"foo\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		v, err := Load(dir)
		if err != nil {
			t.Fatalf("invalid update_mirror must not fail Load: %v", err)
		}
		if v.UpdateMirror != "foo" {
			t.Fatalf("raw value = %q, want foo", v.UpdateMirror)
		}
		if got := v.EffectiveUpdateMirror(); got != UpdateMirrorGitHub {
			t.Fatalf("effective mirror = %q, want github", got)
		}
		if _, known := ParseUpdateMirror(v.UpdateMirror); known {
			t.Fatal("foo should be reported as unknown")
		}
	})

	t.Run("case and whitespace", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(Path(dir), []byte("update_mirror = \"  ATOMGIT  \"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		v, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if v.UpdateMirror != "ATOMGIT" {
			t.Fatalf("Load should trim but not lower-case the raw value: %q", v.UpdateMirror)
		}
		if got := v.EffectiveUpdateMirror(); got != UpdateMirrorAtomGit {
			t.Fatalf("effective mirror = %q, want atomgit", got)
		}
	})
}

func TestSaveUpdateMirrorPreservesOtherKeys(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir), []byte(
		"# hand-written\n"+
			"hub = \"ws://h/hub\"\n"+
			"token = \"tln_node\"\n"+
			"node_token = \"tln_hub\"\n"+
			"browser_proxy = \"http://127.0.0.1:7897\"\n"+
			"update_mirror = \"github\"\n"+
			"custom_key = \"keep-me\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveUpdateMirror(dir, " ATOMGIT "); err != nil {
		t.Fatalf("SaveUpdateMirror: %v", err)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.UpdateMirror != UpdateMirrorAtomGit {
		t.Fatalf("update_mirror = %q", v.UpdateMirror)
	}
	if v.Hub != "ws://h/hub" || v.Token != "tln_node" || v.NodeToken != "tln_hub" ||
		v.BrowserProxy != "http://127.0.0.1:7897" {
		t.Fatalf("other settings were not preserved: %+v", v)
	}
	data, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "custom_key = \"keep-me\"") || !strings.Contains(string(data), "# hand-written") {
		t.Fatalf("unknown/comment lines were lost:\n%s", data)
	}

	// SaveNode rewrites the whole file; it must not drop the selected source.
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_node", Name: "n"}); err != nil {
		t.Fatal(err)
	}
	v, _ = Load(dir)
	if v.EffectiveUpdateMirror() != UpdateMirrorAtomGit {
		t.Fatalf("SaveNode dropped update_mirror: %+v", v)
	}
	if err := SaveHub(dir, "tln_hub"); err != nil {
		t.Fatal(err)
	}
	v, _ = Load(dir)
	if v.EffectiveUpdateMirror() != UpdateMirrorAtomGit {
		t.Fatalf("SaveHub dropped update_mirror: %+v", v)
	}
}

func TestSaveUpdateMirrorRejectsUnknownValue(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir), []byte("update_mirror = \"github\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := SaveUpdateMirror(dir, "foo")
	if err == nil {
		t.Fatal("SaveUpdateMirror accepted an unknown source")
	}
	if !strings.Contains(err.Error(), "foo") || !strings.Contains(err.Error(), "github") {
		t.Fatalf("error should name the value and valid choices: %v", err)
	}
	v, _ := Load(dir)
	if v.UpdateMirror != UpdateMirrorGitHub {
		t.Fatalf("rejected save changed the file: %q", v.UpdateMirror)
	}
}

func TestUpdateMirrorDoctorText(t *testing.T) {
	line, warning := UpdateMirrorDoctor("")
	if warning != "" {
		t.Fatalf("default source warned: %q", warning)
	}
	wantLine := "更新源：github（https://github.com/kiteoath/talon/releases/download）"
	if line != wantLine {
		t.Fatalf("line = %q, want %q", line, wantLine)
	}
	if _, warning := UpdateMirrorDoctor("ATOMGIT"); warning != "" {
		t.Fatalf("case-insensitive value warned: %q", warning)
	}
	line, warning = UpdateMirrorDoctor("foo")
	if line != wantLine {
		t.Fatalf("invalid value line = %q, want %q", line, wantLine)
	}
	wantWarning := `[!] update_mirror 的值 "foo" 不认识，已按 github 处理。可选：github / atomgit`
	if warning != wantWarning {
		t.Fatalf("warning = %q, want %q", warning, wantWarning)
	}
}

func TestUpdateSourceTable(t *testing.T) {
	for _, name := range []string{UpdateMirrorGitHub, UpdateMirrorAtomGit} {
		source, ok := UpdateSourceFor(name)
		if !ok {
			t.Fatalf("source %q missing", name)
		}
		if source.Name != name || !strings.HasPrefix(source.BaseURL, "https://") ||
			!strings.HasSuffix(source.BaseURL, "/releases/download") {
			t.Fatalf("source %q = %+v", name, source)
		}
	}
	// An unknown name normalizes to github so callers never have to branch.
	source, _ := UpdateSourceFor("foo")
	if source.Name != UpdateMirrorGitHub {
		t.Fatalf("unknown source resolved to %q", source.Name)
	}
	if filepath.Base(source.BaseURL) != "download" {
		t.Fatalf("unexpected base URL %q", source.BaseURL)
	}
}
