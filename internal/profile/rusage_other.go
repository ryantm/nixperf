//go:build !linux && !darwin

package profile

import "os"

type ProcessMetrics struct {
	UserCPUMs       float64 `json:"user_cpu_ms"`
	SysCPUMs        float64 `json:"sys_cpu_ms"`
	PeakRSSBytes    int64   `json:"peak_rss_bytes"`
	MinorPageFaults int64   `json:"minor_page_faults"`
	MajorPageFaults int64   `json:"major_page_faults"`
}

func extractProcessMetrics(ps *os.ProcessState) ProcessMetrics {
	return ProcessMetrics{}
}
