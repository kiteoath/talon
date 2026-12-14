//go:build !windows

package ui

import "os/exec"

func configureHubSpawn(cmd *exec.Cmd) {}
