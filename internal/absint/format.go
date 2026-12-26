package absint

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FormatLLM renders a token-efficient Markdown report of symbolic cost and strictness
// findings suitable for LLM agents and terminal inspection.
func FormatLLM(rep *Report) string {
	var b strings.Builder
	b.WriteString("# Nix Symbolic Cost & Strictness Analysis Report\n\n")
	if rep == nil {
		b.WriteString("No files analyzed.\n")
		return b.String()
	}

	fmt.Fprintf(&b, "- **Files scanned**: %d (%.1f KiB in %s)\n",
		rep.FilesScanned, float64(rep.BytesScanned)/1024.0, rep.Duration.Round(100_000))
	fmt.Fprintf(&b, "- **Findings**: %d\n", len(rep.Findings))
	if rep.ParseErrors > 0 {
		fmt.Fprintf(&b, "- **Parse errors**: %d\n", rep.ParseErrors)
	}
	b.WriteString("\n")

	if len(rep.Findings) == 0 {
		b.WriteString("No super-linear complexity or WHNF thunk tower hazards detected.\n")
		return b.String()
	}

	// Group findings by kind in descending severity order.
	kindOrder := []string{
		KindExponentialRecursion,
		KindCrossFileSuperlinear,
		KindQuadraticFold,
		KindRecursiveQuadratic,
		KindNestedLinearScan,
		KindThunkTower,
		KindNixOSUnconditionalEval,
		KindNixOSMkMergeLoop,
		KindNixOSSubmoduleFanout,
	}
	rendered := make(map[string]bool, len(kindOrder))
	renderGroup := func(kind string, group []Finding) {
		fmt.Fprintf(&b, "## `%s` (%d)\n\n", kind, len(group))
		for _, f := range group {
			fmt.Fprintf(&b, "### `%s` (%s) at `%s:%d:%d`\n",
				f.FunctionName, f.BigO, f.File, f.Line, f.Col)
			if f.Polynomial != "" {
				fmt.Fprintf(&b, "- **Cost polynomial**: `%s`\n", f.Polynomial)
			}
			if len(f.CallChain) > 0 {
				fmt.Fprintf(&b, "- **Call chain**: `%s`\n", strings.Join(f.CallChain, " -> "))
			}
			fmt.Fprintf(&b, "- **Analysis**: %s\n", f.Explanation)
			fmt.Fprintf(&b, "- **Suggestion**: %s\n\n", f.Suggestion)
		}
	}
	for _, kind := range kindOrder {
		rendered[kind] = true
		var group []Finding
		for _, f := range rep.Findings {
			if f.Kind == kind {
				group = append(group, f)
			}
		}
		if len(group) > 0 {
			renderGroup(kind, group)
		}
	}
	// Render any additional finding kinds not in kindOrder.
	var extraKinds []string
	extraSeen := make(map[string]bool)
	for _, f := range rep.Findings {
		if !rendered[f.Kind] && !extraSeen[f.Kind] {
			extraSeen[f.Kind] = true
			extraKinds = append(extraKinds, f.Kind)
		}
	}
	for _, kind := range extraKinds {
		var group []Finding
		for _, f := range rep.Findings {
			if f.Kind == kind {
				group = append(group, f)
			}
		}
		if len(group) > 0 {
			renderGroup(kind, group)
		}
	}
	return b.String()
}

// FormatJSON renders the symbolic cost report as indented JSON.
func FormatJSON(rep *Report) (string, error) {
	if rep == nil {
		rep = &Report{Findings: []Finding{}}
	}
	findings := rep.Findings
	if findings == nil {
		findings = []Finding{}
	}
	type jsonPayload struct {
		FilesScanned int              `json:"files_scanned"`
		BytesScanned int64            `json:"bytes_scanned"`
		ParseErrors  int              `json:"parse_errors"`
		DurationMs   float64          `json:"duration_ms"`
		Files        []FileCostReport `json:"files,omitempty"`
		Findings     []Finding        `json:"findings"`
	}
	p := jsonPayload{
		FilesScanned: rep.FilesScanned,
		BytesScanned: rep.BytesScanned,
		ParseErrors:  rep.ParseErrors,
		DurationMs:   float64(rep.Duration.Microseconds()) / 1000.0,
		Files:        rep.Files,
		Findings:     findings,
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data) + "\n", nil
}
