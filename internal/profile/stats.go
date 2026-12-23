package profile

import (
	"encoding/json"
	"fmt"
	"sort"
)

// NixStats matches Nix's NIX_SHOW_STATS_PATH JSON schema.
type NixStats struct {
	CPUTime                float64         `json:"cpuTime"`
	Time                   NixTimeStats    `json:"time"`
	GC                     NixGCStats      `json:"gc"`
	Values                 NixAllocBucket  `json:"values"`
	Envs                   NixAllocBucket  `json:"envs"`
	Sets                   NixAllocBucket  `json:"sets"`
	List                   NixListStats    `json:"list"`
	Symbols                NixAllocBucket  `json:"symbols"`
	NrExprs                int64           `json:"nrExprs"`
	NrThunks               int64           `json:"nrThunks"`
	NrAvoided              int64           `json:"nrAvoided"`
	NrLookups              int64           `json:"nrLookups"`
	NrFunctionCalls        int64           `json:"nrFunctionCalls"`
	NrPrimOpCalls          int64           `json:"nrPrimOpCalls"`
	NrOpUpdates            int64           `json:"nrOpUpdates"`
	NrOpUpdateValuesCopied int64           `json:"nrOpUpdateValuesCopied"`
	NrFibersSpawned        int64           `json:"nrFibersSpawned"`
	MaxLiveFibers          int64           `json:"maxLiveFibers"`
	NrThunksAwaited        int64           `json:"nrThunksAwaited"`
	WaitingTime            float64         `json:"waitingTime"`
	Functions              []NixFuncStat   `json:"functions"`
	Attributes             []NixAttrStat   `json:"attributes"`
	PrimOps                map[string]int64 `json:"primops"`
}

type NixTimeStats struct {
	CPU        float64 `json:"cpu"`
	GC         float64 `json:"gc"`
	GCFraction float64 `json:"gcFraction"`
}

type NixGCStats struct {
	Cycles     int64 `json:"cycles"`
	HeapSize   int64 `json:"heapSize"`
	TotalBytes int64 `json:"totalBytes"`
}

type NixAllocBucket struct {
	Number   int64 `json:"number"`
	Elements int64 `json:"elements"`
	Bytes    int64 `json:"bytes"`
}

type NixListStats struct {
	Elements int64 `json:"elements"`
	Concats  int64 `json:"concats"`
	Bytes    int64 `json:"bytes"`
}

type NixFuncStat struct {
	File   string  `json:"file"`
	Line   int     `json:"line"`
	Column int     `json:"column"`
	Name   *string `json:"name"`
	Count  int64   `json:"count"`
}

type NixAttrStat struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Count  int64  `json:"count"`
}

// DerivedStats summarizes key ratios and top counts from NixStats.
type DerivedStats struct {
	EvalCPUMs             float64          `json:"eval_cpu_ms"`
	GCTimeMs              float64          `json:"gc_time_ms"`
	GCFraction            float64          `json:"gc_fraction"`
	GCTotalBytes          int64            `json:"gc_total_bytes"`
	GCCycles              int64            `json:"gc_cycles"`
	StructuredBytesTotal  int64            `json:"structured_bytes_total"`
	OpUpdateCopyRatio     float64          `json:"op_update_copy_ratio"`
	AvgListConcatElements float64          `json:"avg_list_concat_elements"`
	TopFunctions          []HotFunctionCall `json:"top_functions"`
	TopPrimOps            []PrimOpCount    `json:"top_primops"`
	TopAttributes         []HotAttrLookup  `json:"top_attributes,omitempty"`
}

type HotFunctionCall struct {
	Display string `json:"display"`
	Scope   string `json:"scope"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
	Name    string `json:"name"`
	Count   int64  `json:"count"`
}

type PrimOpCount struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

type HotAttrLookup struct {
	Display string `json:"display"`
	Scope   string `json:"scope"`
	Count   int64  `json:"count"`
}

func ParseNixStats(raw []byte) (*NixStats, error) {
	var s NixStats
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func ComputeDerivedStats(s *NixStats, workDir string, topN int) DerivedStats {
	if s == nil {
		return DerivedStats{}
	}
	if topN <= 0 {
		topN = 15
	}
	cpuSec := s.Time.CPU
	if cpuSec == 0 && s.CPUTime > 0 {
		cpuSec = s.CPUTime
	}
	d := DerivedStats{
		EvalCPUMs:            cpuSec * 1000.0,
		GCTimeMs:             s.Time.GC * 1000.0,
		GCFraction:           s.Time.GCFraction,
		GCTotalBytes:         s.GC.TotalBytes,
		GCCycles:             s.GC.Cycles,
		StructuredBytesTotal: s.Values.Bytes + s.Envs.Bytes + s.Sets.Bytes + s.List.Bytes + s.Symbols.Bytes,
	}
	if s.NrOpUpdates > 0 {
		d.OpUpdateCopyRatio = float64(s.NrOpUpdateValuesCopied) / float64(s.NrOpUpdates)
	}
	if s.List.Concats > 0 {
		d.AvgListConcatElements = float64(s.List.Elements) / float64(s.List.Concats)
	}

	// Top functions by call count
	fns := make([]NixFuncStat, len(s.Functions))
	copy(fns, s.Functions)
	sort.Slice(fns, func(i, j int) bool {
		if fns[i].Count != fns[j].Count {
			return fns[i].Count > fns[j].Count
		}
		return fns[i].File < fns[j].File
	})
	limit := min(topN, len(fns))
	for _, fn := range fns[:limit] {
		name := "<anon>"
		if fn.Name != nil && *fn.Name != "" {
			name = *fn.Name
		}
		normFile, scope := normalizeFilePath(fn.File, workDir)
		disp := name
		if normFile != "" {
			disp = fmt.Sprintf("%s:%d:%d (%s)", normFile, fn.Line, fn.Column, name)
		} else if fn.Line > 0 {
			disp = fmt.Sprintf("<expr>:%d:%d (%s)", fn.Line, fn.Column, name)
		}
		d.TopFunctions = append(d.TopFunctions, HotFunctionCall{
			Display: disp,
			Scope:   scope,
			File:    fn.File,
			Line:    fn.Line,
			Column:  fn.Column,
			Name:    name,
			Count:   fn.Count,
		})
	}

	// Top primops
	primops := make([]PrimOpCount, 0, len(s.PrimOps))
	for k, v := range s.PrimOps {
		primops = append(primops, PrimOpCount{Name: k, Count: v})
	}
	sort.Slice(primops, func(i, j int) bool {
		if primops[i].Count != primops[j].Count {
			return primops[i].Count > primops[j].Count
		}
		return primops[i].Name < primops[j].Name
	})
	if len(primops) > topN {
		primops = primops[:topN]
	}
	d.TopPrimOps = primops

	// Top attributes
	attrs := make([]NixAttrStat, len(s.Attributes))
	copy(attrs, s.Attributes)
	sort.Slice(attrs, func(i, j int) bool {
		return attrs[i].Count > attrs[j].Count
	})
	attrLimit := min(10, len(attrs))
	for _, at := range attrs[:attrLimit] {
		normFile, scope := normalizeFilePath(at.File, workDir)
		d.TopAttributes = append(d.TopAttributes, HotAttrLookup{
			Display: fmt.Sprintf("%s:%d:%d", normFile, at.Line, at.Column),
			Scope:   scope,
			Count:   at.Count,
		})
	}

	return d
}
