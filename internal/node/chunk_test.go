package node

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/websocket"

	"talon/internal/protocol"
)

// TestSendExecDataChunks locks in the transport contract: one executor chunk
// may be far larger than a WS frame, but every exec.data frame must stay below
// 1 MiB and the concatenation must be byte-identical.
func TestSendExecDataChunks(t *testing.T) {
	type observed struct {
		payload []byte
		maxLen  int
		frames  int
	}
	got := make(chan observed, 1)

	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer ws.Close()
		ws.SetReadLimit(1 << 20)

		var out observed
		for {
			_, msg, err := ws.ReadMessage()
			if err != nil {
				break
			}
			if len(msg) > out.maxLen {
				out.maxLen = len(msg)
			}
			var f protocol.ExecData
			if err := json.Unmarshal(msg, &f); err != nil {
				t.Errorf("bad frame: %v", err)
				break
			}
			data, err := base64.StdEncoding.DecodeString(f.Data)
			if err != nil {
				t.Errorf("bad base64: %v", err)
				break
			}
			out.payload = append(out.payload, data...)
			out.frames++
		}
		got <- out
	}))
	defer srv.Close()

	ws, _, err := websocket.DefaultDialer.Dial("ws"+srv.URL[len("http"):], nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	s := &session{ws: ws}

	want := bytes.Repeat([]byte("0123456789abcdef"), (5<<20)/16)
	sendExecData(s, "e_test", "stdout", want)
	_ = ws.Close()

	out := <-got
	if !bytes.Equal(out.payload, want) {
		t.Fatalf("payload mismatch: got %d bytes, want %d", len(out.payload), len(want))
	}
	if out.maxLen >= 1<<20 {
		t.Fatalf("frame too large: %d bytes", out.maxLen)
	}
	// 弱网要求每片 64 KiB 原始数据：5 MiB / 64 KiB = 80 帧。
	const wantChunk = 64 << 10
	if maxExecDataBytes != wantChunk {
		t.Fatalf("maxExecDataBytes = %d, want %d", maxExecDataBytes, wantChunk)
	}
	wantFrames := (len(want) + wantChunk - 1) / wantChunk
	if out.frames != wantFrames {
		t.Fatalf("frames = %d, want %d", out.frames, wantFrames)
	}
}
