package profile

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

const defaultLiveEmitInterval = 100 * time.Millisecond // ~10 Hz

// liveSnapshot holds a single point-in-time memory reading for the live ANSI status line.
type liveSnapshot struct {
	elapsed       time.Duration
	rssBytes      int64
	peakBytes     int64
	rateMiBPerSec float64
	oomWatch      string
}

// liveMonitor asynchronously renders crisp ~10 Hz ANSI terminal status updates to an io.Writer
// without ever blocking the /proc/<pid>/status sampler goroutine.
type liveMonitor struct {
	w        io.Writer
	interval time.Duration
	memAvail int64

	mu     sync.Mutex
	closed bool
	latest *liveSnapshot
	dirty  bool

	notify     chan struct{}
	stopCh     chan struct{}
	writerDone chan struct{}
	stopOnce   sync.Once
}

func startLiveMonitor(w io.Writer, interval time.Duration) *liveMonitor {
	if w == nil {
		return nil
	}
	if interval <= 0 {
		interval = defaultLiveEmitInterval
	}
	m := &liveMonitor{
		w:          w,
		interval:   interval,
		memAvail:   readSystemMemAvailableBytes(),
		notify:     make(chan struct{}, 1),
		stopCh:     make(chan struct{}),
		writerDone: make(chan struct{}),
	}
	go m.loop()
	return m
}

// Publish records the latest RSS snapshot and signals the writer goroutine without blocking.
// If the writer is busy or slower than the sampler, intermediate snapshots are coalesced.
func (m *liveMonitor) Publish(elapsed time.Duration, rssBytes, peakBytes int64, rateMiBPerSec float64) {
	if m == nil {
		return
	}
	snap := liveSnapshot{
		elapsed:       elapsed,
		rssBytes:      rssBytes,
		peakBytes:     peakBytes,
		rateMiBPerSec: rateMiBPerSec,
		oomWatch:      classifyOOMWatch(rssBytes, peakBytes, rateMiBPerSec, m.memAvail),
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.latest = &snap
	m.dirty = true
	m.mu.Unlock()

	select {
	case m.notify <- struct{}{}:
	default:
	}
}

// Stop signals the writer goroutine to stop, clears the ANSI progress line if any status
// was emitted, and waits for the writer goroutine to exit cleanly. Safe to call multiple times.
func (m *liveMonitor) Stop() {
	if m == nil {
		return
	}
	m.stopOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
		close(m.stopCh)
	})
	<-m.writerDone
}

func (m *liveMonitor) loop() {
	defer close(m.writerDone)

	var lastEmit time.Time
	emitted := false

	emitLatest := func(force bool) {
		if !force && !lastEmit.IsZero() && time.Since(lastEmit) < m.interval {
			return
		}
		m.mu.Lock()
		if !m.dirty || m.latest == nil {
			m.mu.Unlock()
			return
		}
		snap := *m.latest
		m.dirty = false
		m.mu.Unlock()

		line := formatLiveStatusLine(snap)
		_, _ = io.WriteString(m.w, line)
		lastEmit = time.Now()
		emitted = true
	}

	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			if emitted {
				_, _ = io.WriteString(m.w, "\r\033[2K")
			}
			return
		case <-m.notify:
			// Emit immediately on first sample, then throttle to ~interval (10 Hz).
			emitLatest(!emitted)
		case <-ticker.C:
			emitLatest(false)
		}
	}
}

func formatLiveStatusLine(s liveSnapshot) string {
	elapsedSec := s.elapsed.Seconds()
	if elapsedSec < 0 {
		elapsedSec = 0
	}
	watch := s.oomWatch
	if watch == "" {
		watch = "OK"
	}
	return fmt.Sprintf("\r[nixperf live] elapsed=%.1fs | RSS=%.1f MiB (peak %.1f MiB, %+.1f MiB/s) | OOM-watch: %s\033[K",
		elapsedSec, bytesToMiB(s.rssBytes), bytesToMiB(s.peakBytes), s.rateMiBPerSec, watch)
}

func classifyOOMWatch(rssBytes, peakBytes int64, rateMiBPerSec float64, memAvailBytes int64) string {
	cur := max(rssBytes, peakBytes)
	if memAvailBytes > 0 {
		ratio := float64(cur) / float64(memAvailBytes)
		if ratio >= 0.80 {
			return "CRITICAL"
		}
		if ratio >= 0.50 {
			return "WARN"
		}
	}
	const giB = int64(1024 * 1024 * 1024)
	if cur >= 4*giB || (cur >= 2*giB && rateMiBPerSec >= 200.0) {
		return "CRITICAL"
	}
	if cur >= giB || rateMiBPerSec >= 100.0 {
		return "WARN"
	}
	return "OK"
}

func readSystemMemAvailableBytes() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	var avail, total int64
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "MemAvailable:") {
			if b, ok := parseProcKBField(line[len("MemAvailable:"):]); ok {
				avail = b
			}
		} else if strings.HasPrefix(line, "MemTotal:") {
			if b, ok := parseProcKBField(line[len("MemTotal:"):]); ok {
				total = b
			}
		}
		if avail > 0 && total > 0 {
			break
		}
	}
	if avail > 0 {
		return avail
	}
	return total
}
