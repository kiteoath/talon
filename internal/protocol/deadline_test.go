package protocol

import (
	"testing"
	"time"
)

func TestWriteDeadlineForFrame(t *testing.T) {
	cases := []struct {
		name string
		size int
		want time.Duration
	}{
		{"empty frame", 0, 10 * time.Second},
		{"small frame stays at floor", 4 << 10, 10 * time.Second},
		{"64 KiB chunk still at floor", 64 << 10, 10 * time.Second},
		{"128 KiB frame grows", 128 << 10, 12 * time.Second}, // ceil(131072/20480)=7s + 5s
		{"1 MiB frame", 1 << 20, 57 * time.Second},           // ceil(1048576/20480)=52s + 5s
		{"negative treated as empty", -1, 10 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := WriteDeadlineForFrame(tc.size); got != tc.want {
				t.Fatalf("WriteDeadlineForFrame(%d) = %v, want %v", tc.size, got, tc.want)
			}
		})
	}
}
