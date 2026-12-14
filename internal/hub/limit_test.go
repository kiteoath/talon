package hub

import (
	"testing"
)

func TestPushDataOutputLimit(t *testing.T) {
	r := newExecRun("local", &InvokeRequest{Action: "shell.exec"})
	defer r.finish(0, 0, "")

	var forwarded int
	r.onChunk = func(_ string, data []byte) { forwarded += len(data) }
	r.setOutputLimit(8)

	r.pushData("stdout", []byte("1234"))
	r.pushData("stderr", []byte("5678"))
	if forwarded != 8 {
		t.Fatalf("forwarded %d bytes before crossing, want 8", forwarded)
	}
	select {
	case <-r.limitHit:
		t.Fatal("limitHit closed at exactly the limit")
	default:
	}

	// The chunk that crosses the limit is counted but neither retained nor
	// forwarded.
	r.pushData("stdout", []byte("90"))
	if forwarded != 8 {
		t.Fatalf("crossing chunk was forwarded: %d", forwarded)
	}
	select {
	case <-r.limitHit:
	default:
		t.Fatal("limitHit not closed after crossing")
	}
	r.pushData("stdout", []byte("ignored"))
	if chunks, _, _, _ := r.result(); len(chunks) != 2 {
		t.Fatalf("retained %d chunks, want 2", len(chunks))
	}
	e := r.outputLimitError()
	if e == nil {
		t.Fatal("outputLimitError is nil after crossing")
	}
	if e.Code != "OUTPUT_LIMIT" || e.HTTPStatus != 413 {
		t.Fatalf("got %s/%d, want OUTPUT_LIMIT/413", e.Code, e.HTTPStatus)
	}
	detail, ok := e.Detail.(outputLimitDetail)
	if !ok || detail.LimitBytes != 8 || detail.ReceivedBytes != 10 {
		t.Fatalf("unexpected detail: %#v", e.Detail)
	}
}

func TestPushDataUnlimited(t *testing.T) {
	r := newExecRun("local", &InvokeRequest{Action: "shell.exec"})
	var forwarded int
	r.onChunk = func(_ string, data []byte) { forwarded += len(data) }
	r.pushData("stdout", make([]byte, 1<<20))
	if forwarded != 1<<20 {
		t.Fatalf("forwarded %d bytes, want %d", forwarded, 1<<20)
	}
	select {
	case <-r.limitHit:
		t.Fatal("limitHit closed with no limit configured")
	default:
	}
	if e := r.outputLimitError(); e != nil {
		t.Fatalf("unexpected limit error: %v", e)
	}
}

func TestAcquireConnLimit(t *testing.T) {
	h := &Hub{MaxConnections: 2}
	if e := h.acquireConn(); e != nil {
		t.Fatalf("first connection rejected: %v", e)
	}
	if e := h.acquireConn(); e != nil {
		t.Fatalf("second connection rejected: %v", e)
	}
	e := h.acquireConn()
	if e == nil {
		t.Fatal("third connection accepted at limit 2")
	}
	detail, ok := e.Detail.(maxConnectionsDetail)
	if !ok || detail.Limit != 2 || detail.Current != 2 {
		t.Fatalf("unexpected detail: %#v", e.Detail)
	}
	h.releaseConn()
	if e := h.acquireConn(); e != nil {
		t.Fatalf("connection rejected after release: %v", e)
	}
}

func TestAcquireConnUnlimited(t *testing.T) {
	h := &Hub{MaxConnections: 0}
	for i := 0; i < 300; i++ {
		if e := h.acquireConn(); e != nil {
			t.Fatalf("connection %d rejected with no limit: %v", i+1, e)
		}
	}
}
