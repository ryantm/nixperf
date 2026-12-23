package profile

import (
	"bufio"
	"bytes"
	"sort"
	"strconv"
	"strings"
)

// CallSiteTiming summarizes exact wall-clock timings from `--trace-function-calls`.
type CallSiteTiming struct {
	Display     string  `json:"display"`
	Scope       string  `json:"scope"`
	Calls       int64   `json:"calls"`
	TotalInclMs float64 `json:"total_incl_ms"`
	TotalSelfMs float64 `json:"total_self_ms"`
	MaxInclMs   float64 `json:"max_incl_ms"`
	AvgSelfUs   float64 `json:"avg_self_us"`
}

// CallTraceSummary aggregates exact nanosecond function call trace events and IFD messages.
type CallTraceSummary struct {
	TotalEvents int64            `json:"total_events"`
	TopBySelf   []CallSiteTiming `json:"top_by_self,omitempty"`
	TopByIncl   []CallSiteTiming `json:"top_by_incl,omitempty"`
	IFDEvents   []string         `json:"ifd_events,omitempty"`
}

// ParseCallTrace parses stderr lines from `--trace-function-calls` and `--option trace-import-from-derivation true`.
func ParseCallTrace(stderr []byte, workDir string, topN int) *CallTraceSummary {
	if topN <= 0 {
		topN = 15
	}
	res := &CallTraceSummary{}
	if len(stderr) == 0 {
		return res
	}

	type stackEntry struct {
		key       string
		scope     string
		enterNs   int64
		childNs   int64
	}
	type siteAgg struct {
		display   string
		scope     string
		calls     int64
		inclNs    int64
		selfNs    int64
		maxInclNs int64
		active    int
	}

	var stack []stackEntry
	sites := make(map[string]*siteAgg)
	seenIFD := make(map[string]bool)

	scanner := bufio.NewScanner(bytes.NewReader(stderr))
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.Contains(line, "import from derivation") || strings.Contains(line, "building '") && strings.Contains(line, "IFD") {
			if !seenIFD[line] {
				seenIFD[line] = true
				res.IFDEvents = append(res.IFDEvents, line)
			}
			continue
		}
		// Format: `function-trace entered <loc> at <ns>` or `function-trace exited <loc> at <ns>`
		var isEnter bool
		var rest string
		if strings.HasPrefix(line, "function-trace entered ") {
			isEnter = true
			rest = line[len("function-trace entered "):]
		} else if strings.HasPrefix(line, "function-trace exited ") {
			isEnter = false
			rest = line[len("function-trace exited "):]
		} else {
			continue
		}
		atIdx := strings.LastIndex(rest, " at ")
		if atIdx <= 0 {
			continue
		}
		locRaw := rest[:atIdx]
		ts, err := strconv.ParseInt(strings.TrimSpace(rest[atIdx+4:]), 10, 64)
		if err != nil {
			continue
		}
		res.TotalEvents++
		fi := parseFrame(locRaw, workDir)
		ag, ok := sites[fi.Display]
		if !ok {
			ag = &siteAgg{display: fi.Display, scope: fi.Scope}
			sites[fi.Display] = ag
		}
		if isEnter {
			ag.active++
			stack = append(stack, stackEntry{
				key:     fi.Display,
				scope:   fi.Scope,
				enterNs: ts,
			})
		} else if len(stack) > 0 {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			dur := ts - top.enterNs
			if dur < 0 {
				dur = 0
			}
			self := dur - top.childNs
			if self < 0 {
				self = 0
			}
			tAg := sites[top.key]
			tAg.calls++
			tAg.selfNs += self
			tAg.active--
			// Only add inclusive time when leaving the outermost recursive activation to prevent double counting.
			if tAg.active <= 0 {
				tAg.active = 0
				tAg.inclNs += dur
				if dur > tAg.maxInclNs {
					tAg.maxInclNs = dur
				}
			}
			if len(stack) > 0 {
				stack[len(stack)-1].childNs += dur
			}
		}
	}

	if len(sites) == 0 {
		return res
	}
	all := make([]CallSiteTiming, 0, len(sites))
	for _, ag := range sites {
		if ag.calls == 0 {
			continue
		}
		all = append(all, CallSiteTiming{
			Display:     ag.display,
			Scope:       ag.scope,
			Calls:       ag.calls,
			TotalInclMs: float64(ag.inclNs) / 1e6,
			TotalSelfMs: float64(ag.selfNs) / 1e6,
			MaxInclMs:   float64(ag.maxInclNs) / 1e6,
			AvgSelfUs:   (float64(ag.selfNs) / float64(ag.calls)) / 1e3,
		})
	}

	bySelf := make([]CallSiteTiming, len(all))
	copy(bySelf, all)
	sort.Slice(bySelf, func(i, j int) bool { return bySelf[i].TotalSelfMs > bySelf[j].TotalSelfMs })
	if len(bySelf) > topN {
		bySelf = bySelf[:topN]
	}
	res.TopBySelf = bySelf

	byIncl := make([]CallSiteTiming, len(all))
	copy(byIncl, all)
	sort.Slice(byIncl, func(i, j int) bool { return byIncl[i].TotalInclMs > byIncl[j].TotalInclMs })
	if len(byIncl) > topN {
		byIncl = byIncl[:topN]
	}
	res.TopByIncl = byIncl

	return res
}
