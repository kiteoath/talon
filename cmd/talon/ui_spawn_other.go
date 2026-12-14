//go:build !windows

package main

import "os/exec"

func configureUISpawn(cmd *exec.Cmd) {}
