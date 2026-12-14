package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"strings"

	"talon/internal/config"
	"talon/internal/logging"
	"talon/internal/mcp"
)

// runMCP runs the MCP facade. Without --http it speaks newline-delimited
// JSON-RPC on stdin/stdout; with --http it serves POST /mcp on a loopback
// address. Both transports share the same mcp.Server and tool set.
func runMCP(args []string) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	hub := fs.String("hub", "http://127.0.0.1:18790", "hub management API URL")
	token := fs.String("token", "", "hub token (or set TALON_HUB_TOKEN)")
	dataDir := fs.String("data-dir", "", "data directory (default: directory of talon.exe)")
	session := fs.String("session", "mcp", "session sent on /invoke for leases and process isolation")
	httpAddr := fs.String("http", "", "Streamable HTTP listen address (loopback only), e.g. 127.0.0.1:18791")
	disable := fs.String("disable", "", "comma-separated tool names not to expose")
	timeoutMS := fs.Int("timeout", 30000, "default execution timeout in milliseconds")
	maxOutput := fs.Int("max-output", 1048576, "max text bytes returned by one tool call")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if strings.TrimSpace(*httpAddr) != "" {
		addr, err := mcp.ValidateLoopbackAddr(*httpAddr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "talon mcp: --http 只允许回环地址（127.0.0.1 / [::1] / localhost），需要对外请用反代: %v\n", err)
			return 2
		}
		*httpAddr = addr
	}
	if *timeoutMS < 0 {
		fmt.Fprintln(os.Stderr, "talon mcp: --timeout must not be negative")
		return 2
	}
	if *maxOutput < 0 {
		fmt.Fprintln(os.Stderr, "talon mcp: --max-output must not be negative")
		return 2
	}

	if *dataDir == "" {
		*dataDir = defaultDataDir()
	}

	values, err := config.Load(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon mcp: cannot read config.toml (continuing): %v\n", err)
	}

	// Token precedence: explicit --token, then TALON_HUB_TOKEN (so it does not
	// appear in ps), then config.toml. The value itself is never logged.
	resolvedToken := strings.TrimSpace(*token)
	if resolvedToken == "" {
		resolvedToken = strings.TrimSpace(os.Getenv("TALON_HUB_TOKEN"))
	}
	if resolvedToken == "" {
		resolvedToken = values.NodeToken
	}
	if resolvedToken == "" {
		resolvedToken = values.Token
	}

	closeLog, logErr := logging.SetupPrefix(*dataDir, "talon-mcp-")
	if logErr != nil {
		fmt.Fprintf(os.Stderr, "talon mcp: cannot open log file (continuing without file logging): %v\n", logErr)
		closeLog = func() {}
	}
	defer closeLog()

	disabled := parseToolList(*disable)
	log.Printf("talon mcp: starting hub=%s session=%s token_present=%v timeout_ms=%d max_output=%d disabled=%v",
		*hub, *session, resolvedToken != "", *timeoutMS, *maxOutput, disabled)

	server := mcp.New(mcp.Config{
		Hub:       *hub,
		Token:     resolvedToken,
		Session:   *session,
		TimeoutMS: *timeoutMS,
		MaxOutput: *maxOutput,
		Disabled:  disabled,
	})
	if *httpAddr != "" {
		return runMCPHTTP(*httpAddr, server)
	}
	if err := mcp.Serve(context.Background(), os.Stdin, os.Stdout, server); err != nil {
		log.Printf("talon mcp: transport failed: %v", err)
		fmt.Fprintf(os.Stderr, "talon mcp: transport failed: %v\n", err)
		return 1
	}
	log.Printf("talon mcp: stdin closed, exiting")
	return 0
}

// runMCPHTTP serves the same tool set over Streamable HTTP. The listener is
// created here (not inside ServeHTTP) so a bind failure is reported to stderr
// and an OS-chosen port 0 can be announced before requests arrive. stdout stays
// untouched in this mode: the only startup line goes to stderr for probes.
func runMCPHTTP(addr string, server *mcp.Server) int {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Printf("talon mcp: cannot listen on %s: %v", addr, err)
		fmt.Fprintf(os.Stderr, "talon mcp: 无法监听 %s: %v\n", addr, err)
		return 1
	}
	endpoint := mcp.HTTPEndpoint(ln.Addr())
	fmt.Fprintf(os.Stderr, "talon mcp: listening on %s\n", endpoint)
	log.Printf("talon mcp: HTTP listening on %s", endpoint)

	ctx, cancel := signalContext()
	defer cancel()
	if err := mcp.ServeHTTP(ctx, ln, server); err != nil {
		log.Printf("talon mcp: HTTP transport failed: %v", err)
		fmt.Fprintf(os.Stderr, "talon mcp: HTTP transport failed: %v\n", err)
		return 1
	}
	log.Printf("talon mcp: HTTP server shut down")
	return 0
}

func parseToolList(csv string) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(csv, ",") {
		name := strings.TrimSpace(part)
		if name != "" {
			out[name] = true
		}
	}
	return out
}
