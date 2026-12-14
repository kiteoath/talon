package config

import (
	"os"
	"strings"
	"testing"
)

func TestNormalizeTagsLimitsAndDedupe(t *testing.T) {
	got, err := NormalizeTags([]string{" 生产 ", "华东", "生产", "", "   "})
	if err != nil {
		t.Fatalf("NormalizeTags: %v", err)
	}
	if len(got) != 2 || got[0] != "生产" || got[1] != "华东" {
		t.Fatalf("tags = %v, want [生产 华东]", got)
	}

	// 24 characters (runes, not bytes) is accepted; Chinese characters are 3 bytes.
	longButOK := strings.Repeat("标", MaxTagLength)
	got, err = NormalizeTags([]string{longButOK})
	if err != nil || len(got) != 1 || got[0] != longButOK {
		t.Fatalf("24-rune tag rejected: tags=%v err=%v", got, err)
	}
	overlong := strings.Repeat("标", MaxTagLength+1)
	if _, err := NormalizeTags([]string{overlong}); err == nil || !strings.Contains(err.Error(), "24") {
		t.Fatalf("overlong tag error = %v", err)
	}

	// Exactly MaxNodeTags unique tags pw; one more is rejected.
	exact := []string{"1", "2", "3", "4", "5", "6", "7", "8"}
	if got, err := NormalizeTags(exact); err != nil || len(got) != MaxNodeTags {
		t.Fatalf("8 tags rejected: %v %v", got, err)
	}
	tooMany := append(append([]string{}, exact...), "9")
	if _, err := NormalizeTags(tooMany); err == nil || !strings.Contains(err.Error(), "最多 8") {
		t.Fatalf("9 tags error = %v", err)
	}
	// Duplicates count once: 9 entries with a duplicate are still 8 tags.
	withDup := append(append([]string{}, exact...), "1")
	if got, err := NormalizeTags(withDup); err != nil || len(got) != MaxNodeTags {
		t.Fatalf("duplicate-filled 8 unique tags rejected: %v %v", got, err)
	}
}

func TestCleanTagsDropsInvalidEntries(t *testing.T) {
	got := CleanTags([]string{"a", " a ", "", strings.Repeat("x", 25), "b"})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("CleanTags = %v", got)
	}
}

