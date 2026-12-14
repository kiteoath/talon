// Package updatefeed is the single definition of Talon's release sources.
//
// Both the CLI updater and the settings UI read this table, so a new mirror is
// added in exactly one place. Release assets follow the same layout on both
// platforms:
//
//	<BaseURL>/<tag>/version.json
//	<BaseURL>/<tag>/<package>
//
// The newest tag is discovered through each platform's release API because
// AtomGit does not implement GitHub's /releases/latest/download alias (it
// answers 200 with the web app's HTML instead of the asset).
package updatefeed

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
)

const (
	GitHub  = "github"
	AtomGit = "atomgit"
	// Default is used when config.toml omits update_mirror or records a value
	// this build does not know.
	Default = GitHub

	// Update channels are orthogonal to mirrors: a channel picks which
	// manifest is read, a mirror picks which release site is queried.
	ChannelStable = "stable"
	ChannelBeta   = "beta"
	// DefaultChannel is used when config.toml omits update_channel.
	DefaultChannel = ChannelStable
)

// Source is one downloadable release feed.
type Source struct {
	Name    string // "github" | "atomgit"
	BaseURL string // release asset root: <BaseURL>/<tag>/<file>
	// LatestReleaseAPI returns the newest release as JSON with a tag_name
	// field. Both GitHub and AtomGit implement this shape.
	LatestReleaseAPI string
	// LatestAlias allows <BaseURL>/latest/<file> as a fallback when the API is
	// rate-limited or temporarily unavailable. GitHub supports it; AtomGit
	// does not, so it stays false there.
	LatestAlias bool
	// Label is the operator-facing name used by the settings UI. Keeping it
	// here means the UI does not hard-code platform URLs or names.
	Label string
}

// Sources is the authoritative mirror table.
var Sources = map[string]Source{
	GitHub: {
		Name:             GitHub,
		BaseURL:          "https://github.com/kiteoath/talon/releases/download",
		LatestReleaseAPI: "https://api.github.com/repos/kiteoath/talon/releases/latest",
		LatestAlias:      true,
		Label:            "GitHub（默认）",
	},
	AtomGit: {
		Name:             AtomGit,
		BaseURL:          "https://atomgit.com/kiteoath/talon/releases/download",
		LatestReleaseAPI: "https://api.atomgit.com/api/v5/repos/kiteoath/talon/releases/latest",
		Label:            "AtomGit（国内）",
	},
}

// Parse normalizes a config/CLI value. Matching is case-insensitive and
// surrounding whitespace is ignored. An empty value means the default. The
// returned bool is false only for a non-empty value this build does not know.
func Parse(raw string) (string, bool) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return Default, true
	}
	if _, ok := Sources[value]; ok {
		return value, true
	}
	return Default, false
}

// Normalize is Parse without the validity flag: unknown values fall back to
// the default instead of failing.
func Normalize(raw string) string {
	name, _ := Parse(raw)
	return name
}

// Get looks up a normalized source name.
func Get(name string) (Source, bool) {
	source, ok := Sources[Normalize(name)]
	return source, ok
}

// Names returns the stable presentation order: GitHub first, AtomGit second.
func Names() []string {
	return []string{GitHub, AtomGit}
}

// Other returns the source to try after name.
func Other(name string) string {
	if Normalize(name) == AtomGit {
		return GitHub
	}
	return AtomGit
}

// ResolveBase turns a source into the concrete download root for its newest
// release. A source without a discovery API is treated as an already-resolved
// base, which keeps tests and custom mirrors simple.
func ResolveBase(ctx context.Context, client *http.Client, source Source) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(source.BaseURL), "/")
	if base == "" {
		return "", fmt.Errorf("更新源 %s 没有配置地址", source.Name)
	}
	if strings.TrimSpace(source.LatestReleaseAPI) == "" {
		return base, nil
	}
	if client == nil {
		client = &http.Client{}
	}
	tag, err := LatestTag(ctx, client, source.LatestReleaseAPI)
	if err == nil {
		return base + "/" + url.PathEscape(tag), nil
	}
	if source.LatestAlias {
		// GitHub's latest alias needs no API and is not rate-limited. If the
		// alias is wrong the manifest request will still fail loudly.
		return base + "/latest", nil
	}
	return "", fmt.Errorf("解析最新 Release 失败：%w", err)
}

