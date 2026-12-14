package executor

// browser check：把本地已装的运行时版本和远端最新版本比一下。这里只读
// 版本文件，不下载、不替换任何东西；真正的安装仍然只能由用户显式调用
// browser.ensure 触发。
//
// chromium 的远端来源是 Chrome for Testing 的 last-known-good-versions.json；
// playwright 的远端来源是 npm 上最新 playwright-core 包里的 browsers.json
// （unpkg 直出），用 chromium revision 比较。两个来源都只读。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const (
	browserCheckPlaywrightVersionsURL = "https://unpkg.com/playwright-core@latest/browsers.json"
	browserCheckPlaywrightName        = "chromium"
)

// BrowserCheckResult is the JSON body of `talon browser check` and the payload
// the settings page uses to paint the "可升级" badge.
type BrowserCheckResult struct {
	Op               string `json:"op"`
	Runtime          string `json:"runtime"`
	Installed        bool   `json:"installed"`
	Path             string `json:"path"`
	InstalledVersion string `json:"installedVersion"`
	LatestVersion    string `json:"latestVersion"`
	UpdateAvailable  bool   `json:"updateAvailable"`
	Message          string `json:"message"`
}

// CheckBrowserRuntime reads the remote latest version for one runtime and
// compares it with the local install. It never installs anything.
func CheckBrowserRuntime(ctx context.Context, runtimeName string) (BrowserCheckResult, error) {
	dataDir, err := browserEnsureDataDir()
	if err != nil {
		return BrowserCheckResult{}, err
	}
	proxy := resolveEnsureProxy(currentBrowserDefaults().proxy)
	switch runtimeName = strings.ToLower(strings.TrimSpace(runtimeName)); runtimeName {
	case "chromium":
		latest, err := fetchStableBrowserVersion(ctx, proxy)
		if err != nil {
			return BrowserCheckResult{}, err
		}
		return checkInstalledBrowserRuntime("chromium", dataDir, latest, "", ""), nil
	case "playwright":
		revision, browserVersion, err := fetchPlaywrightLatestVersion(ctx, proxy)
		if err != nil {
			return BrowserCheckResult{}, err
		}
		return checkInstalledBrowserRuntime("playwright", dataDir, "", revision, browserVersion), nil
	case "":
		return BrowserCheckResult{}, cdpErrorf(cdpCodeEnsureFailed,
			"runtime is required (want \"chromium\" or \"playwright\")")
	default:
		return BrowserCheckResult{}, cdpErrorf(cdpCodeEnsureFailed,
			"invalid runtime %q (want \"chromium\" or \"playwright\")", runtimeName)
	}
}

// CheckBrowserRuntimes checks both supported runtimes. One remote source being
// unreachable does not hide the other result: the affected runtime gets a
// readable Message and no upgrade badge.
func CheckBrowserRuntimes(ctx context.Context) ([]BrowserCheckResult, error) {
	dataDir, err := browserEnsureDataDir()
	if err != nil {
		return nil, err
	}
	proxy := resolveEnsureProxy(currentBrowserDefaults().proxy)

	chromeLatest, chromeErr := fetchStableBrowserVersion(ctx, proxy)
	playwrightRevision, playwrightVersion, playwrightErr := fetchPlaywrightLatestVersion(ctx, proxy)
	if chromeErr != nil && playwrightErr != nil {
		return nil, fmt.Errorf("chromium: %v; playwright: %v", chromeErr, playwrightErr)
	}

	chromium := checkInstalledBrowserRuntime("chromium", dataDir, chromeLatest, "", "")
	if chromeErr != nil {
		chromium.LatestVersion = ""
		chromium.Message = "版本查询失败：" + chromeErr.Error()
	}
	playwright := checkInstalledBrowserRuntime("playwright", dataDir, "", playwrightRevision, playwrightVersion)
	if playwrightErr != nil {
		playwright.LatestVersion = ""
		playwright.Message = "版本查询失败：" + playwrightErr.Error()
	}
	return []BrowserCheckResult{chromium, playwright}, nil
}

// BrowserCheckExitCode is the documented `talon browser check` exit status:
// 1 when an installed runtime is behind, 0 otherwise. A runtime that is not
// installed never counts as an error.
func BrowserCheckExitCode(res BrowserCheckResult) int {
	if res.UpdateAvailable {
		return 1
	}
	return 0
}