func TestSaveNodeTagsRoundTripAndPreserve(t *testing.T) {
	dir := t.TempDir()
	initial := "# keep comment\n" +
		"hub = \"ws://h/hub\"\n" +
		"token = \"tln_x\"\n" +
		"name = \"box\"\n" +
		"custom_key = \"keep-me\"\n"
	if err := os.WriteFile(Path(dir), []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveNodeTags(dir, []string{" 生产 ", "华东", "生产", ""}); err != nil {
		t.Fatalf("SaveNodeTags: %v", err)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Tags) != 2 || v.Tags[0] != "生产" || v.Tags[1] != "华东" {
		t.Fatalf("tags after save = %v", v.Tags)
	}
	raw, _ := os.ReadFile(Path(dir))
	text := string(raw)
	for _, want := range []string{"# keep comment", `hub = "ws://h/hub"`, `custom_key = "keep-me"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("SaveNodeTags lost %q:\n%s", want, text)
		}
	}

	if err := SaveNodeTags(dir, nil); err != nil {
		t.Fatalf("clear tags: %v", err)
	}
	v, _ = Load(dir)
	if len(v.Tags) != 0 {
		t.Fatalf("tags not cleared: %v", v.Tags)
	}
	raw, _ = os.ReadFile(Path(dir))
	if strings.Contains(string(raw), "tags =") {
		t.Fatalf("tags key not removed:\n%s", raw)
	}
}

func TestSaveNodeTagsRejectsInvalidWithoutTouchingFile(t *testing.T) {
	dir := t.TempDir()
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_x", Name: "box", Tags: []string{"old"}}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(Path(dir))

	tooMany := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}
	if err := SaveNodeTags(dir, tooMany); err == nil {
		t.Fatal("SaveNodeTags accepted 9 tags")
	}
	if err := SaveNodeTags(dir, []string{strings.Repeat("x", MaxTagLength+1)}); err == nil {
		t.Fatal("SaveNodeTags accepted an overlong tag")
	}
	after, _ := os.ReadFile(Path(dir))
	if string(after) != string(before) {
		t.Fatalf("rejected tag save modified the file:\n%s", after)
	}
	v, _ := Load(dir)
	if len(v.Tags) != 1 || v.Tags[0] != "old" {
		t.Fatalf("existing tags changed: %v", v.Tags)
	}
}

func TestLoadTagsCleansHandWrittenFile(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("x", MaxTagLength+1)
	body := "tags = [\"prod\", \"prod\", \"\", \"" + long + "\", \"华东\"]\n"
	if err := os.WriteFile(Path(dir), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Tags) != 2 || v.Tags[0] != "prod" || v.Tags[1] != "华东" {
		t.Fatalf("Load tags = %v", v.Tags)
	}
}

func TestConnectionOptionsDefaults(t *testing.T) {
	dir := t.TempDir()
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.TLSMode != TLSModeStrict {
		t.Fatalf("default tls_mode = %q, want strict", v.TLSMode)
	}
	if !v.AutoReconnect {
		t.Fatal("default auto_reconnect must be true")
	}
	if v.HubProxy != "" || v.TLSPin != "" {
		t.Fatalf("default proxy/pin not empty: %+v", v)
	}
}

func TestTLSPinNormalization(t *testing.T) {
	canonical := "sha256:" + strings.Repeat("AB:", 31) + "CD"
	for _, input := range []string{
		canonical,
		strings.ToLower(canonical),
		"  SHA256:" + strings.ToLower(canonical[len("sha256:"):]) + "  ",
		strings.Repeat("ab", 31) + "cd",
	} {
		raw, err := NormalizeTLSPin(input)
		if err != nil {
			t.Fatalf("NormalizeTLSPin(%q): %v", input, err)
		}
		if raw != canonical {
			t.Fatalf("NormalizeTLSPin(%q) = %q, want %q", input, raw, canonical)
		}
	}
	if _, err := NormalizeTLSPin(""); err == nil {
		t.Fatal("empty pin accepted")
	}
	if _, err := NormalizeTLSPin("md5:AB:CD"); err == nil {
		t.Fatal("md5 pin accepted")
	}
	if _, err := NormalizeTLSPin("sha256:AB:CD"); err == nil {
		t.Fatal("short pin accepted")
	}
	if _, err := NormalizeTLSPin("sha256:" + strings.Repeat("ZZ", 32)); err == nil {
		t.Fatal("non-hex pin accepted")
	}
}

func TestValidateTLSOptionsRequiresPinForPinMode(t *testing.T) {
	mode, pin, err := ValidateTLSOptions("", "")
	if err != nil || mode != TLSModeStrict || pin != "" {
		t.Fatalf("default TLS = (%q,%q,%v)", mode, pin, err)
	}
	if _, _, err := ValidateTLSOptions("pin", ""); err == nil || !strings.Contains(err.Error(), "tls_pin") {
		t.Fatalf("pin mode with empty pin error = %v", err)
	}
	if _, _, err := ValidateTLSOptions("pin", "sha256:bad"); err == nil {
		t.Fatal("pin mode with malformed pin accepted")
	}
	if _, _, err := ValidateTLSOptions("bogus", ""); err == nil {
		t.Fatal("unknown tls_mode accepted")
	}
	// Stale pins are cleared outside pin mode.
	mode, pin, err = ValidateTLSOptions("insecure", "sha256:"+strings.Repeat("00", 32))
	if err != nil || mode != TLSModeInsecure || pin != "" {
		t.Fatalf("insecure TLS = (%q,%q,%v)", mode, pin, err)
	}
}

func TestHubProxyValidationErrorsDoNotLeakCredentials(t *testing.T) {
	for _, raw := range []string{"", "  "} {
		if got, err := NormalizeHubProxy(raw); err != nil || got != "" {
			t.Fatalf("NormalizeHubProxy(%q) = (%q,%v)", raw, got, err)
		}
	}
	if got, err := NormalizeHubProxy(" SYSTEM "); err != nil || got != HubProxySystem {
		t.Fatalf("system = (%q,%v)", got, err)
	}
	if got, err := NormalizeHubProxy("http://127.0.0.1:7897"); err != nil || got != "http://127.0.0.1:7897" {
		t.Fatalf("http proxy = (%q,%v)", got, err)
	}
	if got, err := NormalizeHubProxy("socks5://user:pw@127.0.0.1:1080"); err != nil || got == "" {
		t.Fatalf("socks5 proxy = (%q,%v)", got, err)
	}
	for _, raw := range []string{"ftp://user:pw@host:21", "http://", "not a url"} {
		_, err := NormalizeHubProxy(raw)
		if err == nil {
			t.Fatalf("NormalizeHubProxy(%q) accepted", raw)
		}
		if strings.Contains(err.Error(), "pw@") || strings.Contains(err.Error(), "user:") {
			t.Fatalf("proxy credentials leaked in error: %v", err)
		}
	}
}

func TestSaveConnectionOptionsRoundTripAndPreserve(t *testing.T) {
	dir := t.TempDir()
	initial := "# options comment\n" +
		"hub = \"ws://h/hub\"\n" +
		"token = \"tln_x\"\n" +
		"name = \"box\"\n" +
		"browser_proxy = \"http://browser:1111\"\n"
	if err := os.WriteFile(Path(dir), []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveConnectionOptions(dir, "http://127.0.0.1:7897", "insecure", "", false); err != nil {
		t.Fatalf("SaveConnectionOptions: %v", err)
	}
	v, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v.HubProxy != "http://127.0.0.1:7897" || v.TLSMode != TLSModeInsecure || v.TLSPin != "" || v.AutoReconnect {
		t.Fatalf("options after save = %+v", v)
	}
	// browser_proxy is a different setting and must not be touched.
	if v.BrowserProxy != "http://browser:1111" {
		t.Fatalf("browser_proxy changed: %q", v.BrowserProxy)
	}
	raw, _ := os.ReadFile(Path(dir))
	if !strings.Contains(string(raw), "# options comment") || !strings.Contains(string(raw), `hub = "ws://h/hub"`) {
		t.Fatalf("SaveConnectionOptions rewrote unrelated lines:\n%s", raw)
	}

	pin := "sha256:" + strings.Repeat("ab:", 31) + "cd"
	canonical := "sha256:" + strings.Repeat("AB:", 31) + "CD"
	if err := SaveConnectionOptions(dir, "system", "pin", strings.ToLower(pin), true); err != nil {
		t.Fatalf("save pin options: %v", err)
	}
	v, _ = Load(dir)
	if v.HubProxy != HubProxySystem || v.TLSMode != TLSModePin || v.TLSPin != canonical || !v.AutoReconnect {
		t.Fatalf("pin options after save = %+v", v)
	}

	// Switching back to direct/strict clears hub_proxy and tls_pin.
	if err := SaveConnectionOptions(dir, "", "strict", "", true); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(Path(dir))
	if strings.Contains(string(raw), "hub_proxy =") || strings.Contains(string(raw), "tls_pin =") {
		t.Fatalf("direct/strict did not clear proxy/pin:\n%s", raw)
	}
	v, _ = Load(dir)
	if v.HubProxy != "" || v.TLSPin != "" || v.TLSMode != TLSModeStrict || !v.AutoReconnect {
		t.Fatalf("direct/strict values = %+v", v)
	}
}

func TestSaveConnectionOptionsRejectsPinWithoutFingerprint(t *testing.T) {
	dir := t.TempDir()
	if err := SaveConnectionOptions(dir, "", "strict", "", true); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(Path(dir))
	if err := SaveConnectionOptions(dir, "", "pin", "", true); err == nil {
		t.Fatal("pin mode with empty tls_pin accepted")
	}
	after, _ := os.ReadFile(Path(dir))
	if string(after) != string(before) {
		t.Fatalf("rejected save modified config:\n%s", after)
	}
}

func TestSaveNodeAndSaveHubPreserveTagsAndOptions(t *testing.T) {
	dir := t.TempDir()
	base := Values{
		Hub: "ws://h/hub", Token: "tln_x", Name: "box",
		Tags: []string{"生产", "华东"},
	}
	if err := SaveNode(dir, base); err != nil {
		t.Fatal(err)
	}
	pin := "sha256:" + strings.Repeat("ab", 32)
	if err := SaveConnectionOptions(dir, "socks5://127.0.0.1:1080", "pin", pin, false); err != nil {
		t.Fatal(err)
	}
	// Connection/pair saves construct Values from scratch (no Tags/options).
	if err := SaveNode(dir, Values{Hub: "ws://new/hub", Token: "tln_new", Name: "box2"}); err != nil {
		t.Fatal(err)
	}
	v, _ := Load(dir)
	if len(v.Tags) != 2 || v.Tags[0] != "生产" || v.Tags[1] != "华东" {
		t.Fatalf("SaveNode dropped tags: %v", v.Tags)
	}
	if v.HubProxy != "socks5://127.0.0.1:1080" || v.TLSMode != TLSModePin || v.TLSPin == "" || v.AutoReconnect {
		t.Fatalf("SaveNode dropped options: %+v", v)
	}
	if err := SaveHub(dir, "tln_hub"); err != nil {
		t.Fatal(err)
	}
	v, _ = Load(dir)
	if len(v.Tags) != 2 || v.HubProxy != "socks5://127.0.0.1:1080" || v.TLSMode != TLSModePin || v.TLSPin == "" || v.AutoReconnect {
		t.Fatalf("SaveHub dropped tags/options: %+v", v)
	}
	// SaveNode validates a caller-supplied tags list.
	if err := SaveNode(dir, Values{Hub: "ws://h/hub", Token: "tln_x", Name: "box", Tags: []string{strings.Repeat("x", 25)}}); err == nil {
		t.Fatal("SaveNode accepted overlong tag")
	}
}
