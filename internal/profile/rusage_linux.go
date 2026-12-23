//go:build linux

package profile

import (
	"os"
	"syscall"
)

// ProcessMetrics holds OS-level resource usage for a child process.
type ProcessMetrics struct {
	UserCPUMs       float64 `json:"user_cpu_ms"`
	SysCPUMs        float64 `json:"sys_cpu_ms"`
	PeakRSSBytes    int64   `json:"peak_rss_bytes"`
	MinorPageFaults int64   `json:"minor_page_faults"`
	MajorPageFaults int64   `json:"major_page_faults"`
}

func extractProcessMetrics(ps *os.ProcessState) ProcessMetrics {
	if ps == nil {
		return ProcessMetrics{}
	}
	ru, ok := ps.SysUsage().(*syscall.Rusage)
	if !ok || ru == nil {
		return ProcessMetrics{}
	}
	return ProcessMetrics{
		UserCPUMs:       float64(ru.Utime.Sec)*1000.0 + float64(ru.Utime.Usec)/1000.0,
		SysCPUMs:        float64(ru.Stime.Sec)*1000.0 + float64(ru.Stime.Usec)/1000.0,
		PeakRSSBytes:    ru.Maxrss * 1024, // Linux getrusage Maxrss is in KiB
		MinorPageFaults: ru.Minflt,
		MajorPageFaults: ru.Majflt,
	}
}