// checkBrowserRuntimeAt is the testable core: versionsURL can point at an
// httptest server, dataDir at a temporary runtime layout. For chromium the
// document is the Chrome for Testing JSON; for playwright it is the npm
// package's browsers.json.
func checkBrowserRuntimeAt(ctx context.Context, runtimeName, versionsURL, dataDir, proxy string) (BrowserCheckResult, error) {
	runtimeName = strings.ToLower(strings.TrimSpace(runtimeName))
	switch runtimeName {
	case "chromium":
		latest, err := fetchStableBrowserVersionFrom(ctx, versionsURL, proxy)
		if err != nil {
			return BrowserCheckResult{}, err
		}
		return checkInstalledBrowserRuntime("chromium", dataDir, latest, "", ""), nil
	case "playwright":
		revision, browserVersion, err := fetchPlaywrightLatestVersionFrom(ctx, versionsURL, proxy)
		if err != nil {
			return BrowserCheckResult{}, err
		}
		return checkInstalledBrowserRuntime("playwright", dataDir, "", revision, browserVersion), nil
	default:
		return BrowserCheckResult{}, cdpErrorf(cdpCodeEnsureFailed,
			"invalid runtime %q (want \"chromium\" or \"playwright\")", runtimeName)
	}
}

func checkInstalledBrowserRuntime(runtimeName, dataDir, chromeLatest, playwrightRevision, playwrightVersion string) BrowserCheckResult {
	res := BrowserCheckResult{
		Op:      "check",
		Runtime: runtimeName,
	}
	var localRevision string
	switch runtimeName {
	case "chromium":
		var version string
		res.Installed, res.Path, version = ChromiumStatus(dataDir)
		res.InstalledVersion = version
		res.LatestVersion = strings.TrimSpace(chromeLatest)
	case "playwright":
		res.Path, _ = FindPlaywrightExecutableWithSource(dataDir)
		res.Installed = res.Path != ""
		localRevision = PlaywrightVersion(res.Path)
		res.InstalledVersion = localRevision
		res.LatestVersion = strings.TrimSpace(playwrightRevision)
	}

	if !res.Installed {
		res.Message = fmt.Sprintf("未安装 / 最新 %s / 无需升级（没装不算错）", displayVersion(res.LatestVersion))
		return res
	}
	if runtimeName == "playwright" {
		return describePlaywrightCheck(res, localRevision, playwrightRevision, playwrightVersion)
	}
	if res.InstalledVersion == "" {
		res.Message = fmt.Sprintf("已装（版本未知）/ 最新 %s / 无法判断是否需要升级", displayVersion(res.LatestVersion))
		return res
	}
	cmp, comparable := compareBrowserVersions(res.InstalledVersion, res.LatestVersion)
	if !comparable {
		res.Message = fmt.Sprintf("已装 %s / 最新 %s / 版本格式无法比较", res.InstalledVersion, displayVersion(res.LatestVersion))
		return res
	}
	switch {
	case cmp < 0:
		res.UpdateAvailable = true
		res.Message = fmt.Sprintf("已装 %s / 最新 %s / 需要升级", res.InstalledVersion, res.LatestVersion)
	case cmp == 0:
		res.Message = fmt.Sprintf("已装 %s / 最新 %s / 已是最新", res.InstalledVersion, res.LatestVersion)
	default:
		res.Message = fmt.Sprintf("已装 %s / 最新 %s / 已是最新（本地版本更高）", res.InstalledVersion, res.LatestVersion)
	}
	return res
}

func describePlaywrightCheck(res BrowserCheckResult, localRevision, latestRevision, latestBrowserVersion string) BrowserCheckResult {
	local := strings.TrimSpace(localRevision)
	latest := strings.TrimSpace(latestRevision)
	if local == "" {
		res.Message = fmt.Sprintf("已装（revision 未知）/ 最新 revision %s / 无法判断是否需要升级", displayVersion(latest))
		return res
	}
	cmp, comparable := compareBrowserVersions(local, latest)
	if !comparable {
		res.Message = fmt.Sprintf("已装 revision %s / 最新 revision %s / 版本格式无法比较", local, displayVersion(latest))
		return res
	}
	suffix := ""
	if v := strings.TrimSpace(latestBrowserVersion); v != "" {
		suffix = "（Chromium " + v + "）"
	}
	switch {
	case cmp < 0:
		res.UpdateAvailable = true
		res.Message = fmt.Sprintf("已装 revision %s / 最新 revision %s%s / 需要升级", local, latest, suffix)
	case cmp == 0:
		res.Message = fmt.Sprintf("已装 revision %s / 最新 revision %s%s / 已是最新", local, latest, suffix)
	default:
		res.Message = fmt.Sprintf("已装 revision %s / 最新 revision %s%s / 已是最新（本地版本更高）", local, latest, suffix)
	}
	return res
}

