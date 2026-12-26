package profile

import (
	"encoding/json"
	"fmt"
	"strings"
)

// --- Speedscope 0.0.1 JSON schema ---

type speedscopeFile struct {
	Schema             string              `json:"$schema"`
	Version            string              `json:"version"`
	Name               string              `json:"name"`
	Exporter           string              `json:"exporter"`
	ActiveProfileIndex int                 `json:"activeProfileIndex"`
	Shared             speedscopeShared    `json:"shared"`
	Profiles           []speedscopeProfile `json:"profiles"`
}

type speedscopeShared struct {
	Frames []speedscopeFrame `json:"frames"`
}

type speedscopeFrame struct {
	Name string `json:"name"`
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
	Col  int    `json:"col,omitempty"`
}

type speedscopeProfile struct {
	Type       string  `json:"type"`
	Name       string  `json:"name"`
	Unit       string  `json:"unit"`
	StartValue int64   `json:"startValue"`
	EndValue   int64   `json:"endValue"`
	Samples    [][]int `json:"samples"`
	Weights    []int64 `json:"weights"`
}

// FormatSpeedscope renders ProfileResult as a valid Speedscope 0.0.1 JSON file
// (`https://www.speedscope.app/file-format-schema.json`) ready to drop into speedscope.app.
func FormatSpeedscope(r *ProfileResult) (string, error) {
	if r == nil {
		return "", fmt.Errorf("profile result is nil")
	}

	evalLabel := r.Evaluator
	if evalLabel == "" {
		evalLabel = "nix"
	}
	stacks := extractExportStacks(r.Flamegraph)

	frameIndex := make(map[string]int)
	frames := make([]speedscopeFrame, 0)
	internFrame := func(display string) int {
		if idx, ok := frameIndex[display]; ok {
			return idx
		}
		nf, ln, col, _ := parseDisplayParts(display)
		f := speedscopeFrame{Name: display}
		if nf != "" && nf != "<expr>" && !strings.HasPrefix(nf, "primop") {
			f.File = nf
		}
		if ln > 0 {
			f.Line = ln
		}
		if col > 0 {
			f.Col = col
		}
		idx := len(frames)
		frames = append(frames, f)
		frameIndex[display] = idx
		return idx
	}

	samples := make([][]int, 0, len(stacks))
	weights := make([]int64, 0, len(stacks))
	var totalWeight int64
	for _, st := range stacks {
		if len(st.Frames) == 0 || st.Samples <= 0 {
			continue
		}
		idxs := make([]int, len(st.Frames))
		for i, fr := range st.Frames {
			idxs[i] = internFrame(fr)
		}
		samples = append(samples, idxs)
		weights = append(weights, st.Samples)
		totalWeight += st.Samples
	}

	profName := fmt.Sprintf("%s evaluation", evalLabel)
	if r.Flamegraph != nil && r.Flamegraph.Frequency > 0 {
		profName = fmt.Sprintf("%s evaluation (%d Hz)", evalLabel, r.Flamegraph.Frequency)
	} else if r.Flamegraph != nil && r.Flamegraph.ResampledExact {
		profName = fmt.Sprintf("%s evaluation (exact)", evalLabel)
	}

	doc := speedscopeFile{
		Schema:             "https://www.speedscope.app/file-format-schema.json",
		Version:            "0.0.1",
		Name:               fmt.Sprintf("nixperf profile (%s)", evalLabel),
		Exporter:           "nixperf",
		ActiveProfileIndex: 0,
		Shared: speedscopeShared{
			Frames: frames,
		},
		Profiles: []speedscopeProfile{
			{
				Type:       "sampled",
				Name:       profName,
				Unit:       "none",
				StartValue: 0,
				EndValue:   totalWeight,
				Samples:    samples,
				Weights:    weights,
			},
		},
	}

	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}

// --- Firefox Profiler Processed Profile JSON schema ---

type ffProfile struct {
	Meta     ffMeta      `json:"meta"`
	Libs     []any       `json:"libs"`
	Pages    []any       `json:"pages"`
	Counters []ffCounter `json:"counters"`
	Threads  []ffThread  `json:"threads"`
}

