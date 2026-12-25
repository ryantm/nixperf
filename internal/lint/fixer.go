package lint

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// ApplyFixes applies non-overlapping fixes from diagnostics onto src.
// If includeUnsafe is false, only fixes with Safe == true are applied.
// Returns the updated source, the number of applied fixes, and the number of skipped (overlapping) fixes.
func ApplyFixes(src []byte, diags []Diagnostic, includeUnsafe bool) ([]byte, int, int) {
	type candidate struct {
		edit TextEdit
	}
	var edits []TextEdit
	for _, d := range diags {
		if d.Fix == nil || len(d.Fix.Edits) == 0 {
			continue
		}
		if !d.Fix.Safe && !includeUnsafe {
			continue
		}
		edits = append(edits, d.Fix.Edits...)
	}
	if len(edits) == 0 {
		return src, 0, 0
	}

	// Sort ascending by Start, then descending by span size (outermost first).
	sort.Slice(edits, func(i, j int) bool {
		if edits[i].Start != edits[j].Start {
			return edits[i].Start < edits[j].Start
		}
		return (edits[i].End - edits[i].Start) > (edits[j].End - edits[j].Start)
	})

	// Filter non-overlapping edits.
	var accepted []TextEdit
	skipped := 0
	lastEnd := -1
	for _, ed := range edits {
		if ed.Start < 0 || ed.End > len(src) || ed.Start > ed.End {
			skipped++
			continue
		}
		if ed.Start < lastEnd {
			skipped++
			continue
		}
		accepted = append(accepted, ed)
		lastEnd = ed.End
	}
	if len(accepted) == 0 {
		return src, 0, skipped
	}

	var b strings.Builder
	b.Grow(len(src) + 64)
	cursor := 0
	for _, ed := range accepted {
		b.Write(src[cursor:ed.Start])
		b.WriteString(ed.Replacement)
		cursor = ed.End
	}
	b.Write(src[cursor:])
	return []byte(b.String()), len(accepted), skipped
}

// ApplyFixesConverge repeatedly applies non-overlapping fixes and re-analyzes
// the updated AST up to maxPasses (default 5) until a fixpoint is reached so
// nested fixes and cascading simplifications settle in a single invocation.
// Includes cycle detection to guarantee termination.
func ApplyFixesConverge(path string, src []byte, initialDiags []Diagnostic, opts Options, includeUnsafe bool, maxPasses int) ([]byte, []Diagnostic, int, int) {
	if maxPasses <= 0 {
		maxPasses = 5
	}
	curSrc := src
	curDiags := initialDiags
	totalApplied := 0
	lastSkipped := 0
	seen := map[string]bool{string(src): true}

	for pass := 0; pass < maxPasses && len(curDiags) > 0; pass++ {
		nextSrc, applied, skipped := ApplyFixes(curSrc, curDiags, includeUnsafe)
		lastSkipped = skipped
		if applied == 0 {
			break
		}
		key := string(nextSrc)
		if seen[key] {
			break
		}
		seen[key] = true
		curSrc = nextSrc
		totalApplied += applied

		reparsed := nixparse.ParseBytes(path, curSrc)
		curDiags = AnalyzeFile(reparsed, opts)
		if len(reparsed.Errors) > 0 {
			break
		}
	}
	return curSrc, curDiags, totalApplied, lastSkipped
}

// UnifiedDiff generates a concise unified diff between oldSrc and newSrc for path.
func UnifiedDiff(path string, oldSrc, newSrc []byte) string {
	oldLines := splitLines(string(oldSrc))
	newLines := splitLines(string(newSrc))
	if string(oldSrc) == string(newSrc) {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", path, path)

	// Simple line-level hunk diff using LCS on differing window.
	// Find common prefix and suffix for compact output.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}
	ctxStart := prefix - 3
	if ctxStart < 0 {
		ctxStart = 0
	}
	oldCtxEnd := oldEnd + 3
	if oldCtxEnd > len(oldLines) {
		oldCtxEnd = len(oldLines)
	}
	newCtxEnd := newEnd + 3
	if newCtxEnd > len(newLines) {
		newCtxEnd = len(newLines)
	}
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", ctxStart+1, oldCtxEnd-ctxStart, ctxStart+1, newCtxEnd-ctxStart)
	for i := ctxStart; i < prefix; i++ {
		b.WriteString(" " + oldLines[i] + "\n")
	}
	for i := prefix; i < oldEnd; i++ {
		b.WriteString("-" + oldLines[i] + "\n")
	}
	for i := prefix; i < newEnd; i++ {
		b.WriteString("+" + newLines[i] + "\n")
	}
	for i := oldEnd; i < oldCtxEnd; i++ {
		b.WriteString(" " + oldLines[i] + "\n")
	}
	return b.String()
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}
