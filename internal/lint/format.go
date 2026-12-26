package lint

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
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

// ShouldUseColor resolves a color mode ("auto", "always", "never") alongside TTY status
// and the NO_COLOR environment variable (https://no-color.org/).
func ShouldUseColor(mode string, isTTY bool) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "always", "true", "yes", "1":
		return true
	case "never", "false", "no", "0":
		return false
	default: // "auto" or ""
		return isTTY
	}
}

// FormatRich renders Rust / Ruff / Miette-style multi-line source snippets with
// line-number gutters, exact token caret underlines, severity badges, rule slugs,
// docs URLs, and inline help/fix previews. Respects the NO_COLOR environment variable.
func FormatRich(res *RunResult, useColor bool) string {
	if res == nil {
		return ""
	}
	if os.Getenv("NO_COLOR") != "" {
		useColor = false
	}

	const (
		ansiReset      = "\x1b[0m"
		ansiBold       = "\x1b[1m"
		ansiDim        = "\x1b[2m"
		ansiBoldRed    = "\x1b[1;31m"
		ansiBoldYellow = "\x1b[1;33m"
		ansiBoldCyan   = "\x1b[1;36m"
		ansiBoldGreen  = "\x1b[1;32m"
		ansiBlue       = "\x1b[34m"
		ansiBoldBlue   = "\x1b[1;34m"
	)

	style := func(code, text string) string {
		if !useColor || code == "" || text == "" {
			return text
		}
		return code + text + ansiReset
	}

	sevColor := func(sev Severity) string {
		switch sev {
		case SeverityError:
			return ansiBoldRed
		case SeverityWarning:
			return ansiBoldYellow
		default:
			return ansiBoldCyan
		}
	}

	fileCache := make(map[string][]string)
	loadFileLines := func(path string) []string {
		if path == "" || strings.HasPrefix(path, "<") {
			return nil
		}
		if lines, ok := fileCache[path]; ok {
			return lines
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			fileCache[path] = nil
			return nil
		}
		s := strings.ReplaceAll(string(raw), "\r\n", "\n")
		lines := strings.Split(s, "\n")
		fileCache[path] = lines
		return lines
	}

	var b strings.Builder

	for idx, d := range res.Diagnostics {
		if idx > 0 {
			b.WriteByte('\n')
		}
		sc := sevColor(d.Severity)
		badge := fmt.Sprintf("%s[%s]", d.Severity.String(), d.RuleID)
		b.WriteString(style(sc, badge))
		if d.RuleName != "" {
			b.WriteByte(' ')
			b.WriteString(style(ansiDim, "("+d.RuleName+")"))
		}
		b.WriteString(": ")
		b.WriteString(style(ansiBold, d.Message))
		b.WriteByte('\n')

		startLine := d.Line
		if startLine <= 0 {
			startLine = 1
		}
		endLine := d.EndLine
		if endLine < startLine {
			endLine = startLine
		}
		startCol := d.Col
		if startCol <= 0 {
			startCol = 1
		}

		srcLines := loadFileLines(d.File)
		maxLineNum := endLine
		if len(srcLines) > 0 && endLine < len(srcLines) {
			maxLineNum = endLine + 1
		}
		gutterWidth := len(strconv.Itoa(maxLineNum))
		if gutterWidth < 2 {
			gutterWidth = 2
		}
		emptyGutter := strings.Repeat(" ", gutterWidth)
		pipe := style(ansiBlue, "|")

		// Location header:  --> file.nix:12:15
		fmt.Fprintf(&b, "%s%s %s:%d:%d\n",
			emptyGutter,
			style(ansiBoldBlue, "-->"),
			d.File, d.Line, d.Col,
		)

		// Source snippet & carets
		if len(srcLines) > 0 && startLine <= len(srcLines) {
			if endLine > len(srcLines) {
				endLine = len(srcLines)
			}
			fmt.Fprintf(&b, "%s %s\n", emptyGutter, pipe)

			// Optional 1-line leading context
			if startLine > 1 {
				ctxLine := startLine - 1
				fmt.Fprintf(&b, "%s %s %s\n",
					style(ansiBlue, fmt.Sprintf("%*d", gutterWidth, ctxLine)),
					pipe,
					expandTabs(srcLines[ctxLine-1]),
				)
			}

			spanLines := endLine - startLine + 1
			for ln := startLine; ln <= endLine; ln++ {
				// Elide very tall multi-line spans in the middle.
				if spanLines > 6 && ln == startLine+3 {
					fmt.Fprintf(&b, "%s %s %s\n",
						style(ansiBlue, fmt.Sprintf("%*s", gutterWidth, "...")),
						pipe,
						style(ansiDim, fmt.Sprintf("... (%d lines omitted) ...", spanLines-5)),
					)
					ln = endLine - 2
					continue
				}

				rawLine := srcLines[ln-1]
				dispLine := expandTabs(rawLine)
				fmt.Fprintf(&b, "%s %s %s\n",
					style(ansiBlue, fmt.Sprintf("%*d", gutterWidth, ln)),
					pipe,
					dispLine,
				)

				// Compute caret start & length (1-based column positions in expanded line).
				var cStart, cEnd int
				switch {
				case startLine == endLine:
					cStart = expandedCol(rawLine, startCol)
					if d.EndCol >= startCol {
						cEnd = expandedCol(rawLine, d.EndCol)
					} else {
						cEnd = len([]rune(dispLine))
					}
				case ln == startLine:
					cStart = expandedCol(rawLine, startCol)
					cEnd = len([]rune(dispLine))
				case ln == endLine:
					cStart = firstNonSpaceCol(dispLine)
					if d.EndCol > 0 {
						cEnd = expandedCol(rawLine, d.EndCol)
					} else {
						cEnd = len([]rune(dispLine))
					}
				default:
					cStart = firstNonSpaceCol(dispLine)
					cEnd = len([]rune(dispLine))
				}
				if cStart < 1 {
					cStart = 1
				}
				caretLen := cEnd - cStart + 1
				if caretLen < 1 {
					caretLen = 1
				}
				carets := strings.Repeat("^", caretLen)
				fmt.Fprintf(&b, "%s %s %s%s\n",
					emptyGutter,
					pipe,
					strings.Repeat(" ", cStart-1),
					style(sc, carets),
				)
			}

			// Optional 1-line trailing context
			if endLine < len(srcLines) && srcLines[endLine] != "" {
				ctxLine := endLine + 1
				fmt.Fprintf(&b, "%s %s %s\n",
					style(ansiBlue, fmt.Sprintf("%*d", gutterWidth, ctxLine)),
					pipe,
					expandTabs(srcLines[ctxLine-1]),
				)
			}
			fmt.Fprintf(&b, "%s %s\n", emptyGutter, pipe)
		} else if d.Snippet != "" {
			// Fallback when file isn't readable on disk (e.g. <stdin> or synthetic diagnostic).
			disp := expandTabs(d.Snippet)
			fmt.Fprintf(&b, "%s %s\n", emptyGutter, pipe)
			fmt.Fprintf(&b, "%s %s %s\n",
				style(ansiBlue, fmt.Sprintf("%*d", gutterWidth, startLine)),
				pipe,
				disp,
			)
			cStart := firstNonSpaceCol(disp)
			caretLen := len([]rune(strings.TrimSpace(disp)))
			if startLine == endLine && d.Col > 0 && d.EndCol >= d.Col {
				// Use exact column span if it fits within the snippet.
				if d.EndCol <= len([]rune(disp))+1 {
					cStart = d.Col
					caretLen = d.EndCol - d.Col + 1
				}
			}
			if caretLen < 1 {
				caretLen = 1
			}
			fmt.Fprintf(&b, "%s %s %s%s\n",
				emptyGutter,
				pipe,
				strings.Repeat(" ", cStart-1),
				style(sc, strings.Repeat("^", caretLen)),
			)
			fmt.Fprintf(&b, "%s %s\n", emptyGutter, pipe)
		}

		// Inline help / fix preview / docs URL
		if d.Suggestion != "" {
			fmt.Fprintf(&b, "%s %s %s %s\n",
				emptyGutter,
				style(ansiBlue, "="),
				style(ansiBoldGreen, "help:"),
				d.Suggestion,
			)
		}
		if d.Fix != nil {
			tag := "[autofix]"
			if !d.Fix.Safe {
				tag = "[fix-unsafe]"
			}
			preview := formatFixPreview(d.Fix)
			fixDesc := tag
			if d.Fix.Title != "" {
				fixDesc += " " + d.Fix.Title
			}
			if preview != "" {
				fixDesc += " -> `" + preview + "`"
			}
			fmt.Fprintf(&b, "%s %s %s %s\n",
				emptyGutter,
				style(ansiBlue, "="),
				style(ansiBoldCyan, "fix:"),
				fixDesc,
			)
		}
		docsURL := d.DocsURL
		if docsURL == "" && d.RuleID != "" {
			docsURL = RuleDocURL(d.RuleID)
		}
		if docsURL != "" {
			fmt.Fprintf(&b, "%s %s %s %s\n",
				emptyGutter,
				style(ansiBlue, "="),
				style(ansiDim, "docs:"),
				docsURL,
			)
		}
	}

	for _, diff := range res.Diffs {
		b.WriteString("\n")
		b.WriteString(diff)
	}

	errs, warns, infos, fixable := countSummary(res.Diagnostics)
	if len(res.Diagnostics) > 0 {
		b.WriteByte('\n')
	}
	summary := fmt.Sprintf("Checked %d files (%.1f KiB) in %s: ",
		res.FilesScanned, float64(res.BytesScanned)/1024.0, res.Duration.Round(100_000))
	b.WriteString(summary)
	b.WriteString(style(ansiBoldRed, fmt.Sprintf("%d error(s)", errs)))
	b.WriteString(", ")
	b.WriteString(style(ansiBoldYellow, fmt.Sprintf("%d warning(s)", warns)))
	b.WriteString(", ")
	b.WriteString(style(ansiBoldCyan, fmt.Sprintf("%d info(s)", infos)))
	if fixable > 0 {
		fmt.Fprintf(&b, " (%d auto-fixable with --fix)", fixable)
	}
	if res.AppliedFixes > 0 {
		fmt.Fprintf(&b, " [%d fix(es) applied]", res.AppliedFixes)
	}
	b.WriteByte('\n')
	return b.String()
}

func expandTabs(s string) string {
	return strings.ReplaceAll(s, "\t", "    ")
}

// expandedCol converts a 1-based rune/byte column in rawLine to a 1-based column
// after expanding each '\t' to 4 spaces.
func expandedCol(rawLine string, col int) int {
	if col <= 1 {
		return 1
	}
	out := 1
	idx := 1
	for _, r := range rawLine {
		if idx >= col {
			break
		}
		if r == '\t' {
			out += 4
		} else {
			out++
		}
		idx++
	}
	return out
}

func firstNonSpaceCol(s string) int {
	col := 1
	for _, r := range s {
		if r != ' ' && r != '\t' {
			return col
		}
		col++
	}
	return 1
}

func formatFixPreview(f *Fix) string {
	if f == nil || len(f.Edits) == 0 {
		return ""
	}
	parts := make([]string, 0, len(f.Edits))
	for _, e := range f.Edits {
		rep := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(e.Replacement, "\r\n", " "), "\n", " "))
		if rep == "" {
			rep = "<delete>"
		}
		parts = append(parts, rep)
	}
	joined := strings.Join(parts, " ; ")
	if len(joined) > 96 {
		joined = joined[:93] + "..."
	}
	return joined
}