type ffMeta struct {
	Interval                   float64      `json:"interval"`
	StartTime                  float64      `json:"startTime"`
	ProcessType                int          `json:"processType"`
	Product                    string       `json:"product"`
	Stackwalk                  int          `json:"stackwalk"`
	Version                    int          `json:"version"`
	PreprocessedProfileVersion int          `json:"preprocessedProfileVersion"`
	Symbolicated               bool         `json:"symbolicated"`
	Categories                 []ffCategory `json:"categories"`
	MarkerSchema               []any        `json:"markerSchema"`
}

type ffCategory struct {
	Name          string   `json:"name"`
	Color         string   `json:"color"`
	Subcategories []string `json:"subcategories"`
}

type ffCounter struct {
	Name            string           `json:"name"`
	Category        string           `json:"category"`
	Description     string           `json:"description"`
	PID             string           `json:"pid"`
	MainThreadIndex int              `json:"mainThreadIndex"`
	Samples         ffCounterSamples `json:"samples"`
}

type ffCounterSamples struct {
	Time   []float64 `json:"time"`
	Number []int64   `json:"number"`
	Count  []int64   `json:"count"`
	Length int       `json:"length"`
}

type ffThread struct {
	ProcessType         string          `json:"processType"`
	ProcessName         string          `json:"processName"`
	ProcessStartupTime  float64         `json:"processStartupTime"`
	ProcessShutdownTime *float64        `json:"processShutdownTime"`
	RegisterTime        float64         `json:"registerTime"`
	UnregisterTime      *float64        `json:"unregisterTime"`
	PausedRanges        []any           `json:"pausedRanges"`
	Name                string          `json:"name"`
	IsMainThread        bool            `json:"isMainThread"`
	PID                 string          `json:"pid"`
	TID                 int             `json:"tid"`
	Samples             ffSamplesTable  `json:"samples"`
	Markers             ffMarkersTable  `json:"markers"`
	StackTable          ffStackTable    `json:"stackTable"`
	FrameTable          ffFrameTable    `json:"frameTable"`
	FuncTable           ffFuncTable     `json:"funcTable"`
	ResourceTable       ffResourceTable `json:"resourceTable"`
	NativeSymbols       ffNativeSymbols `json:"nativeSymbols"`
	StringArray         []string        `json:"stringArray"`
}

type ffSamplesTable struct {
	Stack      []int     `json:"stack"`
	Time       []float64 `json:"time"`
	Weight     []int64   `json:"weight"`
	WeightType string    `json:"weightType"`
	Length     int       `json:"length"`
}

type ffMarkersTable struct {
	Data      []any     `json:"data"`
	Name      []int     `json:"name"`
	StartTime []float64 `json:"startTime"`
	EndTime   []float64 `json:"endTime"`
	Phase     []int     `json:"phase"`
	Category  []int     `json:"category"`
	Length    int       `json:"length"`
}

type ffStackTable struct {
	Frame       []int  `json:"frame"`
	Prefix      []*int `json:"prefix"`
	Category    []int  `json:"category"`
	Subcategory []int  `json:"subcategory"`
	Length      int    `json:"length"`
}

type ffFrameTable struct {
	Address        []int  `json:"address"`
	InlineDepth    []int  `json:"inlineDepth"`
	Category       []int  `json:"category"`
	Subcategory    []int  `json:"subcategory"`
	Func           []int  `json:"func"`
	NativeSymbol   []*int `json:"nativeSymbol"`
	InnerWindowID  []*int `json:"innerWindowID"`
	Implementation []*int `json:"implementation"`
	Line           []*int `json:"line"`
	Column         []*int `json:"column"`
	Length         int    `json:"length"`
}

type ffFuncTable struct {
	IsJS          []bool `json:"isJS"`
	RelevantForJS []bool `json:"relevantForJS"`
	Name          []int  `json:"name"`
	Resource      []int  `json:"resource"`
	FileName      []*int `json:"fileName"`
	LineNumber    []*int `json:"lineNumber"`
	ColumnNumber  []*int `json:"columnNumber"`
	Length        int    `json:"length"`
}

