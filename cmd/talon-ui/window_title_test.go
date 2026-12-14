package main

import "testing"

func TestWindowTitleFollowsRole(t *testing.T) {
	cases := []struct {
		role string
		want string
	}{
		{"node", "Talon 节点"},
		{"hub", "Talon Hub"},
	}
	for _, tc := range cases {
		if got := windowTitle(tc.role); got != tc.want {
			t.Fatalf("windowTitle(%q) = %q, want %q", tc.role, got, tc.want)
		}
	}
}
