package executor

import (
	"reflect"
	"testing"
)

func TestChooseX11Display(t *testing.T) {
	tests := []struct {
		name  string
		env   string
		socks []string
		want  string
	}{
		{"env wins", ":7", []string{"X0", "X1"}, ":7"},
		{"lowest socket", "", []string{"X2", "X10", "X1", "X0-lock", "notx"}, ":1"},
		{"X0", "", []string{"X0"}, ":0"},
		{"headless", "", nil, ""},
		{"blank env scans", "   ", []string{"X3", "X2"}, ":2"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := chooseX11Display(tc.env, tc.socks); got != tc.want {
				t.Fatalf("chooseX11Display(%q, %v) = %q, want %q", tc.env, tc.socks, got, tc.want)
			}
		})
	}
}

func TestChooseXAuthority(t *testing.T) {
	exists := func(paths ...string) func(string) bool {
		set := make(map[string]bool)
		for _, p := range paths {
			set[p] = true
		}
		return func(p string) bool { return set[p] }
	}

	if got := chooseXAuthority("/x/auth", "/home/u", "/tmp/.Xauthority", exists("/x/auth", "/home/u/.Xauthority")); got != "/x/auth" {
		t.Fatalf("env XAUTHORITY not preferred: %q", got)
	}
	if got := chooseXAuthority("", "/home/u", "/tmp/.Xauthority", exists("/home/u/.Xauthority")); got != "/home/u/.Xauthority" {
		t.Fatalf("HOME fallback = %q", got)
	}
	if got := chooseXAuthority("", "/home/u", "/tmp/.Xauthority", exists("/tmp/.Xauthority")); got != "/tmp/.Xauthority" {
		t.Fatalf("tmp fallback = %q", got)
	}
	if got := chooseXAuthority("/missing", "/home/u", "/tmp/.Xauthority", exists()); got != "" {
		t.Fatalf("missing files = %q, want empty", got)
	}
}

func TestChooseSessionBusAddresses(t *testing.T) {
	exists := func(p string) bool { return p == "/run/user/0/bus" || p == "/tmp/dbus-new" }
	got := chooseSessionBusAddresses(
		"unix:path=/env/bus",
		"/run/user/0/bus",
		[]string{"/tmp/dbus-new", "/tmp/dbus-missing"},
		exists,
	)
	want := []string{"unix:path=/env/bus", "unix:path=/run/user/0/bus", "unix:path=/tmp/dbus-new"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("session bus addresses = %v, want %v", got, want)
	}

	// An environment address is used verbatim even if it is not a filesystem
	// path (abstract sockets, tcp, etc.) and does not need to exist.
	got = chooseSessionBusAddresses("unix:abstract=/tmp/x,guid=abc", "", nil, exists)
	if len(got) != 1 || got[0] != "unix:abstract=/tmp/x,guid=abc" {
		t.Fatalf("abstract env address = %v", got)
	}
}
