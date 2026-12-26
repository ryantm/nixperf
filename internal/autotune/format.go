package autotune

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FormatLLM renders a structured Markdown dossier with candidate tournament results,
// strict differential parity proof, before/after metric table, and unified diff.
func FormatLLM(rep *Report) string {
	var b strings.Builder
	b.WriteString("# nixperf Autonomous Speculative Optimizer (Autotune) Report\n\n")

	status := "NO VERIFIED IMPROVEMENT"
	if rep.Winner != nil {
		if rep.Applied {
			status = fmt.Sprintf("IMPROVED & APPLIED (`%s`)", rep.Winner.Name)
		} else {
			status = fmt.Sprintf("IMPROVED (`%s`, not written)", rep.Winner.Name)
		}
	}

	fmt.Fprintf(&b, "- **Status**: **%s**\n", status)
	fmt.Fprintf(&b, "- **Target file**: `%s` | **Eval target**: `%s`\n", rep.TargetFile, rep.EvalTarget)
	fmt.Fprintf(&b, "- **Evaluator**: `%s` | **Cost model target**: `%s` | **Duration**: %.1f ms\n",
		rep.Evaluator, rep.CostTarget, rep.DurationMs)
	if rep.Baseline != nil {
		fmt.Fprintf(&b, "- **Baseline `StdoutHash`**: `%s` (exit code `%d`)\n",
			rep.Baseline.StdoutHash, rep.Baseline.ExitCode)
	}
	b.WriteString("\n")

	// Candidate tournament overview
	if len(rep.Candidates) == 0 {
		b.WriteString("No candidate optimization patches were generated for this file.\n")
		return b.String()
	}

	b.WriteString("## Candidate Patch Tournament\n\n")
	b.WriteString("| Candidate | Strategy | Parity | Alloc Delta | Calls Delta | Thunks Delta | Wall Delta | Status |\n")
	b.WriteString("| --- | --- | --- | ---: | ---: | ---: | ---: | --- |\n")
	for _, c := range rep.Candidates {
		parityStr := "PASS"
		allocStr := fmt.Sprintf("%+.1f%%", c.AllocDeltaPct)
		callsStr := fmt.Sprintf("%+.1f%%", c.CallsDeltaPct)
		thunksStr := fmt.Sprintf("%+.1f%%", c.ThunksDeltaPct)
		wallStr := fmt.Sprintf("%+.1f%%", c.WallDeltaPct)
		if !c.ParityPassed {
			parityStr = "FAIL"
			allocStr, callsStr, thunksStr, wallStr = "-", "-", "-", "-"
		}
		fmt.Fprintf(&b, "| `%s` | `%s` | **%s** | %s | %s | %s | %s | `%s` |\n",
			c.Name, c.Strategy, parityStr, allocStr, callsStr, thunksStr, wallStr, c.Status)
	}
	b.WriteString("\n")

	// Rejected candidates detail
	var rejected []CandidateResult
	for _, c := range rep.Candidates {
		if !c.ParityPassed {
			rejected = append(rejected, c)
		}
	}
	if len(rejected) > 0 {
		b.WriteString("## Rejected Candidates (Differential Parity Oracle)\n\n")
		for _, c := range rejected {
			fmt.Fprintf(&b, "- **`%s`** (`%s`): **REJECTED** — %s\n", c.Name, c.Strategy, c.RejectedReason)
		}
		b.WriteString("\n")
	}

	// Winning candidate details: parity proof, before/after table, unified diff
	if rep.Winner != nil {
		w := rep.Winner
		fmt.Fprintf(&b, "## Winning Candidate: `%s` (`%s`)\n\n", w.Name, w.Strategy)
		if w.Description != "" {
			fmt.Fprintf(&b, "- **Summary**: %s\n", w.Description)
		}
		if len(w.Rules) > 0 {
			fmt.Fprintf(&b, "- **Rules applied**: `%s`\n", strings.Join(w.Rules, "`, `"))
		}
		b.WriteString("\n")

		// Parity proof block
		b.WriteString("### Differential Parity Proof\n\n")
		fmt.Fprintf(&b, "- **Evaluator**: `%s` | **Exit Code**: `%d` (baseline `%d`)\n",
			rep.Evaluator, w.ExitCode, rep.Baseline.ExitCode)
		fmt.Fprintf(&b, "- **Baseline `StdoutHash`**:  `%s`\n", w.BaselineHash)
		fmt.Fprintf(&b, "- **Candidate `StdoutHash`**: `%s` (**EXACT MATCH**)\n", w.CandidateHash)
		if w.Profile != nil && w.Profile.StdoutPreview != "" {
			fmt.Fprintf(&b, "- **Verified Output Preview**: `%s`\n", w.Profile.StdoutPreview)
		}
		b.WriteString("\n")

		// Before / After comparison table
		if w.Comparison != nil && len(w.Comparison.Metrics) > 0 {
			b.WriteString("### Before / After Performance Table\n\n")
			b.WriteString("| Metric | Baseline | Candidate | Delta | Change |\n")
			b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
			for _, m := range w.Comparison.Metrics {
				fmtVal := func(v float64) string {
					if m.Unit == "count" {
						return fmt.Sprintf("%.0f", v)
					}
					return fmt.Sprintf("%.2f %s", v, m.Unit)
				}
				sign := ""
				if m.Delta > 0 {
					sign = "+"
				}
				tag := ""
				if m.DeltaPct <= -5.0 {
					tag = " (better)"
				} else if m.DeltaPct >= 5.0 {
					tag = " (worse)"
				}
				fmt.Fprintf(&b, "| %s | %s | %s | %s%s | %s%.1f%%%s |\n",
					m.Name, fmtVal(m.Before), fmtVal(m.After), sign, fmtVal(m.Delta), sign, m.DeltaPct, tag)
			}
			b.WriteString("\n")

			if len(w.Comparison.ResolvedAnomalies) > 0 {
				b.WriteString("### Resolved Runtime Anomalies\n\n")
				for _, a := range w.Comparison.ResolvedAnomalies {
					fmt.Fprintf(&b, "- %s\n", a)
				}
				b.WriteString("\n")
			}
		}

		// Unified Diff
		if w.Diff != "" {
			b.WriteString("### Unified Diff\n\n```diff\n")
			b.WriteString(w.Diff)
			if !strings.HasSuffix(w.Diff, "\n") {
				b.WriteString("\n")
			}
			b.WriteString("```\n")
		}
	}

	return b.String()
}

// FormatJSON renders Report as indented JSON.
func FormatJSON(rep *Report) (string, error) {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}
