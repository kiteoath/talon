package cuaplugin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// SettingsFile is the UI preference file that stores the cua enable switch.
// The key is deliberately flat ("cua.enabled") so an operator can edit it with
// any JSON tool. The value defaults to true when the file or key is absent.
const SettingsFile = "settings.json"

// CUASettingsKey is the flat key used by the settings window.
const CUASettingsKey = "cua.enabled"

// SettingsPath returns <data-dir>/settings.json.
func SettingsPath(dataDir string) string {
	return filepath.Join(dataDir, SettingsFile)
}

// LoadCUAEnabled reports whether agent-driven element operations are enabled.
// A missing or malformed file means enabled: the switch must not silently
// disable the plugin because of an unrelated parse error.
func LoadCUAEnabled(dataDir string) bool {
	enabled, ok := readCUAEnabled(dataDir)
	if !ok {
		return true
	}
	return enabled
}

func readCUAEnabled(dataDir string) (bool, bool) {
	data, err := os.ReadFile(SettingsPath(dataDir))
	if err != nil {
		return false, false
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		return false, false
	}
	if raw, ok := root[CUASettingsKey]; ok {
		var enabled bool
		if err := json.Unmarshal(raw, &enabled); err == nil {
			return enabled, true
		}
	}
	// Accept a nested {"cua":{"enabled":false}} shape as well, so hand-written
	// files from other tooling keep working.
	if raw, ok := root["cua"]; ok {
		var nested struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.Unmarshal(raw, &nested); err == nil && nested.Enabled != nil {
			return *nested.Enabled, true
		}
	}
	return false, false
}

// SaveCUAEnabled writes cua.enabled while preserving every other top-level
// key. The file is replaced atomically so a crash cannot leave invalid JSON.
func SaveCUAEnabled(dataDir string, enabled bool) error {
	path := SettingsPath(dataDir)
	root := make(map[string]any)
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &root)
	}
	if root == nil {
		root = make(map[string]any)
	}
	root[CUASettingsKey] = enabled
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Enabled reports the current switch value for this manager's data dir.
func (m *Manager) Enabled() bool {
	if m == nil {
		return true
	}
	return LoadCUAEnabled(m.opts.DataDir)
}

// SetEnabled persists the switch value for this manager's data dir.
func (m *Manager) SetEnabled(enabled bool) error {
	if m == nil {
		return fmt.Errorf("cua manager is nil")
	}
	return SaveCUAEnabled(m.opts.DataDir, enabled)
}

// ensureEnabled is the gate used by element-addressed operations. It turns a
// disabled switch into the same CUA_UNAVAILABLE shape as a missing driver.
func (m *Manager) ensureEnabled() error {
	if m.Enabled() {
		return nil
	}
	return pluginError(CodeUnavailable,
		"cua is disabled by settings.json (cua.enabled=false); enable it in Talon settings")
}
