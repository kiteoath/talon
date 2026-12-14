package main

// talon browser：无 UI 环境（尤其是 Linux）下的浏览器诊断 / 下载入口。
// status、ensure 和 check 直接复用 internal/ui 的后端，保证与设置页看到的行为一致。

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"talon/internal/executor"
	"talon/internal/ui"
)

func runBrowser(args []string) int {
	rest, dataDir, err := parseBrowserOptions(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon browser: %v\n\n", err)
		browserUsage()
		return 2
	}
	if len(rest) == 0 || rest[0] == "help" || rest[0] == "-h" || rest[0] == "--help" {
		browserUsage()
		if len(rest) == 0 {
			return 2
		}
		return 0
	}

	core := ui.NewCore(dataDir)
	switch rest[0] {
	case "status":
		if len(rest) != 1 {
			fmt.Fprintln(os.Stderr, "talon browser status: unexpected arguments")
			return 2
		}
		printBrowserJSON(core.GetBrowserSettings())
		return 0

	case "list":
		if len(rest) != 1 {
			fmt.Fprintln(os.Stderr, "talon browser list: unexpected arguments")
			return 2
		}
		settings := core.GetBrowserSettings()
		printBrowserJSON(settings.Candidates)
		return 0

	case "ensure":
		if len(rest) != 2 {
			fmt.Fprintln(os.Stderr, "talon browser ensure: expected exactly one runtime (chromium or playwright)")
			return 2
		}
		runtimeName := strings.ToLower(strings.TrimSpace(rest[1]))
		if runtimeName != "chromium" && runtimeName != "playwright" {
			fmt.Fprintf(os.Stderr, "talon browser ensure: unknown runtime %q (want chromium or playwright)\n", rest[1])
			return 2
		}
		res := core.EnsureBrowserRuntime(runtimeName)
		printBrowserJSON(res)
		if !res.OK {
			return 1
		}
		return 0

	case "check":
		if len(rest) > 2 {
			fmt.Fprintln(os.Stderr, "talon browser check: expected at most one runtime (chromium or playwright)")
			return 2
		}
		runtimeName := "chromium"
		if len(rest) == 2 {
			runtimeName = strings.ToLower(strings.TrimSpace(rest[1]))
		}
		if runtimeName != "chromium" && runtimeName != "playwright" {
			fmt.Fprintf(os.Stderr, "talon browser check: unknown runtime %q (want chromium or playwright)\n", runtimeName)
			return 2
		}
		res, err := core.CheckBrowserRuntime(runtimeName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "talon browser check: %v\n", err)
			return 2
		}
		printBrowserCheck(res)
		return executor.BrowserCheckExitCode(res)

	default:
		fmt.Fprintf(os.Stderr, "talon browser: unknown subcommand %q\n\n", rest[0])
		browserUsage()
		return 2
	}
}

func printBrowserJSON(v any) {
	payload, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon browser: %v\n", err)
		return
	}
	fmt.Println(string(payload))
}

// printBrowserCheck keeps the human-readable contract:
//
//	chromium: 已装 131.0.6778.85 / 最新 132.0.0.1 / 需要升级
//
// The JSON form is available from `browser status`; `check` exists to be read
// by a person or a shell `if`.
func printBrowserCheck(res executor.BrowserCheckResult) {
	label := strings.TrimSpace(res.Runtime)
	if label == "" {
		label = "browser"
	}
	fmt.Printf("%s: %s\n", label, res.Message)
	if res.Path != "" {
		fmt.Printf("  路径：%s\n", res.Path)
	}
}

func browserUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  talon browser status               [--data-dir <path>]
  talon browser list                 [--data-dir <path>]
  talon browser ensure <runtime>     [--data-dir <path>]
  talon browser check [runtime]      [--data-dir <path>]

status  prints the effective browser settings (same JSON as the settings page).
list    prints the auto-detected Edge / Chrome / Chromium candidates.
ensure  installs one full-browser runtime into <data-dir>/browsers/:
          chromium    Chrome for Testing's complete chrome build
          playwright  Playwright's own chromium (local cache, system cache,
                      or npx -y playwright@latest install chromium)
        Nothing is ever downloaded automatically by launch.
check   compares the installed runtime with the remote latest version
        (Chrome for Testing stable for chromium, playwright-core's browsers.json
        revision for playwright).
        Exit codes: 0 = up to date or not installed, 1 = update available,
                    2 = version lookup failed. It never downloads anything.
        runtime defaults to chromium.
`)
}

// parseBrowserOptions accepts --data-dir before or after the subcommand. The
// returned words are the remaining subcommand arguments.
func parseBrowserOptions(args []string) ([]string, string, error) {
	dataDir := ""
	var rest []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, hasValue := strings.Cut(arg, "=")
		switch name {
		case "--data-dir":
			if hasValue {
				dataDir = value
				continue
			}
			if i+1 >= len(args) {
				return nil, "", fmt.Errorf("--data-dir requires a value")
			}
			i++
			dataDir = args[i]
		case "-h", "--help":
			rest = append(rest, "help")
		default:
			if strings.HasPrefix(arg, "-") {
				return nil, "", fmt.Errorf("unknown flag %q", arg)
			}
			rest = append(rest, arg)
		}
	}
	if dataDir == "" {
		dataDir = defaultDataDir()
	}
	return rest, dataDir, nil
}
