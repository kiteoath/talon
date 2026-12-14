//go:build windows

package executor

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	userEnvironmentKeyPath    = `Environment`
	machineEnvironmentKeyPath = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
)

// playwrightBrowsersPathUserRegistry returns PLAYWRIGHT_BROWSERS_PATH from
// HKEY_CURRENT_USER\Environment, or "" when the key/value is absent, unreadable
// or not a string.
func playwrightBrowsersPathUserRegistry() string {
	return readPlaywrightBrowsersPathRegistryValue(registry.CURRENT_USER, userEnvironmentKeyPath)
}

// playwrightBrowsersPathMachineRegistry returns PLAYWRIGHT_BROWSERS_PATH from
// the machine environment, or "" when the key/value is absent, unreadable or
// not a string.
func playwrightBrowsersPathMachineRegistry() string {
	return readPlaywrightBrowsersPathRegistryValue(registry.LOCAL_MACHINE, machineEnvironmentKeyPath)
}

// readPlaywrightBrowsersPathRegistryValue returns the raw value, with
// REG_EXPAND_SZ references already expanded. Any error (including a value
// written as REG_DWORD or REG_MULTI_SZ, which GetStringValue rejects) yields
// "".
//
// The value is read on every call: callers may change the registry while Talon
// is running, and a restarted CLI/UI must observe the same value without either
// process caching it at startup. Failures are deliberately silent so browser
// detection never fails just because the registry could not be consulted.
func readPlaywrightBrowsersPathRegistryValue(root registry.Key, path string) string {
	key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()

	value, valueType, err := key.GetStringValue(playwrightBrowsersPathEnv)
	if err != nil {
		return ""
	}
	// GetStringValue only succeeds for REG_SZ and REG_EXPAND_SZ; expand the
	// latter so a value such as "%USERPROFILE%\..." becomes a real path.
	if valueType == registry.EXPAND_SZ {
		return expandPlaywrightEnvironmentValue(value)
	}
	return value
}

// expandPlaywrightEnvironmentValue expands %VAR% references in a REG_EXPAND_SZ
// value. ExpandEnvironmentStrings leaves unknown references untouched, which is
// the same behaviour Windows uses for the environment block.
func expandPlaywrightEnvironmentValue(value string) string {
	src, err := windows.UTF16PtrFromString(value)
	if err != nil {
		return value
	}
	buf := make([]uint16, 256)
	for {
		n, err := windows.ExpandEnvironmentStrings(src, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			return value
		}
		if n <= uint32(len(buf)) {
			return windows.UTF16ToString(buf[:n])
		}
		// n includes the terminating NUL, so this is the exact buffer size
		// needed by the next call.
		if n > 1<<20 {
			return value
		}
		buf = make([]uint16, n)
	}
}
