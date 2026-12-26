package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/egraph"
	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
)

// LSP 3.17 protocol constants.
const (
	TextDocumentSyncKindFull = 1

	DiagnosticSeverityError       = 1
	DiagnosticSeverityWarning     = 2
	DiagnosticSeverityInformation = 3
	DiagnosticSeverityHint        = 4

	CodeActionKindQuickFix        = "quickfix"
	CodeActionKindRefactorRewrite = "refactor.rewrite"

	diagnosticSource = "nixperf"
)

// InitializeParams represents the subset of LSP initialize parameters we inspect.
type InitializeParams struct {
	ProcessID any    `json:"processId,omitempty"`
	RootURI   string `json:"rootUri,omitempty"`
}

// SaveOptions configures textDocument/didSave notifications.
type SaveOptions struct {
	IncludeText bool `json:"includeText,omitempty"`
}

// TextDocumentSyncOptions configures document synchronization.
type TextDocumentSyncOptions struct {
	OpenClose bool         `json:"openClose,omitempty"`
	Change    int          `json:"change,omitempty"`
	Save      *SaveOptions `json:"save,omitempty"`
}

// CodeActionOptions advertises supported code action kinds.
type CodeActionOptions struct {
	CodeActionKinds []string `json:"codeActionKinds,omitempty"`
}

// ServerCapabilities advertises the LSP 3.17 capabilities of nixperf.
type ServerCapabilities struct {
	PositionEncoding   string                  `json:"positionEncoding,omitempty"`
	TextDocumentSync   TextDocumentSyncOptions `json:"textDocumentSync"`
	HoverProvider      bool                    `json:"hoverProvider"`
	CodeActionProvider *CodeActionOptions      `json:"codeActionProvider,omitempty"`
}

// ServerInfo identifies the language server to the client.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// InitializeResult is returned in response to initialize.
type InitializeResult struct {
	Capabilities ServerCapabilities `json:"capabilities"`
	ServerInfo   *ServerInfo        `json:"serverInfo,omitempty"`
}

// TextDocumentIdentifier identifies a text document by URI.
type TextDocumentIdentifier struct {
	URI string `json:"uri"`
}

// VersionedTextDocumentIdentifier identifies a specific version of a text document.
type VersionedTextDocumentIdentifier struct {
	URI     string `json:"uri"`
	Version int    `json:"version"`
}

// TextDocumentItem represents an opened document's full state.
type TextDocumentItem struct {
	URI        string `json:"uri"`
	LanguageID string `json:"languageId"`
	Version    int    `json:"version"`
	Text       string `json:"text"`
}

// DidOpenTextDocumentParams carries textDocument/didOpen parameters.
type DidOpenTextDocumentParams struct {
	TextDocument TextDocumentItem `json:"textDocument"`
}

// TextDocumentContentChangeEvent describes a full or incremental change to a document.
type TextDocumentContentChangeEvent struct {
	Range *Range `json:"range,omitempty"`
	Text  string `json:"text"`
}

// DidChangeTextDocumentParams carries textDocument/didChange parameters.
type DidChangeTextDocumentParams struct {
	TextDocument   VersionedTextDocumentIdentifier  `json:"textDocument"`
	ContentChanges []TextDocumentContentChangeEvent `json:"contentChanges"`
}

// DidSaveTextDocumentParams carries textDocument/didSave parameters.
type DidSaveTextDocumentParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Text         *string                `json:"text,omitempty"`
}

// DidCloseTextDocumentParams carries textDocument/didClose parameters.
type DidCloseTextDocumentParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
}

// CodeDescription links a diagnostic code to its online documentation URL.
type CodeDescription struct {
	Href string `json:"href"`
}

// LSPDiagnostic represents an LSP 3.17 Diagnostic.
type LSPDiagnostic struct {
	Range           Range            `json:"range"`
	Severity        int              `json:"severity,omitempty"`
	Code            string           `json:"code,omitempty"`
	CodeDescription *CodeDescription `json:"codeDescription,omitempty"`
	Source          string           `json:"source,omitempty"`
	Message         string           `json:"message"`
}

// PublishDiagnosticsParams is sent via textDocument/publishDiagnostics notifications.
type PublishDiagnosticsParams struct {
	URI         string          `json:"uri"`
	Version     *int            `json:"version,omitempty"`
	Diagnostics []LSPDiagnostic `json:"diagnostics"`
}

