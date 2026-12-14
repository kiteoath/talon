package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// MaxStartupDelaySeconds is the inclusive upper bound for
// startup_delay_seconds. Values outside 0..MaxStartupDelaySeconds are rejected
// before config.toml is touched.
const MaxStartupDelaySeconds = 300

// ValidateStartupDelaySeconds checks the documented 0-300 range.
func ValidateStartupDelaySeconds(seconds int) error {
	if seconds < 0 || seconds > MaxStartupDelaySeconds {
		return fmt.Errorf("启动延迟必须在 0-%d 秒之间（当前 %d）", MaxStartupDelaySeconds, seconds)
	}
	return nil
}

// NormalizeIdlePauseMinutes treats 0 and negative values as "disabled" (0).
func NormalizeIdlePauseMinutes(minutes int) int {
	if minutes < 0 {
		return 0
	}
	return minutes
}

// NormalizeStartupDelaySeconds clamps a value read from a hand-edited file into
// the supported range. Saves reject out-of-range values instead of clamping.
func NormalizeStartupDelaySeconds(seconds int) int {
	if seconds < 0 {
		return 0
	}
	if seconds > MaxStartupDelaySeconds {
		return MaxStartupDelaySeconds
	}
	return seconds
}

// SaveStartupPolicy writes only the four startup-policy keys in
// <data-dir>/config.toml, preserving every other line (comments, unknown keys,
// connection options, update options) untouched. Values:
//
//	crash_restart        true/false, written explicitly
//	start_minimized      true; removed when false (start_minimized is the only
//	                     minimize-to-tray key)
//	idle_pause_minutes   >0 written, 0/negative removes the key
//	startup_delay_seconds >0 written, 0 removes the key; out-of-range rejected
func SaveStartupPolicy(dataDir string, v Values) error {
	if err := ValidateStartupDelaySeconds(v.StartupDelaySeconds); err != nil {
		return err
	}
	idle := NormalizeIdlePauseMinutes(v.IdlePauseMinutes)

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

	updates := map[string]string{
		"crash_restart": "crash_restart = " + strconv.FormatBool(v.CrashRestart),
	}
	remove := map[string]bool{}
	if v.StartMinimized {
		updates["start_minimized"] = "start_minimized = true"
	} else if hasTomlKey(lines, "start_minimized") {
		remove["start_minimized"] = true
	}
	if idle > 0 {
		updates["idle_pause_minutes"] = fmt.Sprintf("idle_pause_minutes = %d", idle)
	} else if hasTomlKey(lines, "idle_pause_minutes") {
		remove["idle_pause_minutes"] = true
	}
	if v.StartupDelaySeconds > 0 {
		updates["startup_delay_seconds"] = fmt.Sprintf("startup_delay_seconds = %d", v.StartupDelaySeconds)
	} else if hasTomlKey(lines, "startup_delay_seconds") {
		remove["startup_delay_seconds"] = true
	}

	order := []string{"crash_restart", "start_minimized", "idle_pause_minutes", "startup_delay_seconds"}
	return rewriteConfigLines(path, lines, updates, remove, order)
}

// writeStartupPolicyLines appends the startup-policy keys during a whole-file
// SaveNode/SaveHub rewrite. Unlike SaveStartupPolicy it omits default/zero
// values; existing non-default values are preserved by the callers.
func writeStartupPolicyLines(b *strings.Builder, v Values) {
	if v.CrashRestart {
		b.WriteString("crash_restart = true\n")
	}
	if v.StartMinimized {
		b.WriteString("start_minimized = true\n")
	}
	if idle := NormalizeIdlePauseMinutes(v.IdlePauseMinutes); idle > 0 {
		fmt.Fprintf(b, "idle_pause_minutes = %d\n", idle)
	}
	if delay := NormalizeStartupDelaySeconds(v.StartupDelaySeconds); delay > 0 {
		fmt.Fprintf(b, "startup_delay_seconds = %d\n", delay)
	}
}

// rewriteConfigLines replaces/removes the keys owned by a line-oriented
// writer and appends missing keys in the given order, preserving all other
// lines verbatim.
func rewriteConfigLines(path string, lines []string, updates map[string]string, remove map[string]bool, order []string) error {
	seen := make(map[string]bool, len(updates))
	out := make([]string, 0, len(lines)+len(updates))
	for _, line := range lines {
		if key, ok := tomlKey(line); ok {
			if remove[key] {
				seen[key] = true
				continue
			}
			if replacement, ok := updates[key]; ok {
				out = append(out, replacement)
				seen[key] = true
				continue
			}
		}
		out = append(out, line)
	}
	for _, key := range order {
		if replacement, ok := updates[key]; ok && !seen[key] {
			out = append(out, replacement)
			seen[key] = true
		}
	}
	if len(out) == 0 {
		return writeAtomic(path, "")
	}
	return writeAtomic(path, strings.Join(out, "\n")+"\n")
}
