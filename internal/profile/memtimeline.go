package profile

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MemSample captures a live resident memory reading from /proc/<pid>/status.
type MemSample struct {
	ElapsedMs float64 `json:"elapsed_ms"`
	RSSBytes  int64   `json:"rss_bytes"`
}

const (
	defaultMemSampleInterval = 25 * time.Millisecond
	maxMemTimelineSamples    = 2000
)

// memSampler polls /proc/<pid>/status on Linux in a background goroutine while a child
// evaluator process runs. On non-Linux systems (where /proc/<pid>/status does not exist),
// it gracefully exits on the first failed read with zero overhead.
type memSampler struct {
	pid      int
	start    time.Time
	interval time.Duration
	procPath string

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
	live     *liveMonitor

	// Written only by the sampler goroutine before closing doneCh; read only after <-doneCh.
	samples []MemSample
	peakRSS int64
}

func startMemSampler(pid int, start time.Time, interval time.Duration) *memSampler {
	return startMemSamplerWithLive(pid, start, interval, nil)
}

func startMemSamplerWithLive(pid int, start time.Time, interval time.Duration, liveWriter io.Writer) *memSampler {
	if interval <= 0 {
		interval = defaultMemSampleInterval
	}
	s := &memSampler{
		pid:      pid,
		start:    start,
		interval: interval,
		procPath: fmt.Sprintf("/proc/%d/status", pid),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
		live:     startLiveMonitor(liveWriter, defaultLiveEmitInterval),
	}
	if pid <= 0 {
		close(s.doneCh)
		return s
	}
	go s.loop()
	return s
}

func (s *memSampler) loop() {
	defer close(s.doneCh)

	// Take an immediate initial sample; if /proc isn't available (non-Linux or already exited),
	// stop immediately instead of spinning.
	if !s.sampleOnce() {
		return
	}

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			// Take one best-effort final reading before stopping.
			s.sampleOnce()
			return
		case <-ticker.C:
			if !s.sampleOnce() {
				return
			}
		}
	}
}

func (s *memSampler) sampleOnce() bool {
	raw, err := os.ReadFile(s.procPath)
	if err != nil {
		return false
	}
	vmRSS, vmHWM, ok := parseProcStatusMemory(raw)
	if !ok {
		return false
	}
	if vmRSS > s.peakRSS {
		s.peakRSS = vmRSS
	}
	if vmHWM > s.peakRSS {
		s.peakRSS = vmHWM
	}
	elapsedMs := float64(time.Since(s.start).Microseconds()) / 1000.0
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	s.appendSample(MemSample{
		ElapsedMs: elapsedMs,
		RSSBytes:  vmRSS,
	})
	if s.live != nil {
		rate := memoryGrowthRateMiBPerSec(s.samples)
		s.live.Publish(time.Since(s.start), vmRSS, s.peakRSS, rate)
	}
	return true
}

func (s *memSampler) appendSample(ms MemSample) {
	if len(s.samples) < maxMemTimelineSamples {
		s.samples = append(s.samples, ms)
		return
	}
	// Downsample in-place by keeping every other point (preserving start and latest)
	// so very long evaluations never accumulate unbounded timeline memory.
	out := s.samples[:0]
	for i := 0; i < len(s.samples); i += 2 {
		out = append(out, s.samples[i])
	}
	s.samples = append(out, ms)
}

// Stop terminates sampling, waits for the goroutine to exit, and returns a copy of the
// collected timeline and observed peak RSS bytes. Safe to call multiple times.
func (s *memSampler) Stop() ([]MemSample, int64) {
	if s == nil {
		return nil, 0
	}
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	<-s.doneCh
	if s.live != nil {
		s.live.Stop()
	}
	if len(s.samples) == 0 {
		return nil, s.peakRSS
	}
	cp := make([]MemSample, len(s.samples))
	copy(cp, s.samples)
	return cp, s.peakRSS
}

