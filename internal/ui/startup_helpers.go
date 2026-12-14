package ui

import "strconv"

// appendDelayArg appends the node's --delay flag to a launch command when the
// configured startup delay is positive. Windows uses it for the Run command;
// Linux uses it for non-systemd autostart mechanisms (systemd gets
// ExecStartPre=/bin/sleep instead).
func appendDelayArg(command string, delaySeconds int) string {
	if delaySeconds <= 0 {
		return command
	}
	return command + " --delay " + strconv.Itoa(delaySeconds)
}

func (c *Core) crashRestartSupport(info StartupInfo) (bool, string) {
	return c.platformCrashRestartSupport(info)
}
