package lint

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FormatText formats lint results for human / CLI terminals.
func FormatText(res *RunResult) string {
	var b strings.Builder
	for _, d := range res.Diagnostics {
		fixTag := ""
		if d.Fix != nil {
			if d.Fix.Safe {
				fixTag = " [autofix]"
			} else {
				fixTag = " [fix-unsafe]"
			}
		}
		fmt.Fprintf(&b, "%s:%d:%d: %s [%s/%s]%s %s\n",
			d.File, d.Line, d.Col, d.Severity, d.RuleID, d.RuleName, fixTag, d.Message)
		if d.Snippet != "" {
			fmt.Fprintf(&b, "    | %s\n", d.Snippet)
		}
		if d.Suggestion != "" {
			fmt.Fprintf(&b, "    = suggestion: %s\n", d.Suggestion)
		}
		docsURL := d.DocsURL
		if docsURL == "" && d.RuleID != "" {
			docsURL = RuleDocURL(d.RuleID)
		}
		if docsURL != "" {
			fmt.Fprintf(&b, "    = docs: %s\n", docsURL)
		}
	}
	for _, diff := range res.Diffs {
		b.WriteString("\n")
		b.WriteString(diff)
	}
	errs, warns, infos, fixable := countSummary(res.Diagnostics)
	fmt.Fprintf(&b, "\nChecked %d files (%.1f KiB) in %s: %d error(s), %d warning(s), %d info(s)",
		res.FilesScanned, float64(res.BytesScanned)/1024.0, res.Duration.Round(100_000), errs, warns, infos)
	if fixable > 0 {
		fmt.Fprintf(&b, " (%d auto-fixable with --fix)", fixable)
	}
	if res.AppliedFixes > 0 {
		fmt.Fprintf(&b, " [%d fix(es) applied]", res.AppliedFixes)
	}
	b.WriteString("\n")
	return b.String()
}

// FormatLLM formats lint results into a crisp, token-efficient Markdown report tailored for LLMs.
func FormatLLM(res *RunResult) string {
	var b strings.Builder
	errs, warns, infos, fixable := countSummary(res.Diagnostics)
	fmt.Fprintf(&b, "# Nix Performance Lint Report\n\n")
	fmt.Fprintf(&b, "- **Files scanned**: %d (%.1f KiB in %s)\n",
		res.FilesScanned, float64(res.BytesScanned)/1024.0, res.Duration.Round(100_000))
	fmt.Fprintf(&b, "- **Findings**: %d errors, %d warnings, %d info (%d deterministically auto-fixable)\n\n",
		errs, warns, infos, fixable)

	if len(res.Diagnostics) == 0 {
		b.WriteString("No pathological Nix patterns detected.\n")
		return b.String()
	}

	// Group by severity (errors first, then warnings, then info)
	for _, sev := range []Severity{SeverityError, SeverityWarning, SeverityInfo} {
		var group []Diagnostic
		for _, d := range res.Diagnostics {
			if d.Severity == sev {
				group = append(group, d)
			}
		}
		if len(group) == 0 {
			continue
		}
		fmt.Fprintf(&b, "## %s (%d)\n\n", strings.ToUpper(sev.String()), len(group))
		for _, d := range group {
			docsURL := d.DocsURL
			if docsURL == "" {
				docsURL = RuleDocURL(d.RuleID)
			}
			fmt.Fprintf(&b, "### [`%s`](%s) (%s) at `%s:%d:%d`\n", d.RuleID, docsURL, d.RuleName, d.File, d.Line, d.Col)
			fmt.Fprintf(&b, "- **Issue**: %s\n", d.Message)
			fmt.Fprintf(&b, "- **Eval impact**: %s\n", d.Impact)
			if d.Snippet != "" {
				fmt.Fprintf(&b, "- **Code**: `%s`\n", d.Snippet)
			}
			fmt.Fprintf(&b, "- **Fix**: %s", d.Suggestion)
			if d.Fix != nil && d.Fix.Safe {
				b.WriteString(" *(deterministic auto-fix available via `nixperf lint --fix`)*")
			}
			b.WriteString("\n\n")
		}
	}
	return b.String()
}

// FormatJSON formats lint results as pretty JSON.
func FormatJSON(res *RunResult) (string, error) {
	type payload struct {
		FilesScanned int          `json:"files_scanned"`
		BytesScanned int64        `json:"bytes_scanned"`
		DurationMs   float64      `json:"duration_ms"`
		ParseErrors  int          `json:"parse_errors"`
		AppliedFixes int          `json:"applied_fixes"`
		Diagnostics  []Diagnostic `json:"diagnostics"`
	}
	diags := res.Diagnostics
	if diags == nil {
		diags = []Diagnostic{}
	}
	p := payload{
		FilesScanned: res.FilesScanned,
		BytesScanned: res.BytesScanned,
		DurationMs:   float64(res.Duration.Microseconds()) / 1000.0,
		ParseErrors:  res.ParseErrors,
		AppliedFixes: res.AppliedFixes,
		Diagnostics:  diags,
	}
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}

