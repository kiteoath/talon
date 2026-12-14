//go:build windows

package executor

import (
	"encoding/csv"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetDiskFreeSpaceExW  = kernel32.NewProc("GetDiskFreeSpaceExW")
	procGetLogicalDrives     = kernel32.NewProc("GetLogicalDrives")
	procGetDriveTypeW        = kernel32.NewProc("GetDriveTypeW")
	procGetTickCount64       = kernel32.NewProc("GetTickCount64")
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func platformInfo(info *Info) {
	// Physical memory.
	var m memoryStatusEx
	m.Length = uint32(unsafe.Sizeof(m))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m))); r != 0 {
		info.Mem.TotalBytes = m.TotalPhys
		info.Mem.AvailableBytes = m.AvailPhys
		if m.TotalPhys >= m.AvailPhys {
			info.Mem.UsedBytes = m.TotalPhys - m.AvailPhys
		}
		if m.TotalPhys > 0 {
			info.Mem.UsedPercent = float64(info.Mem.UsedBytes) * 100 / float64(m.TotalPhys)
		}
	}

	// Uptime.
	if err := procGetTickCount64.Find(); err == nil {
		ticks, _, _ := procGetTickCount64.Call()
		info.Uptime = int64(ticks / 1000)
	}

	// Fixed local volumes.
	if err := procGetLogicalDrives.Find(); err == nil {
		mask, _, _ := procGetLogicalDrives.Call()
		for i := 0; i < 26; i++ {
			if mask&(1<<uint(i)) == 0 {
				continue
			}
			root := string(rune('A'+i)) + ":\\"
			rootPtr, err := syscall.UTF16PtrFromString(root)
			if err != nil {
				continue
			}
			driveType, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(rootPtr)))
			if driveType != 3 { // DRIVE_FIXED
				continue
			}
			var free, total, totalFree uint64
			ok, _, _ := procGetDiskFreeSpaceExW.Call(
				uintptr(unsafe.Pointer(rootPtr)),
				uintptr(unsafe.Pointer(&free)),
				uintptr(unsafe.Pointer(&total)),
				uintptr(unsafe.Pointer(&totalFree)),
			)
			if ok != 0 {
				info.Disk = append(info.Disk, DiskInfo{
					Name:       root,
					TotalBytes: total,
					FreeBytes:  free,
				})
			}
		}
	}

	// Process list. tasklist is present on every supported Windows version.
	if out, err := exec.Command("tasklist", "/FO", "CSV", "/NH").Output(); err == nil {
		info.Processes = parseTasklist(string(out))
	}
}

func parseTasklist(out string) []ProcInfo {
	procs := make([]ProcInfo, 0, 128)
	r := csv.NewReader(strings.NewReader(out))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	for {
		rec, err := r.Read()
		if err != nil {
			break
		}
		if len(rec) < 2 || strings.EqualFold(strings.TrimSpace(rec[0]), "INFO:") {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(rec[1]))
		if err != nil {
			continue
		}
		procs = append(procs, ProcInfo{PID: pid, Name: strings.TrimSpace(rec[0])})
		if len(procs) >= 500 {
			break
		}
	}
	return procs
}
