package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	UpdateChannelStable = "stable"
	UpdateChannelBeta   = "beta"
)

// ParseUpdateChannel normalizes an update_channel value. An empty value means
// stable. The bool is false only for a non-empty unknown value; callers still
// receive the stable fallback so a broken config never crashes a check.
func ParseUpdateChannel(raw string) (string, bool) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return UpdateChannelStable, true
	}
	switch value {
	case UpdateChannelStable, UpdateChannelBeta:
		return value, true
	default:
		return UpdateChannelStable, false
	}
}

// NormalizeUpdateChannel is ParseUpdateChannel without the validity flag.
func NormalizeUpdateChannel(raw string) string {
	name, _ := ParseUpdateChannel(raw)
	return name
}

// EffectiveUpdateChannel is the channel callers should actually use.
func (v Values) EffectiveUpdateChannel() string {
	return NormalizeUpdateChannel(v.UpdateChannel)
}

// UpdateChannelLabel returns the operator-facing label for a channel.
func UpdateChannelLabel(name string) string {
	switch NormalizeUpdateChannel(name) {
	case UpdateChannelBeta:
		return "测试版"
	default:
		return "稳定版"
	}
}

// SaveUpdateOptions writes auto_check_update and update_channel, preserving
// every other line in config.toml. Unknown channels are rejected before the
// file is touched.
func SaveUpdateOptions(dataDir string, autoCheck bool, channel string) error {
	name, ok := ParseUpdateChannel(channel)
	if !ok {
		return fmt.Errorf("未知更新渠道 %q，可选：stable / beta", strings.TrimSpace(channel))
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
	updates := map[string]string{
		"auto_check_update": "auto_check_update = " + strconv.FormatBool(autoCheck),
		"update_channel":    "update_channel = " + strconv.Quote(name),
	}
	return rewriteConfigLines(path, lines, updates, nil, []string{"auto_check_update", "update_channel"})
}

// writeUpdateOptionsLines appends the update option keys during a whole-file
// SaveNode/SaveHub rewrite.
func writeUpdateOptionsLines(b *strings.Builder, v Values) {
	if !v.AutoCheckUpdate {
		b.WriteString("auto_check_update = false\n")
	}
	channel := strings.ToLower(strings.TrimSpace(v.UpdateChannel))
	if channel != "" {
		b.WriteString("update_channel = " + strconv.Quote(channel) + "\n")
	}
}