type ffResourceTable struct {
	Lib    []int  `json:"lib"`
	Name   []int  `json:"name"`
	Host   []*int `json:"host"`
	Type   []int  `json:"type"`
	Length int    `json:"length"`
}

type ffNativeSymbols struct {
	LibIndex     []int  `json:"libIndex"`
	Address      []int  `json:"address"`
	Name         []int  `json:"name"`
	FunctionSize []*int `json:"functionSize"`
	Length       int    `json:"length"`
}

// FormatFirefoxProfiler renders ProfileResult as a valid Firefox Profiler processed profile JSON
// ready to open directly in https://profiler.firefox.com/.
func FormatFirefoxProfiler(r *ProfileResult) (string, error) {
	if r == nil {
		return "", fmt.Errorf("profile result is nil")
	}

	evalLabel := r.Evaluator
	if evalLabel == "" {
		evalLabel = "nix"
	}

	intervalMs := 10.0
	if r.Flamegraph != nil && r.Flamegraph.Frequency > 0 {
		intervalMs = 1000.0 / float64(r.Flamegraph.Frequency)
	}

	categories := []ffCategory{
		{Name: "Other", Color: "grey", Subcategories: []string{"Other"}},
		{Name: "User Nix", Color: "orange", Subcategories: []string{"Other"}},
		{Name: "Nixpkgs / Store", Color: "blue", Subcategories: []string{"Other"}},
		{Name: "Expr", Color: "purple", Subcategories: []string{"Other"}},
		{Name: "PrimOp / Internal", Color: "grey", Subcategories: []string{"Other"}},
	}

	scopeToCat := func(sc string) int {
		switch sc {
		case "user":
			return 1
		case "store":
			return 2
		case "expr":
			return 3
		case "internal":
			return 4
		default:
			return 0
		}
	}

	// Build scope index from known flamegraph entries.
	scopeByDisplay := buildScopeIndex(r.Flamegraph)

	// String table
	strMap := make(map[string]int)
	strArray := make([]string, 0)
	internStr := func(s string) int {
		if idx, ok := strMap[s]; ok {
			return idx
		}
		idx := len(strArray)
		strArray = append(strArray, s)
		strMap[s] = idx
		return idx
	}

	// Func & Frame tables (1:1 per unique normalized display frame)
	funcTable := ffFuncTable{
		IsJS:          make([]bool, 0),
		RelevantForJS: make([]bool, 0),
		Name:          make([]int, 0),
		Resource:      make([]int, 0),
		FileName:      make([]*int, 0),
		LineNumber:    make([]*int, 0),
		ColumnNumber:  make([]*int, 0),
	}
	frameTable := ffFrameTable{
		Address:        make([]int, 0),
		InlineDepth:    make([]int, 0),
		Category:       make([]int, 0),
		Subcategory:    make([]int, 0),
		Func:           make([]int, 0),
		NativeSymbol:   make([]*int, 0),
		InnerWindowID:  make([]*int, 0),
		Implementation: make([]*int, 0),
		Line:           make([]*int, 0),
		Column:         make([]*int, 0),
	}

	frameIndex := make(map[string]int)
	frameCat := make([]int, 0)
	internFrame := func(display string) int {
		if idx, ok := frameIndex[display]; ok {
			return idx
		}
		nf, ln, col, _ := parseDisplayParts(display)
		sc := scopeByDisplay[display]
		if sc == "" {
			sc = inferFrameScope(display)
		}
		cat := scopeToCat(sc)

		nameIdx := internStr(display)
		var filePtr *int
		if nf != "" && nf != "<expr>" && !strings.HasPrefix(nf, "primop") {
			fi := internStr(nf)
			filePtr = &fi
		}
		var linePtr, colPtr *int
		if ln > 0 {
			l := ln
			linePtr = &l
		}
		if col > 0 {
			c := col
			colPtr = &c
		}

		funcIdx := funcTable.Length
		funcTable.IsJS = append(funcTable.IsJS, false)
		funcTable.RelevantForJS = append(funcTable.RelevantForJS, false)
		funcTable.Name = append(funcTable.Name, nameIdx)
		funcTable.Resource = append(funcTable.Resource, -1)
		funcTable.FileName = append(funcTable.FileName, filePtr)
		funcTable.LineNumber = append(funcTable.LineNumber, linePtr)
		funcTable.ColumnNumber = append(funcTable.ColumnNumber, colPtr)
		funcTable.Length++

		fIdx := frameTable.Length
		frameTable.Address = append(frameTable.Address, -1)
		frameTable.InlineDepth = append(frameTable.InlineDepth, 0)
		frameTable.Category = append(frameTable.Category, cat)
		frameTable.Subcategory = append(frameTable.Subcategory, 0)
		frameTable.Func = append(frameTable.Func, funcIdx)
		frameTable.NativeSymbol = append(frameTable.NativeSymbol, nil)
		frameTable.InnerWindowID = append(frameTable.InnerWindowID, nil)
		frameTable.Implementation = append(frameTable.Implementation, nil)
		frameTable.Line = append(frameTable.Line, linePtr)
		frameTable.Column = append(frameTable.Column, colPtr)
		frameTable.Length++

		frameIndex[display] = fIdx
		frameCat = append(frameCat, cat)
		return fIdx
	}

	// Prefix-compressed stack table
	stackTable := ffStackTable{
		Frame:       make([]int, 0),
		Prefix:      make([]*int, 0),
		Category:    make([]int, 0),
		Subcategory: make([]int, 0),
	}
	type stackKey struct {
		prefix int // -1 for nil
		frame  int
	}
	stackIndex := make(map[stackKey]int)
	internStack := func(prefixIdx int, fIdx int) int {
		key := stackKey{prefix: prefixIdx, frame: fIdx}
		if idx, ok := stackIndex[key]; ok {
			return idx
		}
		var pPtr *int
		if prefixIdx >= 0 {
			p := prefixIdx
			pPtr = &p
		}
		sIdx := stackTable.Length
		stackTable.Frame = append(stackTable.Frame, fIdx)
		stackTable.Prefix = append(stackTable.Prefix, pPtr)
		stackTable.Category = append(stackTable.Category, frameCat[fIdx])
		stackTable.Subcategory = append(stackTable.Subcategory, 0)
		stackTable.Length++
		stackIndex[key] = sIdx
		return sIdx
	}

	stacks := extractExportStacks(r.Flamegraph)
	samples := ffSamplesTable{
		Stack:      make([]int, 0, len(stacks)),
		Time:       make([]float64, 0, len(stacks)),
		Weight:     make([]int64, 0, len(stacks)),
		WeightType: "samples",
	}

	var totalWeight int64
	for _, st := range stacks {
		if len(st.Frames) > 0 && st.Samples > 0 {
			totalWeight += st.Samples
		}
	}

	wallMs := r.WallMs
	if wallMs <= 0 && totalWeight > 0 {
		wallMs = float64(totalWeight) * intervalMs
	}

	var cumWeight int64
	for _, st := range stacks {
		if len(st.Frames) == 0 || st.Samples <= 0 {
			continue
		}
		prefix := -1
		for _, fr := range st.Frames {
			fIdx := internFrame(fr)
			prefix = internStack(prefix, fIdx)
		}
		t := 0.0
		if totalWeight > 0 {
			t = wallMs * float64(cumWeight) / float64(totalWeight)
		}
		cumWeight += st.Samples
		samples.Stack = append(samples.Stack, prefix)
		samples.Time = append(samples.Time, t)
		samples.Weight = append(samples.Weight, st.Samples)
		samples.Length++
	}

	// Optional RSS memory counter from live /proc timeline
	counters := make([]ffCounter, 0)
	if len(r.MemoryTimeline) > 0 {
		cs := ffCounterSamples{
			Time:   make([]float64, 0, len(r.MemoryTimeline)),
			Number: make([]int64, 0, len(r.MemoryTimeline)),
			Count:  make([]int64, 0, len(r.MemoryTimeline)),
		}
		var prevRSS int64
		for _, pt := range r.MemoryTimeline {
			cs.Time = append(cs.Time, pt.ElapsedMs)
			cs.Number = append(cs.Number, 1)
			// Firefox Profiler Memory counter expects delta bytes per sample.
			cs.Count = append(cs.Count, pt.RSSBytes-prevRSS)
			prevRSS = pt.RSSBytes
			cs.Length++
		}
		counters = append(counters, ffCounter{
			Name:            "RSS",
			Category:        "Memory",
			Description:     "Resident Set Size sampled from /proc/<pid>/status",
			PID:             "0",
			MainThreadIndex: 0,
			Samples:         cs,
		})
	}

	shutdown := wallMs
	thread := ffThread{
		ProcessType:         "default",
		ProcessName:         evalLabel,
		ProcessStartupTime:  0,
		ProcessShutdownTime: &shutdown,
		RegisterTime:        0,
		UnregisterTime:      nil,
		PausedRanges:        make([]any, 0),
		Name:                fmt.Sprintf("Nix Evaluator (%s)", evalLabel),
		IsMainThread:        true,
		PID:                 "0",
		TID:                 0,
		Samples:             samples,
		Markers: ffMarkersTable{
			Data:      make([]any, 0),
			Name:      make([]int, 0),
			StartTime: make([]float64, 0),
			EndTime:   make([]float64, 0),
			Phase:     make([]int, 0),
			Category:  make([]int, 0),
		},
		StackTable: stackTable,
		FrameTable: frameTable,
		FuncTable:  funcTable,
		ResourceTable: ffResourceTable{
			Lib:  make([]int, 0),
			Name: make([]int, 0),
			Host: make([]*int, 0),
			Type: make([]int, 0),
		},
		NativeSymbols: ffNativeSymbols{
			LibIndex:     make([]int, 0),
			Address:      make([]int, 0),
			Name:         make([]int, 0),
			FunctionSize: make([]*int, 0),
		},
		StringArray: strArray,
	}

	doc := ffProfile{
		Meta: ffMeta{
			Interval:                   intervalMs,
			StartTime:                  0,
			ProcessType:                0,
			Product:                    "nixperf",
			Stackwalk:                  0,
			Version:                    29,
			PreprocessedProfileVersion: 48,
			Symbolicated:               true,
			Categories:                 categories,
			MarkerSchema:               make([]any, 0),
		},
		Libs:     make([]any, 0),
		Pages:    make([]any, 0),
		Counters: counters,
		Threads:  []ffThread{thread},
	}

	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}

