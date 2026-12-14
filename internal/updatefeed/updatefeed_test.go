package updatefeed

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseAndNormalize(t *testing.T) {
	cases := []struct {
		raw   string
		want  string
		known bool
	}{
		{"", GitHub, true},
		{"github", GitHub, true},
		{"ATOMGIT", AtomGit, true},
		{"  GitHub  ", GitHub, true},
		{"foo", GitHub, false},
	}
	for _, tc := range cases {
		got, known := Parse(tc.raw)
		if got != tc.want || known != tc.known {
			t.Fatalf("Parse(%q) = (%q, %v), want (%q, %v)", tc.raw, got, known, tc.want, tc.known)
		}
	}
}

func TestResolveBaseUsesLatestTag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/latest" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"tag_name":"v1.2.3"}`)
	}))
	defer srv.Close()

	base, err := ResolveBase(context.Background(), srv.Client(), Source{
		Name:             GitHub,
		BaseURL:          "https://example.invalid/releases/download/",
		LatestReleaseAPI: srv.URL + "/api/latest",
	})
	if err != nil {
		t.Fatal(err)
	}
	if base != "https://example.invalid/releases/download/v1.2.3" {
		t.Fatalf("base = %q", base)
	}
}

func TestLatestTagReportsMissingRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error_code":400,"error_message":"Release not found"}`)
	}))
	defer srv.Close()

	_, err := LatestTag(context.Background(), srv.Client(), srv.URL)
	if err == nil {
		t.Fatal("LatestTag accepted a missing release")
	}
	if !strings.Contains(err.Error(), "还没有 Release") {
		t.Fatalf("error = %v", err)
	}
}

func TestRedactURLDropsCredentialsAndQuery(t *testing.T) {
	got := RedactURL("https://user:" + "pass" + "@example.com/path?token=secret#frag")
	if strings.Contains(got, "user") || strings.Contains(got, "pass") ||
		strings.Contains(got, "token") || strings.Contains(got, "secret") ||
		strings.Contains(got, "frag") {
		t.Fatalf("credentials survived redaction: %q", got)
	}
	if got != "https://example.com/path" {
		t.Fatalf("redacted URL = %q", got)
	}
}