// FormatGitHub outputs GitHub Actions workflow annotation commands.
func FormatGitHub(res *RunResult) string {
	var b strings.Builder
	for _, d := range res.Diagnostics {
		lvl := "notice"
		switch d.Severity {
		case SeverityError:
			lvl = "error"
		case SeverityWarning:
			lvl = "warning"
		}
		docsURL := d.DocsURL
		if docsURL == "" {
			docsURL = RuleDocURL(d.RuleID)
		}
		msg := strings.ReplaceAll(d.Message+" — "+d.Suggestion+" (docs: "+docsURL+")", "\n", " ")
		fmt.Fprintf(&b, "::%s file=%s,line=%d,col=%d,endLine=%d,endColumn=%d,title=%s (%s)::%s\n",
			lvl, d.File, d.Line, d.Col, d.EndLine, d.EndCol, d.RuleID, d.RuleName, msg)
	}
	return b.String()
}

// FormatSARIF outputs SARIF 2.1.0 JSON for GitHub Code Scanning / CI integrations.
func FormatSARIF(res *RunResult) (string, error) {
	type sarifMsg struct {
		Text string `json:"text"`
	}
	type sarifRule struct {
		ID               string   `json:"id"`
		Name             string   `json:"name"`
		ShortDescription sarifMsg `json:"shortDescription"`
		FullDescription  sarifMsg `json:"fullDescription"`
		Help             sarifMsg `json:"help"`
		HelpURI          string   `json:"helpUri,omitempty"`
	}
	type sarifRegion struct {
		StartLine   int `json:"startLine"`
		StartColumn int `json:"startColumn"`
		EndLine     int `json:"endLine"`
		EndColumn   int `json:"endColumn"`
	}
	type sarifArtifactLoc struct {
		URI string `json:"uri"`
	}
	type sarifPhysLoc struct {
		ArtifactLocation sarifArtifactLoc `json:"artifactLocation"`
		Region           sarifRegion      `json:"region"`
	}
	type sarifLoc struct {
		PhysicalLocation sarifPhysLoc `json:"physicalLocation"`
	}
	type sarifResult struct {
		RuleID    string     `json:"ruleId"`
		Level     string     `json:"level"`
		Message   sarifMsg   `json:"message"`
		Locations []sarifLoc `json:"locations"`
	}
	type sarifDriver struct {
		Name           string      `json:"name"`
		InformationURI string      `json:"informationUri,omitempty"`
		Rules          []sarifRule `json:"rules"`
	}
	type sarifTool struct {
		Driver sarifDriver `json:"driver"`
	}
	type sarifRun struct {
		Tool    sarifTool     `json:"tool"`
		Results []sarifResult `json:"results"`
	}
	type sarifLog struct {
		Version string     `json:"version"`
		Schema  string     `json:"$schema"`
		Runs    []sarifRun `json:"runs"`
	}

	var rules []sarifRule
	for _, r := range Catalog() {
		rules = append(rules, sarifRule{
			ID:               r.ID,
			Name:             r.Name,
			ShortDescription: sarifMsg{Text: r.Title},
			FullDescription:  sarifMsg{Text: r.Summary + " " + r.Impact},
			Help:             sarifMsg{Text: r.FixGuide},
			HelpURI:          r.DocsURL,
		})
	}
	results := make([]sarifResult, 0, len(res.Diagnostics))
	for _, d := range res.Diagnostics {
		lvl := "note"
		if d.Severity == SeverityError {
			lvl = "error"
		} else if d.Severity == SeverityWarning {
			lvl = "warning"
		}
		results = append(results, sarifResult{
			RuleID:  d.RuleID,
			Level:   lvl,
			Message: sarifMsg{Text: d.Message + " " + d.Suggestion},
			Locations: []sarifLoc{{
				PhysicalLocation: sarifPhysLoc{
					ArtifactLocation: sarifArtifactLoc{URI: d.File},
					Region: sarifRegion{
						StartLine:   d.Line,
						StartColumn: d.Col,
						EndLine:     d.EndLine,
						EndColumn:   d.EndCol,
					},
				},
			}},
		})
	}

	doc := sarifLog{
		Version: "2.1.0",
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Runs: []sarifRun{{
			Tool: sarifTool{
				Driver: sarifDriver{
					Name:           "nixperf",
					InformationURI: DocsBaseURL + "/",
					Rules:          rules,
				},
			},
			Results: results,
		}},
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}

func countSummary(diags []Diagnostic) (errs, warns, infos, fixable int) {
	for _, d := range diags {
		switch d.Severity {
		case SeverityError:
			errs++
		case SeverityWarning:
			warns++
		case SeverityInfo:
			infos++
		}
		if d.Fix != nil && d.Fix.Safe {
			fixable++
		}
	}
	return
}
