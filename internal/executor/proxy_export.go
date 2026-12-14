package executor

import (
	"net/http"
	"time"
)

// ResolveEnsureProxy returns the proxy URL that browser.ensure would use for
// the given config value: explicit config first, then HTTPS_PROXY, then
// HTTP_PROXY. `talon update` calls it so package downloads follow exactly the
// same precedence as browser downloads.
func ResolveEnsureProxy(configProxy string) string {
	return resolveEnsureProxy(configProxy)
}

// NewEnsureHTTPClient exposes the same proxy-explicit HTTP client used by
// browser.ensure. An empty proxy means a direct connection; the process
// environment is never consulted a second time.
func NewEnsureHTTPClient(proxy string, timeout time.Duration) (*http.Client, error) {
	return newEnsureHTTPClient(proxy, timeout)
}
