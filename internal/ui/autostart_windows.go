//go:build windows

package ui

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func (c *Core) platformAutostartStatus(expected string) StartupInfo {
	info := StartupInfo{
		Supported:      true,
		Mechanism:      "windows-run",
		MechanismLabel: "Windows 注册表 Run 项",
		Detected:       "windows-run=yes",
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, RegistryRunPath, registry.QUERY_VALUE)
	if err != nil {
		return info
	}
	defer key.Close()
	value, _, err := key.GetStringValue(AutostartValue)
	if err != nil {
		return info
	}
	info.AutostartEnabled = true
	info.AutostartCommand = value
	info.AutostartMatches = strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(expected))
	return info
}

func (c *Core) platformSetAutostart(enabled bool, expected string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, RegistryRunPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if enabled {
		return key.SetStringValue(AutostartValue, expected)
	}
	if err := key.DeleteValue(AutostartValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
