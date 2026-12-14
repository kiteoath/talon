package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"talon/internal/cuaplugin"
)

// runCUA implements the optional plugin's management CLI. It never starts or
// stops a node and never touches the protected verify scripts.
func runCUA(args []string) int {
	rest, opts, err := parseCUAOptions(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon cua: %v\n\n", err)
		cuaUsage()
		return 2
	}
	if len(rest) == 0 {
		cuaUsage()
		return 2
	}
	if rest[0] == "help" || rest[0] == "-h" || rest[0] == "--help" {
		cuaUsage()
		return 0
	}

	manager := cuaplugin.NewManager(opts)
	ctx := context.Background()

	switch rest[0] {
	case "status":
		if len(rest) != 1 {
			fmt.Fprintln(os.Stderr, "talon cua status: unexpected arguments")
			return 2
		}
		status := manager.Status(ctx)
		payload, err := json.Marshal(status)
		if err != nil {
			fmt.Fprintf(os.Stderr, "talon cua status: %v\n", err)
			return 1
		}
		fmt.Println(string(payload))
		// The status command is diagnostic: a missing plugin is not a CLI
		// failure. It always exits 0 and reports installed:false.
		return 0

	case "daemon":
		if len(rest) < 2 {
			cuaUsage()
			return 2
		}
		switch rest[1] {
		case "start":
			if len(rest) != 2 {
				fmt.Fprintln(os.Stderr, "talon cua daemon start: unexpected arguments")
				return 2
			}
			if err := manager.StartDaemon(ctx); err != nil {
				fmt.Fprintf(os.Stderr, "talon cua daemon start: %s\n", cuaErrorText(err))
				return 1
			}
			fmt.Println(`{"ok":true,"daemon":"running"}`)
			return 0
		case "stop":
			if len(rest) != 2 {
				fmt.Fprintln(os.Stderr, "talon cua daemon stop: unexpected arguments")
				return 2
			}
			if err := manager.StopDaemon(ctx); err != nil {
				fmt.Fprintf(os.Stderr, "talon cua daemon stop: %s\n", cuaErrorText(err))
				return 1
			}
			fmt.Println(`{"ok":true,"daemon":"stopped"}`)
			return 0
		case "autostart":
			if len(rest) != 3 {
				fmt.Fprintln(os.Stderr, "talon cua daemon autostart: expected on|off|status")
				return 2
			}
			out, err := manager.Autostart(ctx, rest[2])
			if err != nil {
				fmt.Fprintf(os.Stderr, "talon cua daemon autostart: %s\n", cuaErrorText(err))
				return 1
			}
			printRaw(out)
			return 0
		default:
			fmt.Fprintf(os.Stderr, "talon cua daemon: unknown subcommand %q\n", rest[1])
			return 2
		}

	case "update":
		if len(rest) != 2 || rest[1] != "check" {
			fmt.Fprintln(os.Stderr, "talon cua update: expected `update check`")
			return 2
		}
		out, err := manager.UpdateCheck(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "talon cua update check: %s\n", cuaErrorText(err))
			return 1
		}
		printRaw(string(out))
		return 0

	default:
		fmt.Fprintf(os.Stderr, "talon cua: unknown subcommand %q\n", rest[0])
		cuaUsage()
		return 2
	}
}

func cuaUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  talon cua status [--data-dir <path>] [--cua-driver <path>]
  talon cua daemon start|stop
  talon cua daemon autostart on|off|status
  talon cua update check

The plugin is optional. Without cua-driver, "talon cua status" prints
{"installed":false,...} and exits 0; coordinate computer.act actions are
unaffected.
`)
}

// parseCUAOptions accepts the shared flags anywhere in argv, then returns the
// remaining command words. This keeps `daemon autostart on --data-dir X` and
// `--data-dir X daemon autostart on` equivalent.
func parseCUAOptions(args []string) ([]string, cuaplugin.Options, error) {
	opts := cuaplugin.Options{}
	var rest []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, hasValue := strings.Cut(arg, "=")
		takeValue := func() (string, error) {
			if hasValue {
				return value, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s requires a value", name)
			}
			i++
			return args[i], nil
		}
		switch name {
		case "--data-dir":
			v, err := takeValue()
			if err != nil {
				return nil, opts, err
			}
			opts.DataDir = v
		case "--cua-driver":
			v, err := takeValue()
			if err != nil {
				return nil, opts, err
			}
			opts.DriverPath = v
		case "--timeout":
			v, err := takeValue()
			if err != nil {
				return nil, opts, err
			}
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return nil, opts, fmt.Errorf("--timeout must be a positive duration (got %q)", v)
			}
			opts.Timeout = d
		case "-h", "--help":
			rest = append(rest, "help")
		default:
			rest = append(rest, arg)
		}
	}
	if opts.DataDir == "" {
		opts.DataDir = defaultDataDir()
	}
	return rest, opts, nil
}

func printRaw(text string) {
	text = strings.TrimRight(text, "\r\n")
	if text == "" {
		return
	}
	fmt.Println(text)
}

// cuaErrorText keeps the machine-readable code in computer.act output while
// giving the CLI a useful detail line.
func cuaErrorText(err error) string {
	var pluginErr *cuaplugin.Error
	if errors.As(err, &pluginErr) {
		if pluginErr.Detail != "" {
			return pluginErr.Code + ": " + pluginErr.Detail
		}
		return pluginErr.Code
	}
	return err.Error()
}
