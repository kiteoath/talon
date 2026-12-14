package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Node tag limits. Tags are a node-local convenience that travels with the
// handshake; the Hub keeps the authoritative copy in NodeRecord.Tags.
const (
	MaxNodeTags  = 8
	MaxTagLength = 24
)

// TLS modes for the node's WebSocket connection to the Hub.
const (
	TLSModeStrict   = "strict"
	TLSModeInsecure = "insecure"
	TLSModePin      = "pin"
)

// HubProxySystem is the sentinel stored in hub_proxy for "use HTTPS_PROXY /
// HTTP_PROXY from the environment". It is deliberately not shared with
// browser_proxy: the browser download proxy and the Hub connection proxy have
// different semantics.
const HubProxySystem = "system"

// NormalizeTags trims, drops empty entries, removes duplicates preserving the
// first occurrence and enforces the documented limits (8 tags, 24 characters
// each). It is used by save paths, where invalid input must be rejected with a
// clear error instead of silently persisted.
func NormalizeTags(tags []string) ([]string, error) {
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		if tag == "" {
			continue
		}
		if n := utf8.RuneCountInString(tag); n > MaxTagLength {
			return nil, fmt.Errorf("标签 %q 超过 %d 个字符（当前 %d 个）", tag, MaxTagLength, n)
		}
		if seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	if len(out) > MaxNodeTags {
		return nil, fmt.Errorf("标签最多 %d 个（当前 %d 个）", MaxNodeTags, len(out))
	}
	return out, nil
}

// CleanTags is the lenient variant used when reading config.toml or a hello
// frame from an older or hand-edited peer: empty entries, duplicates and
// over-long tags are dropped, and at most MaxNodeTags survive. It never fails.
func CleanTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		if tag == "" || utf8.RuneCountInString(tag) > MaxTagLength || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
		if len(out) == MaxNodeTags {
			break
		}
	}
	return out
}

// NormalizeTLSMode returns one of strict/insecure/pin. An empty value is the
// documented default, strict; anything else is rejected rather than silently
// downgraded.
func NormalizeTLSMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	switch mode {
	case "", TLSModeStrict:
		return TLSModeStrict, nil
	case TLSModeInsecure, TLSModePin:
		return mode, nil
	}
	return "", fmt.Errorf("无效的 tls_mode %q（可选 strict / insecure / pin）", strings.TrimSpace(raw))
}

// DecodeTLSPin parses a SHA-256 certificate fingerprint such as
// "sha256:AB:CD:...". The algorithm prefix is optional and case-insensitive;
// colons, spaces and case are ignored. The result is always 32 raw bytes.
func DecodeTLSPin(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("tls_pin 为空")
	}
	if idx := strings.IndexByte(s, ':'); idx >= 0 {
		prefix := strings.ToLower(strings.TrimSpace(s[:idx]))
		switch {
		case prefix == "sha256":
			s = s[idx+1:]
		case isHexString(prefix):
			// Fingerprint pasted without the algorithm prefix, e.g. AB:CD:...
		default:
			return nil, fmt.Errorf("tls_pin 格式无效：需要 sha256:AB:CD:...（64 个十六进制字符）")
		}
	}
	var hexBuf strings.Builder
	hexBuf.Grow(64)
	for _, r := range s {
		if r == ':' || unicode.IsSpace(r) {
			continue
		}
		if !isHexRune(r) {
			return nil, fmt.Errorf("tls_pin 格式无效：需要 sha256:AB:CD:...（64 个十六进制字符）")
		}
		hexBuf.WriteRune(r)
	}
	hexStr := hexBuf.String()
	if len(hexStr) != 64 {
		return nil, fmt.Errorf("tls_pin 格式无效：需要 sha256:AB:CD:...（64 个十六进制字符）")
	}
	out := make([]byte, 32)
	for i := 0; i < len(out); i++ {
		hi := hexNibble(hexStr[i*2])
		lo := hexNibble(hexStr[i*2+1])
		out[i] = hi<<4 | lo
	}
	return out, nil
}

func isHexRune(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
}

func isHexString(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !isHexRune(r) {
			return false
		}
	}
	return true
}

