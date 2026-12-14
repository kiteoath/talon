package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHelloTagsRoundTrip(t *testing.T) {
	hello := Hello{
		Type: "hello",
		Node: NodeInfo{
			Name:     "box",
			NodeID:   "n_001122334455",
			OS:       "windows",
			Arch:     "amd64",
			Version:  Version,
			Protocol: Protocol,
			Caps:     []string{"sys.info", "shell.exec"},
			Tags:     []string{"生产", "华东"},
		},
	}
	raw, err := json.Marshal(hello)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"tags":["生产","华东"]`) {
		t.Fatalf("hello JSON missing tags: %s", raw)
	}
	var decoded Hello
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Type != "hello" || len(decoded.Node.Tags) != 2 ||
		decoded.Node.Tags[0] != "生产" || decoded.Node.Tags[1] != "华东" {
		t.Fatalf("decoded hello = %+v", decoded)
	}
}

func TestHelloOldFrameWithoutTagsStillParses(t *testing.T) {
	// A frame produced by a pre-tags node: no "tags" key at all.
	old := `{"type":"hello","node":{"name":"old-box","node_id":"n_001122334455","os":"linux","arch":"amd64","version":"0.5.0","protocol":1,"caps":["sys.info"]}}`
	var decoded Hello
	if err := json.Unmarshal([]byte(old), &decoded); err != nil {
		t.Fatalf("old hello failed to parse: %v", err)
	}
	if decoded.Node.Name != "old-box" || decoded.Node.Protocol != Protocol {
		t.Fatalf("decoded old hello = %+v", decoded)
	}
	if decoded.Node.Tags != nil {
		t.Fatalf("old hello tags = %v, want nil", decoded.Node.Tags)
	}

	// A new node without tags omits the optional field so old hubs see the
	// exact same frame shape as before.
	raw, err := json.Marshal(Hello{Type: "hello", Node: NodeInfo{Name: "no-tags", Protocol: Protocol}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"tags"`) {
		t.Fatalf("empty tags should be omitted: %s", raw)
	}
}

func TestProtocolVersionUnchanged(t *testing.T) {
	if Protocol != 1 {
		t.Fatalf("Protocol = %d, must stay 1", Protocol)
	}
}