// TextDocumentPositionParams identifies a cursor position inside a document.
type TextDocumentPositionParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Position     Position               `json:"position"`
}

// MarkupContent holds formatted documentation for hover responses.
type MarkupContent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// Hover is returned in response to textDocument/hover.
type Hover struct {
	Contents MarkupContent `json:"contents"`
	Range    *Range        `json:"range,omitempty"`
}

// CodeActionContext carries diagnostics and requested kinds for textDocument/codeAction.
type CodeActionContext struct {
	Diagnostics []LSPDiagnostic `json:"diagnostics"`
	Only        []string        `json:"only,omitempty"`
}

// CodeActionParams carries parameters for textDocument/codeAction.
type CodeActionParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Range        Range                  `json:"range"`
	Context      CodeActionContext      `json:"context"`
}

// TextEdit represents a textual replacement at a range in a document.
type TextEdit struct {
	Range   Range  `json:"range"`
	NewText string `json:"newText"`
}

// WorkspaceEdit describes edits across one or more documents.
type WorkspaceEdit struct {
	Changes map[string][]TextEdit `json:"changes,omitempty"`
}

// CodeAction represents an LSP 3.17 quickfix or refactoring action.
type CodeAction struct {
	Title       string          `json:"title"`
	Kind        string          `json:"kind,omitempty"`
	Diagnostics []LSPDiagnostic `json:"diagnostics,omitempty"`
	IsPreferred bool            `json:"isPreferred,omitempty"`
	Edit        *WorkspaceEdit  `json:"edit,omitempty"`
}

func (s *Server) handleInitialize(raw json.RawMessage) (*InitializeResult, *rpcError) {
	// Parameters are optional or may have arbitrary client fields; validate only if non-empty.
	if len(raw) > 0 {
		var p InitializeParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &rpcError{Code: errInvalidParams, Message: "invalid initialize params: " + err.Error()}
		}
	}
	return &InitializeResult{
		Capabilities: ServerCapabilities{
			PositionEncoding: "utf-16",
			TextDocumentSync: TextDocumentSyncOptions{
				OpenClose: true,
				Change:    TextDocumentSyncKindFull,
				Save:      &SaveOptions{IncludeText: true},
			},
			HoverProvider: true,
			CodeActionProvider: &CodeActionOptions{
				CodeActionKinds: []string{
					CodeActionKindQuickFix,
					CodeActionKindRefactorRewrite,
				},
			},
		},
		ServerInfo: &ServerInfo{
			Name:    "nixperf",
			Version: s.opts.Version,
		},
	}, nil
}

func (s *Server) analyzeAndStore(uri, langID string, version int, text string) *Document {
	path := URIToPath(uri)
	src := []byte(text)
	parsed := nixparse.ParseBytes(path, src)
	diags := lint.AnalyzeFile(parsed, s.opts.Lint)

	doc := &Document{
		URI:         uri,
		Path:        path,
		LanguageID:  langID,
		Version:     version,
		Text:        text,
		Src:         src,
		File:        parsed,
		Diagnostics: diags,
	}
	s.setDocument(doc)
	return doc
}

func (s *Server) publishDiagnostics(doc *Document) error {
	out := make([]LSPDiagnostic, 0, len(doc.Diagnostics))
	for _, d := range doc.Diagnostics {
		out = append(out, toLSPDiagnostic(doc, d))
	}
	ver := doc.Version
	return s.sendNotification("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI:         doc.URI,
		Version:     &ver,
		Diagnostics: out,
	})
}

func (s *Server) handleDidOpen(raw json.RawMessage) error {
	var p DidOpenTextDocumentParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	doc := s.analyzeAndStore(p.TextDocument.URI, p.TextDocument.LanguageID, p.TextDocument.Version, p.TextDocument.Text)
	return s.publishDiagnostics(doc)
}

func (s *Server) handleDidChange(raw json.RawMessage) error {
	var p DidChangeTextDocumentParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	existing, ok := s.getDocument(p.TextDocument.URI)
	text := ""
	langID := "nix"
	if ok {
		text = existing.Text
		langID = existing.LanguageID
	}

	for _, ch := range p.ContentChanges {
		if ch.Range == nil {
			text = ch.Text
			continue
		}
		src := []byte(text)
		lines := nixparse.NewLineIndex(src)
		sp := RangeToSpan(src, lines, *ch.Range)
		text = string(src[:sp.Start]) + ch.Text + string(src[sp.End:])
	}

	doc := s.analyzeAndStore(p.TextDocument.URI, langID, p.TextDocument.Version, text)
	return s.publishDiagnostics(doc)
}

