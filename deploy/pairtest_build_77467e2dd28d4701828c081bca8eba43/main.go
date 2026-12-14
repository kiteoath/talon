package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"talon/internal/config"
)

func main() {
	args := os.Args[1:]
	if len(args) == 0 || args[0] != "node" {
		fmt.Fprintln(os.Stderr, "fake talon: expected node subcommand")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("node", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "")
	pair := fs.String("pair", "", "")
	hub := fs.String("hub", "", "")
	name := fs.String("name", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		os.Exit(2)
	}
	if *dataDir == "" {
		fmt.Fprintln(os.Stderr, "fake talon: --data-dir is required")
		os.Exit(2)
	}

	// 安装器拉起常驻节点时没有 --pair：写一个标记并保持存活。
	if *pair == "" {
		_ = os.WriteFile(filepath.Join(*dataDir, "node-started.txt"), []byte("started\n"), 0o644)
		time.Sleep(90 * time.Second)
		return
	}

	rec, _ := json.Marshal(map[string]string{
		"pair": *pair, "hub": *hub, "name": *name, "data_dir": *dataDir,
	})
	_ = os.WriteFile(filepath.Join(*dataDir, "pair-args.json"), rec, 0o644)

	u, err := url.Parse(*hub)
	if err != nil || u.Host == "" {
		fmt.Fprintf(os.Stderr, "pair request failed: bad hub URL %q\n", *hub)
		os.Exit(1)
	}
	u.Path = "/pair"
	u.RawQuery = ""
	body, _ := json.Marshal(map[string]string{"code": *pair, "name": *name})
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(u.String(), "application/json", bytes.NewReader(body))
	if err != nil {
		fmt.Fprintf(os.Stderr, "pair request failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		fmt.Fprintf(os.Stderr, "pair rejected: HTTP %d %s\n", resp.StatusCode, strings.TrimSpace(string(msg)))
		os.Exit(1)
	}
	var result struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || result.Token == "" {
		fmt.Fprintln(os.Stderr, "pair rejected: invalid response")
		os.Exit(1)
	}

	// 复用真实节点的配置写入逻辑，验证 browser_proxy 等已有键确实被保留。
	v, err := config.Load(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot read config.toml: %v\n", err)
		os.Exit(1)
	}
	v.Hub = *hub
	v.Token = result.Token
	v.Name = *name
	if err := config.SaveNode(*dataDir, v); err != nil {
		fmt.Fprintf(os.Stderr, "cannot write config.toml: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("paired as %s\n", *name)
}