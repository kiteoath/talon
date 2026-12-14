package hub

import (
	"fmt"
	"testing"
)

func finishedRun(id string, logBytes int64) *ExecRun {
	r := &ExecRun{ID: id}
	r.finished.Store(true)
	r.logBytes = logBytes
	return r
}

func TestPruneExecsByBytes(t *testing.T) {
	h := &Hub{execs: map[string]*ExecRun{}}
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("e%02d", i)
		r := finishedRun(id, 8<<20)
		h.execs[id] = r
		h.execOrder = append(h.execOrder, id)
	}

	h.pruneExecsLocked()

	if len(h.execs) != 8 || len(h.execOrder) != 8 {
		t.Fatalf("kept %d runs / %d order entries, want 8", len(h.execs), len(h.execOrder))
	}
	if _, ok := h.execs["e12"]; !ok {
		t.Fatalf("oldest retained run e12 missing")
	}
	if _, ok := h.execs["e11"]; ok {
		t.Fatalf("e11 should have been evicted")
	}
	if _, ok := h.execs["e19"]; !ok {
		t.Fatalf("newest run e19 missing")
	}
}

func TestPruneExecsByCount(t *testing.T) {
	h := &Hub{execs: map[string]*ExecRun{}}
	for i := 0; i < 200; i++ {
		id := fmt.Sprintf("e%03d", i)
		r := finishedRun(id, 1<<10)
		h.execs[id] = r
		h.execOrder = append(h.execOrder, id)
	}

	h.pruneExecsLocked()

	if len(h.execs) != maxRetainedExecs || len(h.execOrder) != maxRetainedExecs {
		t.Fatalf("kept %d runs / %d order entries, want %d",
			len(h.execs), len(h.execOrder), maxRetainedExecs)
	}
	if _, ok := h.execs["e072"]; !ok {
		t.Fatalf("oldest retained run e072 missing")
	}
	if _, ok := h.execs["e071"]; ok {
		t.Fatalf("e071 should have been evicted")
	}
	if _, ok := h.execs["e199"]; !ok {
		t.Fatalf("newest run e199 missing")
	}
}

func TestPruneKeepsActiveRuns(t *testing.T) {
	h := &Hub{execs: map[string]*ExecRun{}}
	for i := 0; i < 200; i++ {
		id := fmt.Sprintf("e%03d", i)
		r := &ExecRun{ID: id}
		r.logBytes = 1 << 20
		h.execs[id] = r
		h.execOrder = append(h.execOrder, id)
	}

	h.pruneExecsLocked()

	if len(h.execs) != 200 {
		t.Fatalf("active runs were evicted: kept %d, want 200", len(h.execs))
	}
}