func (s *Server) handleDidSave(raw json.RawMessage) error {
	var p DidSaveTextDocumentParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	existing, ok := s.getDocument(p.TextDocument.URI)
	var text, langID string
	var version int
	if ok {
		text = existing.Text
		langID = existing.LanguageID
		version = existing.Version
	} else {
		langID = "nix"
	}
	if p.Text != nil {
		text = *p.Text
	} else if !ok {
		return nil
	}

	doc := s.analyzeAndStore(p.TextDocument.URI, langID, version, text)
	return s.publishDiagnostics(doc)
}

func (s *Server) handleDidClose(raw json.RawMessage) error {
	var p DidCloseTextDocumentParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	s.deleteDocument(p.TextDocument.URI)
	return s.sendNotification("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI:         p.TextDocument.URI,
		Diagnostics: []LSPDiagnostic{},
	})
}

func (s *Server) handleHover(raw json.RawMessage) (*Hover, *rpcError) {
	var p TextDocumentPositionParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &rpcError{Code: errInvalidParams, Message: "invalid hover params: " + err.Error()}
	}
	doc, ok := s.getDocument(p.TextDocument.URI)
	if !ok || doc.File == nil || len(doc.Diagnostics) == 0 {
		return nil, nil
	}

	offset := PositionToOffset(doc.Src, doc.File.Lines, p.Position)

	var matched []lint.Diagnostic
	for _, d := range doc.Diagnostics {
		sp := diagnosticSpan(doc, d)
		if spanContainsOffset(sp, offset) {
			matched = append(matched, d)
		}
	}
	if len(matched) == 0 {
		return nil, nil
	}

	// Sort innermost (smallest span) first so the most specific diagnostic leads.
	sort.Slice(matched, func(i, j int) bool {
		si := diagnosticSpan(doc, matched[i])
		sj := diagnosticSpan(doc, matched[j])
		li := si.End - si.Start
		lj := sj.End - sj.Start
		if li != lj {
			return li < lj
		}
		return matched[i].RuleID < matched[j].RuleID
	})

	hoverRange := SpanToRange(doc.Src, doc.File.Lines, diagnosticSpan(doc, matched[0]))
	md := renderHoverMarkdown(doc, matched)
	return &Hover{
		Contents: MarkupContent{
			Kind:  "markdown",
			Value: md,
		},
		Range: &hoverRange,
	}, nil
}

func (s *Server) handleCodeAction(ctx context.Context, raw json.RawMessage) ([]CodeAction, *rpcError) {
	var p CodeActionParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &rpcError{Code: errInvalidParams, Message: "invalid codeAction params: " + err.Error()}
	}
	doc, ok := s.getDocument(p.TextDocument.URI)
	if !ok || doc.File == nil {
		return []CodeAction{}, nil
	}

	wantQuickFix := codeActionKindAllowed(p.Context.Only, CodeActionKindQuickFix)
	wantRewrite := codeActionKindAllowed(p.Context.Only, CodeActionKindRefactorRewrite)

	reqSpan := RangeToSpan(doc.Src, doc.File.Lines, p.Range)
	actions := make([]CodeAction, 0, 4)

	// 1. Deterministic quickfix actions for every safe auto-fixer intersecting the requested range.
	if wantQuickFix {
		for _, d := range doc.Diagnostics {
			if d.Fix == nil || !d.Fix.Safe || len(d.Fix.Edits) == 0 {
				continue
			}
			diagSpan := diagnosticSpan(doc, d)
			if !spansIntersect(diagSpan, reqSpan) {
				continue
			}

			edits := make([]TextEdit, 0, len(d.Fix.Edits))
			valid := true
			for _, ed := range d.Fix.Edits {
				if ed.Start < 0 || ed.End > len(doc.Src) || ed.Start > ed.End {
					valid = false
					break
				}
				edits = append(edits, TextEdit{
					Range:   SpanToRange(doc.Src, doc.File.Lines, nixparse.Span{Start: ed.Start, End: ed.End}),
					NewText: ed.Replacement,
				})
			}
			if !valid || len(edits) == 0 {
				continue
			}

			title := d.Fix.Title
			if title == "" {
				title = fmt.Sprintf("Apply safe fix for %s", d.RuleID)
			}
			if !strings.Contains(title, d.RuleID) {
				title = fmt.Sprintf("Fix %s: %s", d.RuleID, title)
			}

			actions = append(actions, CodeAction{
				Title:       title,
				Kind:        CodeActionKindQuickFix,
				Diagnostics: []LSPDiagnostic{toLSPDiagnostic(doc, d)},
				IsPreferred: true,
				Edit: &WorkspaceEdit{
					Changes: map[string][]TextEdit{
						doc.URI: edits,
					},
				},
			})
		}
	}

	// 2. E-Graph / superopt refactor.rewrite action on the AST node under cursor.
	if wantRewrite && doc.File.Root != nil && ctx.Err() == nil {
		if rewrites := s.findEGraphRewritesAt(doc, reqSpan); len(rewrites) > 0 {
			actions = append(actions, rewrites...)
		}
	}

	return actions, nil
}

