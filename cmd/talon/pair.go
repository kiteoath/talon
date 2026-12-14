package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"talon/internal/config"
)

// runPair asks a locally running hub for a one-time pair code. It is a
// convenience wrapper around POST /pair/code; the loopback API still
// authenticates with the hub's shared node token from <data-dir>/config.toml.
func runPair(args []string) {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "hub data directory (default: directory of talon.exe)")
	port := fs.Int("port", 0, "hub API port (default: port in config.toml, else 18790)")
	name := fs.String("name", "", "optional remark for this code")
	_ = fs.Parse(args)

	if *dataDir == "" {
		*dataDir = defaultDataDir()
	}
	values, err := config.Load(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon pair: cannot read config.toml: %v\n", err)
		os.Exit(1)
	}
	token := strings.TrimSpace(values.NodeToken)
	if token == "" {
		fmt.Fprintf(os.Stderr, "talon pair: %s has no node_token; start the hub first\n", config.Path(*dataDir))
		os.Exit(1)
	}
	hubPort := *port
	if hubPort <= 0 {
		hubPort = values.HubPort
	}
	if hubPort <= 0 {
		hubPort = 18790
	}

	body, err := json.Marshal(map[string]string{"name": strings.TrimSpace(*name)})
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon pair: cannot encode request: %v\n", err)
		os.Exit(1)
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/pair/code", hubPort)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon pair: cannot build request: %v\n", err)
		os.Exit(1)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "talon pair: cannot reach hub at %s: %v\n", url, err)
		os.Exit(1)
	}
	defer resp.Body.Close()

	// On success "code" is the pairing code; on an error the hub's common
	// error shape also has a string "code", so the status check comes first.
	var result struct {
		Code      string `json:"code"`
		ExpiresAt int64  `json:"expires_at"`
		Name      string `json:"name"`
		Message   string `json:"message"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "talon pair: hub returned HTTP %d with an unreadable body: %v\n", resp.StatusCode, err)
		os.Exit(1)
	}
	if resp.StatusCode != http.StatusOK || result.Code == "" {
		msg := result.Message
		if msg == "" {
			msg = result.Code
		}
		if msg == "" {
			msg = "unexpected response"
		}
		fmt.Fprintf(os.Stderr, "talon pair: hub returned HTTP %d: %s\n", resp.StatusCode, msg)
		os.Exit(1)
	}

	expires := time.Unix(result.ExpiresAt, 0).Local()
	fmt.Printf("配对码: %s\n", result.Code)
	fmt.Printf("过期时间: %s (约 %s 后)\n", expires.Format("2006-01-02 15:04:05"), time.Until(expires).Round(time.Second))
	if result.Name != "" {
		fmt.Printf("备注: %s\n", result.Name)
	}
}
