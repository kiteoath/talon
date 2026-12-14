//go:build !windows

package executor

import (
	"os"
	"strconv"
	"strings"
)

// platformInfo is a small portable fallback. Windows is the phase-one target;
// this keeps the project buildable elsewhere without adding dependencies.
func platformInfo(info *Info) {
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if v, err := strconv.ParseFloat(f[0], 64); err == nil {
				info.Uptime = int64(v)
			}
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			v, err := strconv.ParseUint(f[1], 10, 64)
			if err != nil {
				continue
			}
			switch f[0] {
			case "MemTotal:":
				info.Mem.TotalBytes = v * 1024
			case "MemAvailable:":
				info.Mem.AvailableBytes = v * 1024
			}
		}
		if info.Mem.TotalBytes >= info.Mem.AvailableBytes {
			info.Mem.UsedBytes = info.Mem.TotalBytes - info.Mem.AvailableBytes
		}
		if info.Mem.TotalBytes > 0 {
			info.Mem.UsedPercent = float64(info.Mem.UsedBytes) * 100 / float64(info.Mem.TotalBytes)
		}
	}
}
