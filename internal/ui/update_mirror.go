package ui

// 更新源设置页的后端。平台名称、URL 与校验规则都在 updatefeed/config 里，
// UI 只负责展示与保存，不硬编码 GitHub/AtomGit 地址。

import (
	"fmt"
	"strings"

	"talon/internal/config"
)

// UpdateMirrorOption is one radio row in the shared settings control.
type UpdateMirrorOption struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	BaseURL string `json:"baseUrl"`
	Current bool   `json:"current"`
}

// UpdateMirrorInfo backs the 更新源 section on both node and hub settings.
type UpdateMirrorInfo struct {
	// Mirror is the effective value (invalid/empty config -> github).
	Mirror string `json:"mirror"`
	// Configured is the raw config.toml value before normalization.
	Configured string `json:"configured"`
	// Valid is false when Configured is a non-empty unknown name.
	Valid   bool                 `json:"valid"`
	Options []UpdateMirrorOption `json:"options"`
	Message string               `json:"message"`
}

// GetUpdateMirror reads config.toml without mutating it. An unknown value is
// reported in Message but still resolves to github, matching the CLI.
func (c *Core) GetUpdateMirror() UpdateMirrorInfo {
	raw := ""
	readErr := error(nil)
	if c != nil {
		values, err := config.Load(c.DataDir)
		if err != nil {
			readErr = err
		} else {
			raw = strings.TrimSpace(values.UpdateMirror)
		}
	}
	name, known := config.ParseUpdateMirror(raw)
	info := UpdateMirrorInfo{
		Mirror:     name,
		Configured: raw,
		Valid:      known,
		Options:    make([]UpdateMirrorOption, 0, 2),
	}
	for _, optionName := range []string{config.UpdateMirrorGitHub, config.UpdateMirrorAtomGit} {
		source, _ := config.UpdateSourceFor(optionName)
		info.Options = append(info.Options, UpdateMirrorOption{
			Name:    source.Name,
			Label:   config.UpdateMirrorLabel(source.Name),
			BaseURL: source.BaseURL,
			Current: source.Name == name,
		})
	}
	switch {
	case readErr != nil:
		info.Message = "读取 config.toml 失败：" + readErr.Error()
	case raw != "" && !known:
		info.Message = fmt.Sprintf(
			"update_mirror 的值 %q 不认识，已按 github 处理。可选：github / atomgit", raw)
	}
	return info
}

// SaveUpdateMirror writes the selected source immediately (there is no extra
// save button in the settings page). An unknown name is rejected so a typo
// cannot silently become github on disk.
func (c *Core) SaveUpdateMirror(name string) UpdateMirrorInfo {
	if c == nil {
		return UpdateMirrorInfo{Message: "未保存：没有数据目录。"}
	}
	if _, ok := config.ParseUpdateMirror(name); !ok {
		info := c.GetUpdateMirror()
		info.Message = fmt.Sprintf("未保存：未知更新源 %q，可选：github / atomgit", strings.TrimSpace(name))
		return info
	}
	if err := config.SaveUpdateMirror(c.DataDir, name); err != nil {
		info := c.GetUpdateMirror()
		info.Message = "保存失败：" + err.Error()
		return info
	}
	info := c.GetUpdateMirror()
	info.Message = "已保存更新源：" + config.UpdateMirrorLabel(info.Mirror) + "。"
	return info
}
