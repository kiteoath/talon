package updatefeed

import (
	"strings"
	"testing"
)

func TestChannelParsingAndManifestURL(t *testing.T) {
	cases := []struct {
		raw   string
		want  string
		known bool
	}{
		{"", ChannelStable, true},
		{"stable", ChannelStable, true},
		{"BETA", ChannelBeta, true},
		{"  beta  ", ChannelBeta, true},
		{"nightly", ChannelStable, false},
	}
	for _, tc := range cases {
		got, known := ParseChannel(tc.raw)
		if got != tc.want || known != tc.known {
			t.Fatalf("ParseChannel(%q) = (%q,%v), want (%q,%v)", tc.raw, got, known, tc.want, tc.known)
		}
	}
	if got := ManifestURLForChannel("https://example.test/release", ChannelStable); got != "https://example.test/release/version.json" {
		t.Fatalf("stable manifest = %q", got)
	}
	if got := ManifestURLForChannel("https://example.test/release/", ChannelBeta); got != "https://example.test/release/version-beta.json" {
		t.Fatalf("beta manifest = %q", got)
	}
	if got := ManifestURL("https://example.test/release/"); !strings.HasSuffix(got, "/version.json") {
		t.Fatalf("ManifestURL = %q", got)
	}
}