// LatestTag reads tag_name from a GitHub- or AtomGit-style release API.
func LatestTag(ctx context.Context, client *http.Client, apiURL string) (string, error) {
	if client == nil {
		client = &http.Client{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Cache-Control", "no-store")
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "talon-updater")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("网络错误（GET %s）：%w", RedactURL(apiURL), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		lowerBody := strings.ToLower(string(body))
		if resp.StatusCode == http.StatusNotFound ||
			(resp.StatusCode == http.StatusBadRequest && strings.Contains(lowerBody, "release not found")) {
			return "", fmt.Errorf("发布源还没有 Release（GET %s：HTTP %d）",
				RedactURL(apiURL), resp.StatusCode)
		}
		return "", fmt.Errorf("GET %s：HTTP %d", RedactURL(apiURL), resp.StatusCode)
	}
	var payload struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", fmt.Errorf("Release API 返回的不是合法 JSON（%s）：%v", RedactURL(apiURL), err)
	}
	tag := strings.TrimSpace(payload.TagName)
	if tag == "" {
		return "", fmt.Errorf("Release API 缺少 tag_name（%s）", RedactURL(apiURL))
	}
	// Tags are used as one path segment. Reject separators and traversal
	// rather than letting a malformed release response escape the source root.
	if tag == "." || tag == ".." || strings.ContainsAny(tag, `/\`) {
		return "", fmt.Errorf("Release tag %q 不是合法的单段路径", tag)
	}
	return tag, nil
}

// ManifestURL is the stable version manifest for one release tag.
func ManifestURL(base string) string {
	return ManifestURLForChannel(base, ChannelStable)
}

// ManifestURLForChannel returns version.json for stable and version-beta.json
// for beta. An unknown channel is treated as stable, matching NormalizeChannel.
func ManifestURLForChannel(base, channel string) string {
	name := strings.TrimRight(base, "/") + "/version.json"
	if NormalizeChannel(channel) == ChannelBeta {
		name = strings.TrimRight(base, "/") + "/version-beta.json"
	}
	return name
}

// ParseChannel normalizes update_channel. Empty means stable; the bool is
// false only for a non-empty unknown value.
func ParseChannel(raw string) (string, bool) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return ChannelStable, true
	}
	switch value {
	case ChannelStable, ChannelBeta:
		return value, true
	default:
		return ChannelStable, false
	}
}

// NormalizeChannel is ParseChannel without the validity flag.
func NormalizeChannel(raw string) string {
	name, _ := ParseChannel(raw)
	return name
}

// PackageURL is one release artifact under a resolved download root.
func PackageURL(base, name string) string {
	return strings.TrimRight(base, "/") + "/" + name
}

// PackageName derives the release artifact name from a manifest version.
// Release builds use the bare version (no leading "v").
func PackageName(version string) string {
	v := strings.TrimSpace(version)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	switch runtime.GOOS {
	case "windows":
		return fmt.Sprintf("talon-%s-windows-amd64.zip", v)
	case "linux":
		return fmt.Sprintf("talon-%s-linux-%s.tar.gz", v, runtime.GOARCH)
	default:
		return fmt.Sprintf("talon-%s-%s-%s.tar.gz", v, runtime.GOOS, runtime.GOARCH)
	}
}

// RedactURL removes credentials and query strings before a URL is printed or
// written to a log. Update URLs should not normally carry either, but --base
// is operator-supplied and signed URLs are a real possibility.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		// Never fall back to the raw string: it may contain a credential in a
		// form this parser cannot separate.
		return "<invalid URL>"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}