func displayVersion(version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return "未知"
	}
	return version
}

// fetchPlaywrightLatestVersion reads the chromium revision from npm's latest
// playwright-core browsers.json. unpkg redirects to the pinned package
// version; the HTTP client follows redirects by default.
func fetchPlaywrightLatestVersion(ctx context.Context, proxy string) (revision, browserVersion string, err error) {
	return fetchPlaywrightLatestVersionFrom(ctx, browserCheckPlaywrightVersionsURL, proxy)
}

func fetchPlaywrightLatestVersionFrom(ctx context.Context, versionsURL, proxy string) (revision, browserVersion string, err error) {
	versionsURL = strings.TrimSpace(versionsURL)
	reqCtx, cancel := context.WithTimeout(ctx, browserEnsureVersionTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, versionsURL, nil)
	if err != nil {
		return "", "", cdpErrorf(cdpCodeEnsureFailed, "GET %s: %v", versionsURL, err)
	}
	client, err := newEnsureHTTPClient(proxy, browserEnsureVersionTimeout)
	if err != nil {
		return "", "", cdpErrorf(cdpCodeEnsureFailed,
			"代理配置无效 %q: %v（%s）", proxy, err, browserEnsureProxyHint(proxy))
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", cdpErrorf(cdpCodeEnsureFailed,
			"GET %s: %v（%s）", versionsURL, err, browserEnsureProxyHint(proxy))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", "", cdpErrorf(cdpCodeEnsureFailed,
			"GET %s: HTTP %d（%s）", versionsURL, resp.StatusCode, browserEnsureProxyHint(proxy))
	}

	var payload struct {
		Browsers []struct {
			Name           string `json:"name"`
			Revision       string `json:"revision"`
			BrowserVersion string `json:"browserVersion"`
		} `json:"browsers"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", "", cdpErrorf(cdpCodeEnsureFailed,
			"parse %s: %v", versionsURL, err)
	}
	for _, browser := range payload.Browsers {
		if browser.Name != browserCheckPlaywrightName {
			continue
		}
		revision = strings.TrimSpace(browser.Revision)
		browserVersion = strings.TrimSpace(browser.BrowserVersion)
		break
	}
	if revision == "" {
		return "", "", cdpErrorf(cdpCodeEnsureFailed,
			"%s has no %s revision", versionsURL, browserCheckPlaywrightName)
	}
	return revision, browserVersion, nil
}

// compareBrowserVersions compares dotted numeric versions. It returns
// comparable=false for values such as a label, so the caller reports "无法比较"
// instead of inventing an answer.
func compareBrowserVersions(a, b string) (int, bool) {
	ap, aok := parseVersionParts(a)
	bp, bok := parseVersionParts(b)
	if !aok || !bok {
		return 0, false
	}
	n := len(ap)
	if len(bp) > n {
		n = len(bp)
	}
	for i := 0; i < n; i++ {
		var av, bv int
		if i < len(ap) {
			av = ap[i]
		}
		if i < len(bp) {
			bv = bp[i]
		}
		switch {
		case av < bv:
			return -1, true
		case av > bv:
			return 1, true
		}
	}
	return 0, true
}

func parseVersionParts(version string) ([]int, bool) {
	version = strings.TrimSpace(version)
	if version == "" {
		return nil, false
	}
	fields := strings.FieldsFunc(version, func(r rune) bool {
		return r == '.' || r == '-' || r == '_'
	})
	if len(fields) < 1 {
		return nil, false
	}
	parts := make([]int, 0, len(fields))
	for _, field := range fields {
		if field == "" {
			continue
		}
		n, err := strconv.Atoi(field)
		if err != nil {
			return nil, false
		}
		parts = append(parts, n)
	}
	if len(parts) == 0 {
		return nil, false
	}
	return parts, true
}
