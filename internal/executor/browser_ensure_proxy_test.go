package executor

import (
	"os"
	"testing"
)

// 显式配置的代理优先于环境变量。
func TestResolveEnsureProxyConfigWins(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://env-proxy:1111")
	t.Setenv("HTTP_PROXY", "http://env-http:2222")
	if got := resolveEnsureProxy("http://cfg-proxy:7897"); got != "http://cfg-proxy:7897" {
		t.Fatalf("配置代理应优先，得到 %q", got)
	}
}

// 没配时读 HTTPS_PROXY。
func TestResolveEnsureProxyFallsBackToEnv(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://env-proxy:1111")
	t.Setenv("HTTP_PROXY", "http://env-http:2222")
	if got := resolveEnsureProxy(""); got != "http://env-proxy:1111" {
		t.Fatalf("应回退到 HTTPS_PROXY，得到 %q", got)
	}
}

// 只有 HTTP_PROXY 时也能用。
func TestResolveEnsureProxyFallsBackToHTTPProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("HTTP_PROXY", "http://env-http:2222")
	if got := resolveEnsureProxy(""); got != "http://env-http:2222" {
		t.Fatalf("应回退到 HTTP_PROXY，得到 %q", got)
	}
}

// 都没有返回空串（直连）。
func TestResolveEnsureProxyEmptyWhenNothingSet(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("HTTP_PROXY", "")
	if got := resolveEnsureProxy(""); got != "" {
		t.Fatalf("都为空时应返回空串，得到 %q", got)
	}
}

// 首尾空白被裁掉。
func TestResolveEnsureProxyTrimsSpace(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("HTTP_PROXY", "")
	if got := resolveEnsureProxy("  http://cfg:7897  "); got != "http://cfg:7897" {
		t.Fatalf("应裁掉空白，得到 %q", got)
	}
}

// 配置全是空白时视为未配置，回退到环境变量。
func TestResolveEnsureProxyBlankConfigFallsBack(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://env:1111")
	t.Setenv("HTTP_PROXY", "")
	if got := resolveEnsureProxy("   "); got != "http://env:1111" {
		t.Fatalf("空白配置应回退，得到 %q", got)
	}
}

var _ = os.Getenv