// parseProcStatusMemory extracts VmRSS and VmHWM (in bytes) from Linux /proc/<pid>/status content.
func parseProcStatusMemory(data []byte) (vmRSSBytes int64, vmHWMBytes int64, ok bool) {
	var foundRSS, foundHWM bool
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "VmRSS:") {
			if b, parsed := parseProcKBField(line[len("VmRSS:"):]); parsed {
				vmRSSBytes = b
				foundRSS = true
			}
		} else if strings.HasPrefix(line, "VmHWM:") {
			if b, parsed := parseProcKBField(line[len("VmHWM:"):]); parsed {
				vmHWMBytes = b
				foundHWM = true
			}
		}
		if foundRSS && foundHWM {
			break
		}
	}
	if !foundRSS && foundHWM {
		vmRSSBytes = vmHWMBytes
	}
	if !foundHWM && foundRSS {
		vmHWMBytes = vmRSSBytes
	}
	return vmRSSBytes, vmHWMBytes, foundRSS || foundHWM
}

func parseProcKBField(val string) (int64, bool) {
	fields := strings.Fields(val)
	if len(fields) == 0 {
		return 0, false
	}
	n, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	if len(fields) >= 2 {
		switch strings.ToLower(fields[1]) {
		case "kb", "kib":
			return n * 1024, true
		case "mb", "mib":
			return n * 1024 * 1024, true
		case "gb", "gib":
			return n * 1024 * 1024 * 1024, true
		case "b":
			return n, true
		}
	}
	return n * 1024, true
}

// detectOOMKilled determines whether a failed child evaluation was terminated by the OOM killer
// or an out-of-memory allocator failure (SIGKILL / exit code 137 / std::bad_alloc / Boehm GC OOM).
func detectOOMKilled(ctx context.Context, exitCode int, ps *os.ProcessState, stderr string, timeline []MemSample, peakRSS int64) (oom bool, normalizedExit int) {
	normalizedExit = exitCode
	signaled, sigNum := exitSignalInfo(ps)
	if signaled && exitCode < 0 && sigNum > 0 {
		normalizedExit = 128 + sigNum
	}

	lowErr := strings.ToLower(stderr)
	stderrOOM := strings.Contains(lowErr, "out of memory") ||
		strings.Contains(lowErr, "std::bad_alloc") ||
		strings.Contains(lowErr, "cannot allocate memory") ||
		strings.Contains(lowErr, "memory allocation of") && strings.Contains(lowErr, "failed") ||
		strings.Contains(lowErr, "gc warning: out of memory") ||
		strings.Contains(lowErr, "oom-kill")

	if stderrOOM {
		return true, normalizedExit
	}

	// If our own timeout context cancelled the process, exec.CommandContext kills it with SIGKILL.
	// Do not misclassify an intentional timeout as an OOM kill.
	if ctx != nil && ctx.Err() != nil {
		return false, normalizedExit
	}

	// SIGKILL (signal 9) or POSIX exit code 137 (128+9) strongly indicates OOM killer termination.
	if normalizedExit == 137 || (signaled && sigNum == 9) {
		return true, 137
	}

	// Memory spike crash: non-zero exit (e.g. SIGABRT=134 / SIGSEGV=139) paired with steep RSS spike >= 512 MiB.
	if normalizedExit != 0 && len(timeline) >= 3 && peakRSS >= 512*1024*1024 {
		first := timeline[0].RSSBytes
		last := timeline[len(timeline)-1].RSSBytes
		if last >= 512*1024*1024 && (first == 0 || float64(last) >= float64(first)*2.5) && (normalizedExit == 134 || normalizedExit == 139) {
			return true, normalizedExit
		}
	}

	return false, normalizedExit
}

// memoryGrowthRateMiBPerSec computes average RSS growth rate over the sampled timeline.
func memoryGrowthRateMiBPerSec(timeline []MemSample) float64 {
	if len(timeline) < 2 {
		return 0
	}
	first := timeline[0]
	last := timeline[len(timeline)-1]
	dtSec := (last.ElapsedMs - first.ElapsedMs) / 1000.0
	if dtSec <= 0 {
		return 0
	}
	return bytesToMiB(last.RSSBytes-first.RSSBytes) / dtSec
}
