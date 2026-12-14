package main

// `talon --version` used to fall into the unknown-command branch: the version
// banner went to stdout, but "talon: unknown command ..." also went to stderr.
// These tests run the real main() in a child process so the exit status and
// both streams are observed exactly as a shell would see them.

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestVersionFlagAliases(t *testing.T) {
	for _, arg := range []string{"--version", "-v", "version"} {
		t.Run(arg, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=TestVersionFlagHelperProcess", "--", arg)
			cmd.Env = append(os.Environ(), "TALON_VERSION_HELPER=1")
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("%s exited with %v (stderr %q)", arg, err, stderr.String())
			}
			out := stdout.String()
			if !strings.Contains(out, "Talon ") || !strings.Contains(out, "protocol") {
				t.Fatalf("%s stdout = %q, want a Talon version banner", arg, out)
			}
			if strings.Contains(out, "unknown command") {
				t.Fatalf("%s stdout leaked the unknown-command error: %q", arg, out)
			}
			if got := stderr.String(); strings.TrimSpace(got) != "" {
				t.Fatalf("%s wrote to stderr: %q", arg, got)
			}
		})
	}
}

// TestVersionFlagHelperProcess is not a normal test: the parent runs only this
// function in a child process and then inspects exit code/stdout/stderr.
func TestVersionFlagHelperProcess(t *testing.T) {
	if os.Getenv("TALON_VERSION_HELPER") != "1" {
		return
	}
	arg := ""
	for i, a := range os.Args {
		if a == "--" && i+1 < len(os.Args) {
			arg = os.Args[i+1]
			break
		}
	}
	if arg == "" {
		t.Fatal("helper process received no version argument")
	}
	os.Args = []string{"talon", arg}
	main()
}
