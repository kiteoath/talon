//go:build linux

package ui

import (
	"strings"
	"testing"
)

func TestSystemdUnitPolicyRestartAndDelay(t *testing.T) {
	command := `"/opt/talon/talon" node --data-dir "/var/lib/talon"`
	unit := systemdUnitContentWithPolicy(command, "multi-user.target", linuxAutostartPolicy{
		CrashRestart: true,
		DelaySeconds: 7,
	})
	for _, want := range []string{"ExecStart=" + command, "ExecStartPre=/bin/sleep 7", "Restart=on-failure"} {
		if !strings.Contains(unit, want) {
			t.Fatalf("systemd unit missing %q:\n%s", want, unit)
		}
	}
	off := systemdUnitContentWithPolicy(command, "multi-user.target", linuxAutostartPolicy{
		CrashRestart: false,
		DelaySeconds: 0,
	})
	if !strings.Contains(off, "Restart=no") {
		t.Fatalf("crash_restart=false must disable restart:\n%s", off)
	}
	if strings.Contains(off, "ExecStartPre=") {
		t.Fatalf("zero delay must not add ExecStartPre:\n%s", off)
	}
}

func TestLinuxCrashRestartSupportHonest(t *testing.T) {
	supported, detail := (&Core{}).crashRestartSupport(StartupInfo{
		Supported:      true,
		Mechanism:      "systemd-system",
		MechanismLabel: "systemd 系统单元",
	})
	if !supported || !strings.Contains(detail, "on-failure") {
		t.Fatalf("systemd support = %v, %q", supported, detail)
	}
	supported, detail = (&Core{}).crashRestartSupport(StartupInfo{
		Supported:      true,
		Mechanism:      "cron",
		MechanismLabel: "cron @reboot",
	})
	if supported || !strings.Contains(detail, "不支持") || !strings.Contains(detail, "退出码") {
		t.Fatalf("cron support should be honestly unsupported: %v, %q", supported, detail)
	}
}