func codeActionKindAllowed(only []string, kind string) bool {
	if len(only) == 0 {
		return true
	}
	for _, k := range only {
		if k == kind || strings.HasPrefix(kind, k+".") || strings.HasPrefix(k, kind+".") {
			return true
		}
	}
	return false
}

func toLSPDiagnostic(doc *Document, d lint.Diagnostic) LSPDiagnostic {
	docsURL := d.DocsURL
	if docsURL == "" && d.RuleID != "" {
		docsURL = lint.RuleDocURL(d.RuleID)
	}
	var codeDesc *CodeDescription
	if docsURL != "" {
		codeDesc = &CodeDescription{Href: docsURL}
	}
	return LSPDiagnostic{
		Range:           SpanToRange(doc.Src, doc.File.Lines, diagnosticSpan(doc, d)),
		Severity:        toLSPSeverity(d.Severity),
		Code:            d.RuleID,
		CodeDescription: codeDesc,
		Source:          diagnosticSource,
		Message:         d.Message,
	}
}

func toLSPSeverity(sev lint.Severity) int {
	switch sev {
	case lint.SeverityError:
		return DiagnosticSeverityError
	case lint.SeverityWarning:
		return DiagnosticSeverityWarning
	case lint.SeverityInfo:
		return DiagnosticSeverityInformation
	default:
		return DiagnosticSeverityInformation
	}
}

func diagnosticSpan(doc *Document, d lint.Diagnostic) nixparse.Span {
	if d.Span.End > d.Span.Start || d.Span.Start > 0 {
		return d.Span
	}
	if d.Line > 0 && doc.File != nil {
		start := LineColToPosition(doc.Src, doc.File.Lines, nixparse.Pos{Line: d.Line, Col: d.Col})
		endLine := d.EndLine
		endCol := d.EndCol
		if endLine < d.Line {
			endLine = d.Line
			endCol = d.Col
		}
		end := LineColToPosition(doc.Src, doc.File.Lines, nixparse.Pos{Line: endLine, Col: endCol + 1})
		return RangeToSpan(doc.Src, doc.File.Lines, Range{Start: start, End: end})
	}
	return d.Span
}

