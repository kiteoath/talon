package executor

import (
	"net"
	"os"
	"runtime"
)

// CPUInfo describes the processor(s) visible to the node.
type CPUInfo struct {
	Cores int    `json:"cores"`
	Model string `json:"model"`
}

// MemInfo describes physical memory. Zero values mean the platform could not
// report them.
type MemInfo struct {
	TotalBytes     uint64  `json:"total_bytes"`
	AvailableBytes uint64  `json:"available_bytes"`
	UsedBytes      uint64  `json:"used_bytes"`
	UsedPercent    float64 `json:"used_percent"`
}

// DiskInfo describes one mounted volume.
type DiskInfo struct {
	Name       string `json:"name"`
	TotalBytes uint64 `json:"total_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
}

// NetInfo describes one network interface.
type NetInfo struct {
	Name         string   `json:"name"`
	HardwareAddr string   `json:"hardware_addr,omitempty"`
	Addresses    []string `json:"addresses"`
}

// ProcInfo is one process entry.
type ProcInfo struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
}

// Info is the result of sys.info. The contract requires cpu, mem, disk, net,
// uptime and processes; hostname/os/arch are extra convenience fields.
type Info struct {
	CPU       CPUInfo    `json:"cpu"`
	Mem       MemInfo    `json:"mem"`
	Disk      []DiskInfo `json:"disk"`
	Net       []NetInfo  `json:"net"`
	Uptime    int64      `json:"uptime"`
	Processes []ProcInfo `json:"processes"`
	Hostname  string     `json:"hostname"`
	OS        string     `json:"os"`
	Arch      string     `json:"arch"`
}

// Collect gathers a best-effort snapshot of the local machine.
func Collect() Info {
	host, _ := os.Hostname()
	info := Info{
		CPU: CPUInfo{
			Cores: runtime.NumCPU(),
			Model: os.Getenv("PROCESSOR_IDENTIFIER"),
		},
		Disk:      []DiskInfo{},
		Net:       []NetInfo{},
		Processes: []ProcInfo{},
		Hostname:  host,
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}

	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			ni := NetInfo{
				Name:         iface.Name,
				HardwareAddr: iface.HardwareAddr.String(),
				Addresses:    []string{},
			}
			addrs, err := iface.Addrs()
			if err == nil {
				for _, a := range addrs {
					ni.Addresses = append(ni.Addresses, a.String())
				}
			}
			info.Net = append(info.Net, ni)
		}
	}

	platformInfo(&info)
	return info
}
