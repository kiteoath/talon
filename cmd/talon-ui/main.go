// Command talon-ui is the Wails/WebView2 shell around internal/ui.Core.
//
// It is launched by `talon ui` with:
//
//	talon-ui.exe --data-dir <dir> --node-exe <talon.exe> [--role node|hub]
//
// The frontend is a prebuilt static bundle under frontend/dist; Wails does not
// run npm for this project (see wails.json).
package main

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"

	"talon/internal/ui"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	cfg, help, err := parseArgs(os.Args[1:])
	if help {
		fmt.Fprint(os.Stdout, usageText)
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon-ui: %v\n\n%s", err, usageText)
		os.Exit(2)
	}

	if cfg.dataDir == "" {
		cfg.dataDir = defaultDataDir()
	}
	abs, err := filepath.Abs(cfg.dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon-ui: cannot resolve data dir: %v\n", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "talon-ui: cannot create data dir %s: %v\n", abs, err)
		os.Exit(1)
	}

	core := ui.NewCore(abs)
	core.NodeExe = cfg.nodeExe
	core.Role = cfg.role
	app := newApp(core)

	// Single instance is keyed by role and data dir, so a node window and a hub
	// window can coexist. The second instance wakes the first window and exits 0.
	lock, already, lockErr := acquireSingleInstance(abs, cfg.role)
	switch {
	case lockErr != nil:
		// A broken mutex must not make the settings window unusable.
		fmt.Fprintf(os.Stderr, "talon-ui: single-instance unavailable: %v\n", lockErr)
	case already:
		if err := lock.signal(); err != nil {
			fmt.Fprintf(os.Stderr, "talon-ui: cannot activate the existing window: %v\n", err)
		}
		lock.release()
		return
	default:
		defer lock.release()
		app.instance = lock
	}

	err = wails.Run(&options.App{
		Title:            windowTitle(cfg.role),
		Width:            900,
		Height:           640,
		MinWidth:         720,
		MinHeight:        520,
		BackgroundColour: options.NewRGB(15, 18, 24),
		AssetServer:      &assetserver.Options{Assets: assets},
		OnStartup:        app.startup,
		OnBeforeClose:    app.beforeClose,
		Bind:             []interface{}{app},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon-ui: wails: %v\n", err)
		os.Exit(1)
	}
}

// defaultDataDir mirrors `talon ui` when no --data-dir is supplied.
func defaultDataDir() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe)
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

// windowTitle keeps the OS window title in sync with --role. The page shell
// applies the same wording in-app; parseArgs has already validated the role.
func windowTitle(role string) string {
	if role == "hub" {
		return "Talon Hub"
	}
	return "Talon 节点"
}
