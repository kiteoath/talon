//go:build !windows

package executor

// Linux and macOS have no registry to fall back to: only the process
// environment is consulted (configured by the launcher, e.g. a systemd unit).
// Both stubs keep the three-level ordering in playwrightBrowsersPathOverride
// identical on every platform.

func playwrightBrowsersPathUserRegistry() string {
	return ""
}

func playwrightBrowsersPathMachineRegistry() string {
	return ""
}
