package config

// Update mirror configuration. The platform table itself lives in
// internal/updatefeed so the CLI updater, doctor and settings UI share one
// definition; this file owns the config.toml representation.

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"talon/internal/updatefeed"
)

const (
	// DefaultUpdateMirror is used when config.toml has no update_mirror key.
	DefaultUpdateMirror = updatefeed.Default
	UpdateMirrorGitHub  = updatefeed.GitHub
	UpdateMirrorAtomGit = updatefeed.AtomGit

	// LegacyUpdateBase is the pre-mirror dashboard directory used by the
	// in-app one-click updater. `talon update` no longer defaults to it; the
	// constant stays here so the UI layer does not carry a URL literal.
	LegacyUpdateBase = "https://dashboard.kites.zone/talon-bin/"
)

// UpdateSource is re-exported so callers that already depend on config do not
// need a second import just to print the source URL.
type UpdateSource = updatefeed.Source

// UpdateSources is the authoritative source table.
var UpdateSources = updatefeed.Sources

// ParseUpdateMirror trims and lower-cases raw. An empty value means the
// default. The bool is false when raw is non-empty but unknown; callers still
// receive the fallback name so an invalid config never becomes an error.
func ParseUpdateMirror(raw string) (string, bool) {
	return updatefeed.Parse(raw)
}

// NormalizeUpdateMirror returns a known source name, defaulting to github.
func NormalizeUpdateMirror(raw string) string {
	return updatefeed.Normalize(raw)
}

// EffectiveUpdateMirror is the value callers should actually use: empty and
// unknown values both resolve to github.
func (v Values) EffectiveUpdateMirror() string {
	return NormalizeUpdateMirror(v.UpdateMirror)
}

// UpdateSourceFor returns the definition for a normalized source name.
func UpdateSourceFor(name string) (UpdateSource, bool) {
	return updatefeed.Get(name)
}

// UpdateMirrorLabel returns the operator-facing label for a source.
func UpdateMirrorLabel(name string) string {
	if source, ok := updatefeed.Get(name); ok {
		return source.Label
	}
	return updatefeed.Sources[updatefeed.Default].Label
}

// UpdateMirrorDoctor formats the two doctor lines. warning is empty when the
// configured value is absent, valid, or differs only by case/whitespace.
func UpdateMirrorDoctor(raw string) (line, warning string) {
	name, known := ParseUpdateMirror(raw)
	source, _ := UpdateSourceFor(name)
	line = fmt.Sprintf("更新源：%s（%s）", source.Name, source.BaseURL)
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && !known {
		warning = fmt.Sprintf(
			"[!] update_mirror 的值 %q 不认识，已按 github 处理。可选：github / atomgit",
			trimmed)
	}
	return line, warning
}

// SaveUpdateMirror writes only update_mirror, preserving every other line
// (including keys this package does not understand and the operator's layout).
// An unknown value is rejected here: the UI only offers valid choices, and a
// typo should not silently become github on disk.
func SaveUpdateMirror(dataDir, raw string) error {
	name, ok := ParseUpdateMirror(raw)
	if !ok {
		return fmt.Errorf("未知更新源 %q，可选：github / atomgit", strings.TrimSpace(raw))
	}
	path := Path(dataDir)
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	existing := string(data)
	var lines []string
	if existing != "" {
		lines = strings.Split(existing, "\n")
		if strings.HasSuffix(existing, "\n") && len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
	}
	replacement := "update_mirror = " + strconv.Quote(name)
	out := make([]string, 0, len(lines)+1)
	replaced := false
	for _, line := range lines {
		if key, ok := tomlKey(line); ok && key == "update_mirror" {
			if !replaced {
				out = append(out, replacement)
				replaced = true
			}
			continue
		}
		out = append(out, line)
	}
	if !replaced {
		out = append(out, replacement)
	}
	return writeAtomic(path, strings.Join(out, "\n")+"\n")
}

// savedUpdateMirror decides what to write when SaveNode or SaveHub rewrites
// the whole file: prefer the caller's value, otherwise preserve the existing
// key. An existing unknown value is canonicalized to github rather than
// dropped, matching the documented fallback.
func savedUpdateMirror(v Values, existing Values) string {
	raw := strings.TrimSpace(v.UpdateMirror)
	if raw == "" {
		raw = strings.TrimSpace(existing.UpdateMirror)
	}
	if raw == "" {
		return ""
	}
	return updatefeed.Normalize(raw)
}