// extractExportStacks returns full multi-frame stacks from FoldedStacks, falling back to
// TopCallPaths or TopInclusive when loading older JSON profiles without FoldedStacks.
func extractExportStacks(fg *FlamegraphSummary) []FoldedStackEntry {
	if fg == nil {
		return nil
	}
	if len(fg.FoldedStacks) > 0 {
		return fg.FoldedStacks
	}
	if len(fg.TopCallPaths) > 0 {
		out := make([]FoldedStackEntry, 0, len(fg.TopCallPaths))
		for _, cp := range fg.TopCallPaths {
			rawParts := strings.Split(cp.Path, " -> ")
			frs := make([]string, 0, len(rawParts))
			for _, p := range rawParts {
				p = strings.TrimSpace(strings.Split(p, " [x")[0])
				if p == "" || strings.HasPrefix(p, "...") {
					continue
				}
				frs = append(frs, p)
			}
			if len(frs) > 0 && cp.Samples > 0 {
				out = append(out, FoldedStackEntry{Frames: frs, Samples: cp.Samples})
			}
		}
		return out
	}
	if len(fg.TopInclusive) > 0 {
		out := make([]FoldedStackEntry, 0, len(fg.TopInclusive))
		for _, h := range fg.TopInclusive {
			if h.InclSamples > 0 {
				out = append(out, FoldedStackEntry{Frames: []string{h.Display}, Samples: h.InclSamples})
			}
		}
		return out
	}
	return nil
}

func buildScopeIndex(fg *FlamegraphSummary) map[string]string {
	idx := make(map[string]string)
	if fg == nil {
		return idx
	}
	for _, h := range fg.TopInclusive {
		idx[h.Display] = h.Scope
	}
	for _, h := range fg.UserHotspots {
		idx[h.Display] = h.Scope
	}
	for _, h := range fg.TopSelf {
		idx[h.Display] = h.Scope
	}
	for _, d := range fg.Dominators {
		idx[d.Display] = d.Scope
	}
	return idx
}
