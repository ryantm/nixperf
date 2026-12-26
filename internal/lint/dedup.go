package lint

type spanKey struct {
	file  string
	start int
	end   int
}

// diagBetter returns true if candidate strictly outranks incumbent when both
// diagnostics occupy the exact same (file, span.Start, span.End) AST span.
//
// Precedence order:
//  1. Higher Severity wins (Error > Warning > Info).
//     e.g., quadratic fold (PERF001/002/004/237) outranks lazy-foldl (PERF026);
//     complementary/adjacent optionalString fusion (PERF175/161) outranks generic
//     chained-string-plus (PERF105).
//  2. Auto-fixability wins at equal severity (Safe Fix > Unsafe Fix > Advisory).
//     e.g., PERF102/PERF135 (safe auto-fix) outranks advisory PERF005.
//  3. Lower RuleID (more direct / primary rule) wins deterministically at equal
//     severity and fixability.
//     e.g., direct PERF017 > taint PERF236; direct static PERF065 > generic PERF229;
//     local loop-invariant PERF021 > cross-file PERF079.
func diagBetter(candidate, incumbent Diagnostic) bool {
	if candidate.Severity != incumbent.Severity {
		return candidate.Severity > incumbent.Severity
	}
	candFixRank := fixRank(candidate.Fix)
	incFixRank := fixRank(incumbent.Fix)
	if candFixRank != incFixRank {
		return candFixRank > incFixRank
	}
	return candidate.RuleID < incumbent.RuleID
}

func fixRank(f *Fix) int {
	if f == nil || len(f.Edits) == 0 {
		return 0
	}
	if f.Safe {
		return 2
	}
	return 1
}

// deduplicateSameSpan removes lower-precedence diagnostics whenever two or more
// distinct rules fire on the exact same (File, Span.Start, Span.End).
// Multiple distinct messages from the exact same RuleID on a fallback span
// (e.g., PERF078 reporting two distinct transitive nixpkgs duplicates on one
// flake input) are preserved.
func deduplicateSameSpan(diags []Diagnostic) []Diagnostic {
	if len(diags) < 2 {
		return diags
	}
	bestBySpan := make(map[spanKey]Diagnostic, len(diags))
	for _, d := range diags {
		key := spanKey{file: d.File, start: d.Span.Start, end: d.Span.End}
		if cur, exists := bestBySpan[key]; !exists || (d.RuleID != cur.RuleID && diagBetter(d, cur)) {
			bestBySpan[key] = d
		}
	}

	type spanMsgKey struct {
		span   spanKey
		ruleID string
		msg    string
	}
	out := make([]Diagnostic, 0, len(diags))
	seen := make(map[spanMsgKey]bool, len(diags))
	for _, d := range diags {
		key := spanKey{file: d.File, start: d.Span.Start, end: d.Span.End}
		winner := bestBySpan[key]
		if d.RuleID != winner.RuleID {
			continue
		}
		// Deduplicate exact duplicate emissions of the same rule & message on the same span.
		mk := spanMsgKey{span: key, ruleID: d.RuleID, msg: d.Message}
		if seen[mk] {
			continue
		}
		seen[mk] = true
		out = append(out, d)
	}
	return out
}
