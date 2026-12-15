package ui

import (
	"strings"

	"talon/internal/config"
)

// ConnectionOptionsResult is returned by SaveConnectionOptions. HubProxy,
// TLSMode, TLSPin and AutoReconnect are the normalized values read back from
// config.toml; OK is false and Message explains why when validation fails.
type ConnectionOptionsResult struct {
	OK            bool   `json:"ok"`
	Message       string `json:"message"`
	ConfigPath    string `json:"configPath"`
	HubProxy      string `json:"hubProxy"`
	TLSMode       string `json:"tlsMode"`
	TLSPin        string `json:"tlsPin"`
	AutoReconnect bool   `json:"autoReconnect"`
}

// SaveNodeTags validates and persists the node-local tags immediately. The
// node reports them in its next hello frame; Hub-side manual tags remain
// authoritative for the Hub record.
func (c *Core) SaveNodeTags(tags []string) SaveResult {
	res := SaveResult{ConfigPath: config.Path(c.DataDir)}
	normalized, err := config.NormalizeTags(tags)
	if err != nil {
		res.Message = "未保存：" + err.Error()
		return res
	}
	if err := config.SaveNodeTags(c.DataDir, normalized); err != nil {
		res.Message = "写入 config.toml 失败：" + err.Error()
		return res
	}
	res.OK = true
	res.Message = "标签已保存到 config.toml；节点下次连接或重连时上报 Hub（Hub 侧手动修改的标签优先）。"
	return res
}

// SaveConnectionOptions validates and persists hub_proxy / tls_mode / tls_pin
// / auto_reconnect immediately. A validation failure leaves config.toml
// untouched. The returned message always says the change takes effect on the
// next connection.
func (c *Core) SaveConnectionOptions(hubProxy, tlsMode, tlsPin string, autoReconnect bool) ConnectionOptionsResult {
	res := ConnectionOptionsResult{ConfigPath: config.Path(c.DataDir)}
	if err := config.SaveConnectionOptions(c.DataDir, hubProxy, tlsMode, tlsPin, autoReconnect); err != nil {
		res.Message = "未保存：" + err.Error()
		return res
	}
	values, err := config.Load(c.DataDir)
	if err != nil {
		res.Message = "已保存，但读取 config.toml 失败：" + err.Error()
		return res
	}
	mode := strings.ToLower(strings.TrimSpace(values.TLSMode))
	if mode == "" {
		mode = config.TLSModeStrict
	}
	res.OK = true
	res.HubProxy = values.HubProxy
	res.TLSMode = mode
	res.TLSPin = values.TLSPin
	res.AutoReconnect = values.AutoReconnect
	res.Message = "连接选项已保存到 config.toml；已连接的节点点「立即重连」或重启节点后生效。"
	return res
}