func renderHoverMarkdown(doc *Document, diags []lint.Diagnostic) string {
	var b strings.Builder
	for i, d := range diags {
		if i > 0 {
			b.WriteString("\n---\n\n")
		}
		meta, hasMeta := lint.LookupRule(d.RuleID)
		title := d.RuleName
		if hasMeta && meta.Title != "" {
			title = meta.Title
		}
		docsURL := d.DocsURL
		if docsURL == "" && hasMeta {
			docsURL = meta.DocsURL
		}
		if docsURL == "" && d.RuleID != "" {
			docsURL = lint.RuleDocURL(d.RuleID)
		}

		fmt.Fprintf(&b, "### `%s` (`%s`) — %s\n\n", d.RuleID, d.RuleName, title)
		if d.Message != "" {
			fmt.Fprintf(&b, "%s\n\n", d.Message)
		}
		if hasMeta && meta.Summary != "" && meta.Summary != d.Message {
			fmt.Fprintf(&b, "**Summary:** %s\n\n", meta.Summary)
		}

		// Empirical Nix vs iets evaluator impact.
		impact := d.Impact
		if impact == "" && hasMeta {
			impact = meta.Impact
		}
		b.WriteString("**Empirical Impact (Nix vs `iets`):**\n")
		if impact != "" {
			fmt.Fprintf(&b, "- **Observed cost:** %s\n", impact)
		}
		nixNote, ietsNote := empiricalEvaluatorNotes(d.Category)
		fmt.Fprintf(&b, "- **Nix (Boehm GC + C++ Env frames):** %s\n", nixNote)
		fmt.Fprintf(&b, "- **`iets` (bump-arena, no mid-eval GC):** %s\n", ietsNote)

		// If E-Graph can also quantify calibrated Nix vs iets cost for this span, include it.
		if dualNote := dualCostHoverNote(doc, diagnosticSpan(doc, d)); dualNote != "" {
			fmt.Fprintf(&b, "- **Calibrated E-Graph cost:** %s\n", dualNote)
		}
		b.WriteString("\n")

		fixGuide := d.Suggestion
		if fixGuide == "" && hasMeta {
			fixGuide = meta.FixGuide
		}
		if fixGuide != "" {
			fmt.Fprintf(&b, "**Fix:** %s\n\n", fixGuide)
		}

		if hasMeta && meta.BadExample != "" {
			fmt.Fprintf(&b, "**Bad:**\n```nix\n%s\n```\n\n", meta.BadExample)
		}
		if hasMeta && meta.GoodExample != "" {
			fmt.Fprintf(&b, "**Good:**\n```nix\n%s\n```\n\n", meta.GoodExample)
		}

		if docsURL != "" {
			fmt.Fprintf(&b, "[Documentation: %s (%s)](%s)\n", d.RuleID, d.RuleName, docsURL)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func empiricalEvaluatorNotes(category string) (nixNote, ietsNote string) {
	switch strings.ToLower(category) {
	case "complexity":
		return "Superlinear Value/list/attrset copying drives heavy Boehm GC churn (`list.bytes`, `nrOpUpdateValuesCopied`) and steep CPU growth.",
			"Bump-arena allocator has no mid-eval GC (`AllocScale = 1.8x`), so O(n^2) copies inflate peak RSS directly until evaluation exits."
	case "memory":
		return "Intermediate allocations and thunk chains increase Boehm GC mark/sweep cycles and heap working set.",
			"Without mid-eval garbage collection (`AllocScale = 1.8x`), every discarded intermediate list/attrset stays resident in the bump arena."
	case "evaluation":
		return "Extra pure-Nix lambda dispatches (`LambdaEnvCost = 85`) and intermediate collections multiply thunk forces and Env frames.",
			"Flatter closures lower per-lambda overhead (`LambdaEnvCost = 45`), but avoiding intermediate allocations (`AllocScale = 1.8x`) still cuts arena peak RSS sharply."
	case "nixpkgs":
		return "Redundant Nixpkgs fixpoint evaluations add 50–300 MiB RSS and hundreds of milliseconds of single-threaded thunk forcing.",
			"Each extra Nixpkgs fixpoint duplicates IR evaluation and bump-arena allocations across workers, dominating total RSS."
	case "io":
		return "Unfiltered store copies, root scans, or IFD stall the evaluator on disk hashing, stat syscalls, or synchronous builds.",
			"Triggers large `store-add` NAR copies and defeats incremental IR/eval caching across parallel workers."
	case "scope":
		return "Dynamic `with` lookups increase `nrLookups` and pin large attrsets (e.g. `pkgs`) inside closure Env frames.",
			"Extra dynamic lookup chains and wide environment captures increase IR compile and runtime lookup overhead."
	default:
		return "Increases C++ evaluator allocations, thunk forces, and Boehm GC pressure.",
			"Increases bump-arena allocation footprint (retained until end of eval) and runtime work."
	}
}

func dualCostHoverNote(doc *Document, sp nixparse.Span) string {
	if doc == nil || doc.File == nil || doc.File.Root == nil {
		return ""
	}
	if sp.End <= sp.Start || sp.End-sp.Start > 1024 {
		return ""
	}
	cands := collectEnclosingCandidates(doc.File.Root, sp)
	for _, c := range cands {
		if c.span != sp {
			continue
		}
		cfg := egraph.SaturateConfig{MaxIterations: 8, MaxNodes: 800}
		nixRes, err1 := egraph.OptimizeNixExprWithCostModel(c.expr, doc.Src, c.shadowed, cfg, egraph.CostModelForTarget(egraph.TargetNix), 1)
		ietsRes, err2 := egraph.OptimizeNixExprWithCostModel(c.expr, doc.Src, c.shadowed, cfg, egraph.CostModelForTarget(egraph.TargetIets), 1)
		if err1 == nil && err2 == nil && nixRes.Improved && ietsRes.Improved && nixRes.OriginalCost > 0 && ietsRes.OriginalCost > 0 {
			nixPct := 100.0 * (nixRes.OriginalCost - nixRes.BestCost) / nixRes.OriginalCost
			ietsPct := 100.0 * (ietsRes.OriginalCost - ietsRes.BestCost) / ietsRes.OriginalCost
			return fmt.Sprintf("Nix `%.0f -> %.0f` (-%.1f%%) | `iets` `%.0f -> %.0f` (-%.1f%%)",
				nixRes.OriginalCost, nixRes.BestCost, nixPct,
				ietsRes.OriginalCost, ietsRes.BestCost, ietsPct)
		}
		break
	}
	return ""
}

type astCandidate struct {
	expr     nixparse.Expr
	span     nixparse.Span
	shadowed map[string]bool
}

func (s *Server) findEGraphRewritesAt(doc *Document, reqSpan nixparse.Span) []CodeAction {
	trimmedSpan := trimSpanWhitespace(doc.Src, reqSpan)
	cands := collectEnclosingCandidates(doc.File.Root, trimmedSpan)
	if len(cands) == 0 {
		return nil
	}

	cfg := egraph.DefaultSaturateConfig()
	cfg.Target = s.opts.Target
	cm := egraph.CostModelForTarget(s.opts.Target)

	type rewriteHit struct {
		span        nixparse.Span
		replacement string
		origCost    float64
		bestCost    float64
		savedPct    float64
		rules       []egraph.AppliedRule
	}

	var hits []rewriteHit
	seenSpan := make(map[nixparse.Span]bool)

	// Evaluate up to 6 enclosing candidate AST nodes (ordered outermost-to-innermost).
	evaluated := 0
	for _, c := range cands {
		if evaluated >= 6 {
			break
		}
		if c.span.End <= c.span.Start || c.span.End-c.span.Start > 2048 {
			continue
		}
		if seenSpan[c.span] {
			continue
		}
		evaluated++

		res, err := egraph.OptimizeNixExprWithCostModel(c.expr, doc.Src, c.shadowed, cfg, cm, 1)
		if err != nil || !res.Improved || len(res.Stats.RulesFired) == 0 {
			continue
		}
		repl, ok := safeSpliceReplacement(doc.Path, doc.Src, c.span, res.Optimized)
		if !ok {
			continue
		}
		savedPct := 0.0
		if res.OriginalCost > 0 {
			savedPct = 100.0 * (res.OriginalCost - res.BestCost) / res.OriginalCost
		}
		seenSpan[c.span] = true
		hits = append(hits, rewriteHit{
			span:        c.span,
			replacement: repl,
			origCost:    res.OriginalCost,
			bestCost:    res.BestCost,
			savedPct:    savedPct,
			rules:       res.Stats.RulesFired,
		})
	}

	if len(hits) == 0 {
		return nil
	}

	// Prefer the highest cost drop first.
	sort.Slice(hits, func(i, j int) bool {
		di := hits[i].origCost - hits[i].bestCost
		dj := hits[j].origCost - hits[j].bestCost
		if di != dj {
			return di > dj
		}
		return (hits[i].span.End - hits[i].span.Start) > (hits[j].span.End - hits[j].span.Start)
	})

	// Return top rewrite (or up to 2 distinct non-identical span rewrites).
	if len(hits) > 2 {
		hits = hits[:2]
	}

	actions := make([]CodeAction, 0, len(hits))
	for _, h := range hits {
		deriv := formatRuleDerivation(h.rules)
		title := fmt.Sprintf("E-Graph rewrite: cost %.0f -> %.0f (-%.1f%%) [%s]",
			h.origCost, h.bestCost, h.savedPct, deriv)
		actions = append(actions, CodeAction{
			Title: title,
			Kind:  CodeActionKindRefactorRewrite,
			Edit: &WorkspaceEdit{
				Changes: map[string][]TextEdit{
					doc.URI: {
						{
							Range:   SpanToRange(doc.Src, doc.File.Lines, h.span),
							NewText: h.replacement,
						},
					},
				},
			},
		})
	}
	return actions
}

func formatRuleDerivation(rules []egraph.AppliedRule) string {
	if len(rules) == 0 {
		return "egraph"
	}
	names := make([]string, 0, len(rules))
	seen := make(map[string]bool, len(rules))
	for _, r := range rules {
		if r.Rule == "" || seen[r.Rule] {
			continue
		}
		seen[r.Rule] = true
		names = append(names, r.Rule)
	}
	if len(names) == 0 {
		return "egraph"
	}
	if len(names) > 4 {
		return strings.Join(names[:4], " -> ") + fmt.Sprintf(" (+%d more)", len(names)-4)
	}
	return strings.Join(names, " -> ")
}

// safeSpliceReplacement verifies that splicing replacement into src at sp produces valid Nix syntax,
// falling back to wrapping in parentheses if needed by surrounding operator/application precedence.
func safeSpliceReplacement(path string, src []byte, sp nixparse.Span, replacement string) (string, bool) {
	if sp.Start < 0 || sp.End > len(src) || sp.Start >= sp.End {
		return "", false
	}
	trySplice := func(cand string) bool {
		var buf strings.Builder
		buf.Grow(len(src) - (sp.End - sp.Start) + len(cand))
		buf.Write(src[:sp.Start])
		buf.WriteString(cand)
		buf.Write(src[sp.End:])
		parsed := nixparse.ParseBytes(path, []byte(buf.String()))
		return len(parsed.Errors) == 0 && parsed.Root != nil
	}

	if trySplice(replacement) {
		return replacement, true
	}
	wrapped := "(" + replacement + ")"
	if trySplice(wrapped) {
		return wrapped, true
	}
	return "", false
}

// trimSpanWhitespace trims leading/trailing ASCII whitespace and trailing semicolons
// from a non-empty selection span so selections around an expression still match its AST node.
func trimSpanWhitespace(src []byte, sp nixparse.Span) nixparse.Span {
	if sp.Start >= sp.End || sp.Start < 0 || sp.End > len(src) {
		return sp
	}
	s, e := sp.Start, sp.End
	for s < e && (src[s] == ' ' || src[s] == '\t' || src[s] == '\r' || src[s] == '\n') {
		s++
	}
	for e > s && (src[e-1] == ' ' || src[e-1] == '\t' || src[e-1] == '\r' || src[e-1] == '\n' || src[e-1] == ';') {
		e--
	}
	return nixparse.Span{Start: s, End: e}
}

// collectEnclosingCandidates collects plausible E-Graph candidate AST nodes enclosing reqSpan
// (outermost to innermost) along with accurate lexical shadowing maps.
func collectEnclosingCandidates(root nixparse.Expr, reqSpan nixparse.Span) []astCandidate {
	var out []astCandidate

	var walk func(e nixparse.Expr, shadowed map[string]bool, inCurriedFn bool)
	walk = func(e nixparse.Expr, shadowed map[string]bool, inCurriedFn bool) {
		if e == nil {
			return
		}
		if p, isParen := e.(*nixparse.ParenExpr); isParen {
			inCurriedFn = false
			e = nixparse.UnwrapParen(p)
		}
		sp := e.GetSpan()
		if !spansIntersect(sp, reqSpan) {
			return
		}

		if !(inCurriedFn && isAppExpr(e)) && spanContainsSpan(sp, reqSpan) && isEGraphCandidateNode(e) {
			out = append(out, astCandidate{
				expr:     e,
				span:     sp,
				shadowed: cloneShadow(shadowed),
			})
		}

		switch n := e.(type) {
		case *nixparse.LambdaExpr:
			next := cloneShadow(shadowed)
			if n.Param != "" {
				next[n.Param] = true
			}
			for _, fm := range n.Formals {
				if fm.Name != "lib" {
					next[fm.Name] = true
				}
				if fm.Default != nil {
					walk(fm.Default, next, false)
				}
			}
			walk(n.Body, next, false)
		case *nixparse.LetExpr:
			next := cloneShadow(shadowed)
			for _, b := range n.Bindings {
				switch nb := b.(type) {
				case *nixparse.AttrBinding:
					if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
						next[nb.Path[0].Static] = true
					}
				case *nixparse.InheritBinding:
					for _, seg := range nb.Attrs {
						if !seg.IsDynamic {
							next[seg.Static] = true
						}
					}
				}
			}
			for _, b := range n.Bindings {
				switch nb := b.(type) {
				case *nixparse.AttrBinding:
					for _, seg := range nb.Path {
						if seg.IsDynamic {
							walk(seg.Dynamic, next, false)
						}
					}
					walk(nb.Value, next, false)
				case *nixparse.InheritBinding:
					if nb.From != nil {
						walk(nb.From, next, false)
					}
				}
			}
			walk(n.Body, next, false)
		case *nixparse.AttrSetExpr:
			next := shadowed
			if n.Rec {
				next = cloneShadow(shadowed)
				for _, b := range n.Bindings {
					if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic {
						next[ab.Path[0].Static] = true
					}
				}
			}
			for _, b := range n.Bindings {
				switch nb := b.(type) {
				case *nixparse.AttrBinding:
					for _, seg := range nb.Path {
						if seg.IsDynamic {
							walk(seg.Dynamic, next, false)
						}
					}
					walk(nb.Value, next, false)
				case *nixparse.InheritBinding:
					if nb.From != nil {
						walk(nb.From, next, false)
					}
				}
			}
		case *nixparse.AppExpr:
			walk(n.Fn, shadowed, true)
			walk(n.Arg, shadowed, false)
		case *nixparse.BinaryExpr:
			walk(n.Left, shadowed, false)
			walk(n.Right, shadowed, false)
		case *nixparse.UnaryExpr:
			walk(n.Expr, shadowed, false)
		case *nixparse.IfExpr:
			walk(n.Cond, shadowed, false)
			walk(n.Then, shadowed, false)
			walk(n.Else, shadowed, false)
		case *nixparse.ListExpr:
			for _, el := range n.Elems {
				walk(el, shadowed, false)
			}
		case *nixparse.SelectExpr:
			walk(n.Target, shadowed, false)
			for _, seg := range n.Path {
				if seg.IsDynamic {
					walk(seg.Dynamic, shadowed, false)
				}
			}
			if n.Default != nil {
				walk(n.Default, shadowed, false)
			}
		case *nixparse.HasAttrExpr:
			walk(n.Target, shadowed, false)
			for _, seg := range n.Path {
				if seg.IsDynamic {
					walk(seg.Dynamic, shadowed, false)
				}
			}
		case *nixparse.WithExpr:
			walk(n.Namespace, shadowed, false)
			walk(n.Body, shadowed, false)
		case *nixparse.AssertExpr:
			walk(n.Cond, shadowed, false)
			walk(n.Body, shadowed, false)
		case *nixparse.StringExpr:
			for _, part := range n.Parts {
				if part.IsExpr {
					walk(part.Expr, shadowed, false)
				}
			}
		case *nixparse.PathExpr:
			for _, part := range n.Parts {
				if part.IsExpr {
					walk(part.Expr, shadowed, false)
				}
			}
		}
	}

	walk(root, map[string]bool{}, false)
	return out
}

func isAppExpr(e nixparse.Expr) bool {
	_, ok := e.(*nixparse.AppExpr)
	return ok
}

func isEGraphCandidateNode(e nixparse.Expr) bool {
	switch n := e.(type) {
	case *nixparse.AppExpr, *nixparse.BinaryExpr, *nixparse.UnaryExpr, *nixparse.IfExpr:
		return true
	case *nixparse.LetExpr:
		if len(n.Bindings) < 1 || len(n.Bindings) > 6 {
			return false
		}
		for _, b := range n.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
				return false
			}
		}
		body := nixparse.UnwrapParen(n.Body)
		switch body.(type) {
		case *nixparse.AppExpr, *nixparse.BinaryExpr, *nixparse.UnaryExpr, *nixparse.IfExpr:
			return !containsAttrSetOrWith(body)
		default:
			return false
		}
	default:
		return false
	}
}

func containsAttrSetOrWith(root nixparse.Expr) bool {
	found := false
	nixparse.Walk(root, func(e nixparse.Expr) bool {
		if found {
			return false
		}
		switch e.(type) {
		case *nixparse.AttrSetExpr, *nixparse.WithExpr:
			found = true
			return false
		}
		return true
	})
	return found
}

func cloneShadow(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m)+2)
	for k, v := range m {
		out[k] = v
	}
	return out
}