func hexNibble(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

// NormalizeTLSPin returns the canonical uppercase colon-separated fingerprint
// ("sha256:AB:CD:...").
func NormalizeTLSPin(raw string) (string, error) {
	b, err := DecodeTLSPin(raw)
	if err != nil {
		return "", err
	}
	groups := make([]string, len(b))
	for i, v := range b {
		groups[i] = fmt.Sprintf("%02X", v)
	}
	return "sha256:" + strings.Join(groups, ":"), nil
}

// ValidateTLSOptions validates mode/pin together. pin mode requires a valid
// non-empty fingerprint; the other modes ignore any stale pin and return an
// empty normalized pin (so callers can clear it).
func ValidateTLSOptions(mode, pin string) (normalizedMode, normalizedPin string, err error) {
	normalizedMode, err = NormalizeTLSMode(mode)
	if err != nil {
		return "", "", err
	}
	if normalizedMode != TLSModePin {
		return normalizedMode, "", nil
	}
	if strings.TrimSpace(pin) == "" {
		return "", "", fmt.Errorf("tls_mode=pin 必须填写 tls_pin（格式 sha256:AB:CD:...）")
	}
	normalizedPin, err = NormalizeTLSPin(pin)
	if err != nil {
		return "", "", err
	}
	return normalizedMode, normalizedPin, nil
}

// NormalizeHubProxy validates hub_proxy. Empty means direct, "system" is the
// sentinel for HTTPS_PROXY / HTTP_PROXY, and otherwise an http:// or socks5://
// URL with a host is required. Error messages never echo the value, so proxy
// credentials embedded in userinfo cannot leak into logs.
func NormalizeHubProxy(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.EqualFold(s, HubProxySystem) {
		return HubProxySystem, nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("hub_proxy 无效：需要 http:// 或 socks5:// 地址")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "socks5" {
		return "", fmt.Errorf("hub_proxy 只支持 http:// 或 socks5://（当前协议 %q）", scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("hub_proxy 缺少主机名（需要 http:// 或 socks5:// 地址）")
	}
	return s, nil
}

func updateConfigKeys(dataDir string, updates map[string]string, remove map[string]bool, order []string) error {
	if len(updates) == 0 && len(remove) == 0 {
		return nil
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

// SaveNodeTags updates only the tags key in config.toml. All other keys
// (including hub/token/node_id, connection options and operator comments) are
// copied through untouched. An empty list removes the key.
func SaveNodeTags(dataDir string, tags []string) error {
	normalized, err := NormalizeTags(tags)
	if err != nil {
		return err
	}
	updates := map[string]string{}
	remove := map[string]bool{}
	if len(normalized) > 0 {
		updates["tags"] = "tags = [" + quoteList(normalized) + "]"
	} else {
		remove["tags"] = true
	}
	return updateConfigKeys(dataDir, updates, remove, []string{"tags"})
}

// SaveConnectionOptions validates and writes only the four connection keys
// (hub_proxy, tls_mode, tls_pin, auto_reconnect). Values are validated before
// the file is touched: pin mode without a valid fingerprint is rejected, never
// silently downgraded to strict or insecure.
func SaveConnectionOptions(dataDir, hubProxy, tlsMode, tlsPin string, autoReconnect bool) error {
	proxy, err := NormalizeHubProxy(hubProxy)
	if err != nil {
		return err
	}
	mode, pin, err := ValidateTLSOptions(tlsMode, tlsPin)
	if err != nil {
		return err
	}
	updates := map[string]string{
		"tls_mode":       "tls_mode = " + strconv.Quote(mode),
		"auto_reconnect": "auto_reconnect = " + strconv.FormatBool(autoReconnect),
	}
	remove := map[string]bool{}
	order := []string{"hub_proxy", "tls_mode", "tls_pin", "auto_reconnect"}
	if proxy != "" {
		updates["hub_proxy"] = "hub_proxy = " + strconv.Quote(proxy)
	} else {
		remove["hub_proxy"] = true
	}
	if pin != "" {
		updates["tls_pin"] = "tls_pin = " + strconv.Quote(pin)
	} else {
		remove["tls_pin"] = true
	}
	return updateConfigKeys(dataDir, updates, remove, order)
}
