//go:build windows || linux

package executor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"talon/internal/cuaplugin"
)

// cuaManagerMu guards the process-wide plugin manager. The public
// executor.Run signature deliberately stays unchanged; startup code calls
// ConfigureCUA with the resolved data-dir instead.
var (
	cuaManagerMu sync.RWMutex
	cuaManager   *cuaplugin.Manager
)

// ConfigureCUA binds the optional plugin to this process. driverPath is the
// --cua-driver override (empty normally). It is safe to call before any
// executor goroutine starts; a nil manager falls back to executable-dir
// discovery on first use.
func ConfigureCUA(dataDir, driverPath string) {
	manager := cuaplugin.NewManager(cuaplugin.Options{
		DataDir:    dataDir,
		DriverPath: driverPath,
	})
	cuaManagerMu.Lock()
	cuaManager = manager
	cuaManagerMu.Unlock()
}

func currentCUAManager() *cuaplugin.Manager {
	cuaManagerMu.RLock()
	manager := cuaManager
	cuaManagerMu.RUnlock()
	if manager != nil {
		return manager
	}
	cuaManagerMu.Lock()
	defer cuaManagerMu.Unlock()
	if cuaManager == nil {
		dataDir := ""
		if exe, err := os.Executable(); err == nil {
			dataDir = filepath.Dir(exe)
		}
		cuaManager = cuaplugin.NewManager(cuaplugin.Options{DataDir: dataDir})
	}
	return cuaManager
}

// CloseCUA ends the logical cua-driver session and releases the long-lived MCP
// child. It is separate from Run so the public executor.Run signature does
// not change; process startup calls it on shutdown.
func CloseCUA() {
	cuaManagerMu.Lock()
	manager := cuaManager
	cuaManager = nil
	cuaManagerMu.Unlock()
	if manager != nil {
		_ = manager.Close()
	}
}

type treeActionResult struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
	cuaplugin.TreeResult
}

type elementClickActionResult struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
	cuaplugin.ClickResult
}

// cuaAction is called before the existing input-desktop/SendInput path. It
// only claims the two additive usages: action=tree, and click addressed by
// element/element_index. Coordinate clicks are left byte-for-byte alone.
func cuaAction(ctx context.Context, action string, p *computerActParams) (any, bool, error) {
	switch action {
	case "tree":
		result, err := cuaTree(ctx, p)
		return result, true, err
	case "click":
		if p.Element == nil && p.ElementIndex == nil {
			return nil, false, nil
		}
		result, err := cuaElementClick(ctx, p)
		return result, true, err
	default:
		return nil, false, nil
	}
}

func cuaTree(ctx context.Context, p *computerActParams) (any, error) {
	window := stringPtrValue(p.Window)
	if strings.TrimSpace(window) == "" {
		return nil, invalidParams("tree requires window")
	}
	result, err := currentCUAManager().Tree(ctx, cuaplugin.TreeRequest{
		Window:         window,
		Query:          strings.TrimSpace(p.Query),
		MaxElements:    intPtrValue(p.MaxElements),
		WithScreenshot: p.WithScreenshot,
		TimeoutMS:      intPtrValue(p.TimeoutMS),
	})
	if err != nil {
		return nil, err
	}
	return treeActionResult{OK: true, Action: "tree", TreeResult: *result}, nil
}

func cuaElementClick(ctx context.Context, p *computerActParams) (any, error) {
	window := stringPtrValue(p.Window)
	if strings.TrimSpace(window) == "" {
		return nil, invalidParams("click with element requires window")
	}
	match := strings.ToLower(strings.TrimSpace(p.Match))
	if match != "" && match != "exact" && match != "contains" {
		return nil, invalidParams("match must be exact or contains, got %q", p.Match)
	}
	if p.ElementIndex != nil && *p.ElementIndex <= 0 {
		return nil, invalidParams("element_index must be positive")
	}
	if p.Element == nil && p.ElementIndex == nil {
		return nil, invalidParams("click with element requires element or element_index")
	}
	result, err := currentCUAManager().Click(ctx, cuaplugin.ClickRequest{
		Window:       window,
		Element:      stringPtrValue(p.Element),
		ElementIndex: p.ElementIndex,
		SnapshotID:   stringPtrValue(p.SnapshotID),
		Match:        match,
		Role:         stringPtrValue(p.Role),
		TimeoutMS:    intPtrValue(p.TimeoutMS),
	})
	if err != nil {
		return nil, err
	}
	return elementClickActionResult{OK: true, Action: "click", ClickResult: *result}, nil
}

func stringPtrValue(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func intPtrValue(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}
