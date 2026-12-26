package report

import (
	"os"
	"strings"
)

// ReadSourceLine returns the trimmed 1-indexed line from file, caching file contents
// in cache when cache is non-nil. Returns "" for virtual/missing files or out-of-range lines.
func ReadSourceLine(cache map[string][]string, file string, line int) string {
	if file == "" || line <= 0 || strings.HasPrefix(file, "«") {
		return ""
	}
	var lines []string
	var ok bool
	if cache != nil {
		lines, ok = cache[file]
	}
	if !ok {
		raw, err := os.ReadFile(file)
		if err != nil {
			if cache != nil {
				cache[file] = nil
			}
			return ""
		}
		lines = strings.Split(string(raw), "\n")
		if cache != nil {
			cache[file] = lines
		}
	}
	if len(lines) == 0 || line > len(lines) {
		return ""
	}
	return strings.TrimSpace(lines[line-1])
}

// TruncateLine shortens s to at most maxLen bytes, appending "..." when truncated
// and maxLen > 3.
func TruncateLine(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}

// FirstLine returns the trimmed first line of s.
func FirstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return strings.TrimSpace(s)
}
