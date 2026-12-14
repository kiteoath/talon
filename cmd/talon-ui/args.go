package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

const usageText = `用法: talon-ui [选项]

选项:
  --data-dir <path>   数据目录（默认：talon-ui.exe 所在目录）
  --node-exe <path>   talon.exe 路径（由 talon ui 传入，本轮仅保存）
  --role <role>       窗口角色：node（默认）或 hub
  -h, --help          显示本帮助

未知参数会打印本用法并以退出码 2 结束。
`

type cliConfig struct {
	dataDir string
	nodeExe string
	role    string
}

// parseArgs parses the launcher contract. It accepts --data-dir, --node-exe
// and --role; everything else is an error so a typo cannot silently open a
// window pointed at the wrong data directory.
func parseArgs(args []string) (cfg cliConfig, help bool, err error) {
	fs := flag.NewFlagSet("talon-ui", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.dataDir, "data-dir", "", "data directory")
	fs.StringVar(&cfg.nodeExe, "node-exe", "", "path to talon.exe")
	fs.StringVar(&cfg.role, "role", "node", "window role: node or hub")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cliConfig{}, true, nil
		}
		return cliConfig{}, false, err
	}
	if fs.NArg() > 0 {
		return cliConfig{}, false, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	cfg.role = strings.ToLower(strings.TrimSpace(cfg.role))
	if cfg.role != "node" && cfg.role != "hub" {
		return cliConfig{}, false, fmt.Errorf("--role must be node or hub (got %q)", cfg.role)
	}
	return cfg, false, nil
}
