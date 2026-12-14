package ui

import (
	"fmt"
	"strings"

	"talon/internal/config"
)

// UpdateChannelOption is one radio row for the stable/beta channel picker.
type UpdateChannelOption struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Current bool   `json:"current"`
}

// UpdateOptionsInfo backs the update options section of the 更新 card.
type UpdateOptionsInfo struct {
	OK              bool                  `json:"ok"`
	AutoCheckUpdate bool                  `json:"autoCheckUpdate"`
	Channel         string                `json:"channel"`
	Configured      string                `json:"configured"`
	Valid           bool                  `json:"valid"`
	Channels        []UpdateChannelOption `json:"channels"`
	ConfigPath      string                `json:"configPath"`
	Message         string                `json:"message"`
}

// GetUpdateOptions reads auto_check_update and update_channel from config.toml.
func (c *Core) GetUpdateOptions() UpdateOptionsInfo {
	raw := ""
	autoCheck := true
	readErr := error(nil)
	info := UpdateOptionsInfo{
		OK:       true,
		Valid:    true,
		Channels: make([]UpdateChannelOption, 0, 2),
	}
	if c != nil {
		info.ConfigPath = config.Path(c.DataDir)
		values, err := config.Load(c.DataDir)
		if err != nil {
			readErr = err
		} else {
			raw = strings.TrimSpace(values.UpdateChannel)
			autoCheck = values.AutoCheckUpdate
		}
	}
	name, known := config.ParseUpdateChannel(raw)
	info.AutoCheckUpdate = autoCheck
	info.Channel = name
	info.Configured = raw
	info.Valid = known
	for _, optionName := range []string{config.UpdateChannelStable, config.UpdateChannelBeta} {
		info.Channels = append(info.Channels, UpdateChannelOption{
			Name:    optionName,
			Label:   config.UpdateChannelLabel(optionName),
			Current: optionName == name,
		})
	}
	switch {
	case readErr != nil:
		info.OK = false
		info.Message = "读取 config.toml 失败：" + readErr.Error()
	case raw != "" && !known:
		info.Message = fmt.Sprintf(
			"update_channel 的值 %q 不认识，已按 stable 处理。可选：stable / beta", raw)
	}
	return info
}

// SaveUpdateOptions writes auto_check_update and update_channel immediately.
func (c *Core) SaveUpdateOptions(autoCheck bool, channel string) UpdateOptionsInfo {
	if c == nil {
		return UpdateOptionsInfo{Message: "未保存：没有数据目录。"}
	}
	if _, ok := config.ParseUpdateChannel(channel); !ok {
		info := c.GetUpdateOptions()
		info.OK = false
		info.Message = fmt.Sprintf("未保存：未知更新渠道 %q，可选：stable / beta", strings.TrimSpace(channel))
		return info
	}
	if err := config.SaveUpdateOptions(c.DataDir, autoCheck, channel); err != nil {
		info := c.GetUpdateOptions()
		info.OK = false
		info.Message = "保存失败：" + err.Error()
		return info
	}
	info := c.GetUpdateOptions()
	info.OK = true
	checkLabel := "关闭"
	if autoCheck {
		checkLabel = "开启"
	}
	info.Message = fmt.Sprintf("已保存更新选项：渠道=%s，自动检查=%s；下次启动生效。",
		config.UpdateChannelLabel(info.Channel), checkLabel)
	return info
}
