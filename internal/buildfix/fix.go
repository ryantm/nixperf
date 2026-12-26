package buildfix

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
	"github.com/ryantm/nixperf/internal/report"
)

const (
	FixEnableParallelBuilding = "enable_parallel_building"
	FixEnableParallelChecking = "enable_parallel_checking"
	FixStdenvNoCC             = "stdenv_nocc"
	FixCleanSource            = "clean_source"
	FixPreferLocalBuild       = "prefer_local_build"
	FixAllowSubstitutes       = "allow_substitutes"
	FixDontConfigure          = "dont_configure"
	FixDontBuild              = "dont_build"
	FixAddNinja               = "add_ninja"
)

// SupportedFixKinds returns all supported deterministic AST FixKind identifiers.
func SupportedFixKinds() []string {
	return []string{
		FixAddNinja,
		FixAllowSubstitutes,
		FixCleanSource,
		FixDontBuild,
		FixDontConfigure,
		FixEnableParallelBuilding,
		FixEnableParallelChecking,
		FixPreferLocalBuild,
		FixStdenvNoCC,
	}
}

// TextEdit represents a byte-range replacement [Start, End) in a single source file.
type TextEdit struct {
	Start       int    `json:"start"`
	End         int    `json:"end"`
	Replacement string `json:"replacement"`
	FixKind     string `json:"fix_kind"`
	RuleID      string `json:"rule_id"`
	Description string `json:"description"`
}

// PlannedFix describes the planning outcome for one TracedFinding.
type PlannedFix struct {
	RuleID      string     `json:"rule_id"`
	FixKind     string     `json:"fix_kind"`
	DrvName     string     `json:"drv_name"`
	Scope       string     `json:"scope"`
	File        string     `json:"file,omitempty"`
	Line        int        `json:"line,omitempty"`
	Description string     `json:"description,omitempty"`
	Edits       []TextEdit `json:"edits,omitempty"`
	Skipped     bool       `json:"skipped,omitempty"`
	SkipReason  string     `json:"skip_reason,omitempty"`
}

// FilePatch holds the merged, parse-verified, idempotence-checked patch for one file.
type FilePatch struct {
	File        string     `json:"file"`
	Scope       string     `json:"scope"`
	BeforeBytes []byte     `json:"-"`
	AfterBytes  []byte     `json:"-"`
	Diff        string     `json:"diff"`
	Edits       []TextEdit `json:"edits"`
	FixKinds    []string   `json:"fix_kinds"`
	Applied     bool       `json:"applied"`
	ParseOK     bool       `json:"parse_ok"`
	Idempotent  bool       `json:"idempotent"`
}

// FixPlan holds all planned fixes, skipped findings, and merged per-file patches.
type FixPlan struct {
	TotalTraced  int          `json:"total_traced"`
	PlannedCount int          `json:"planned_count"`
	SkippedCount int          `json:"skipped_count"`
	FileCount    int          `json:"file_count"`
	Fixes        []PlannedFix `json:"fixes"`
	Patches      []FilePatch  `json:"patches"`
}

// FixResult holds the outcome of ApplyFixes(plan, apply).
type FixResult struct {
	Applied       bool        `json:"applied"`
	FilesModified int         `json:"files_modified"`
	EditsApplied  int         `json:"edits_applied"`
	SkippedCount  int         `json:"skipped_count"`
	Patches       []FilePatch `json:"patches"`
}

// PlanFixes generates deterministic, capture-safe, comment-preserving AST edits
// for all eligible user/overlay TracedFindings, verifies round-trip `nixparse.ParseBytes`
// with 0 errors, enforces strict pass-2 idempotence, and renders unified diffs.
func PlanFixes(traced []TracedFinding) (*FixPlan, error) {
	plan := &FixPlan{
		TotalTraced: len(traced),
		Fixes:       make([]PlannedFix, 0, len(traced)),
	}

	type fileBucket struct {
		file      string
		scope     string
		before    []byte
		edits     []TextEdit
		fixKinds  map[string]bool
		tracedSub []TracedFinding
	}
	buckets := make(map[string]*fileBucket)
	seenSiteFix := make(map[string]bool)

	for _, tf := range traced {
		pf := PlannedFix{
			RuleID:  tf.Finding.RuleID,
			FixKind: tf.Finding.FixKind,
			DrvName: tf.Finding.DrvName,
			Scope:   tf.Scope,
			File:    tf.File,
			Line:    tf.Line,
		}

		// Strict scope safety gate: NEVER edit upstream or /nix/store files.
		if tf.Scope != ScopeUser && tf.Scope != ScopeOverlay {
			pf.Skipped = true
			pf.SkipReason = "upstream derivation is immutable (outside workspace)"
			plan.SkippedCount++
			plan.Fixes = append(plan.Fixes, pf)
			continue
		}
		if tf.File == "" || isNixStorePath(tf.File) {
			pf.Skipped = true
			pf.SkipReason = "refusing to edit empty or /nix/store path"
			plan.SkippedCount++
			plan.Fixes = append(plan.Fixes, pf)
			continue
		}
		if tf.Finding.FixKind == "" {
			pf.Skipped = true
			pf.SkipReason = "finding is advisory (no fix_kind)"
			plan.SkippedCount++
			plan.Fixes = append(plan.Fixes, pf)
			continue
		}
		if tf.Site == nil || tf.Site.ParsedFile == nil {
			pf.Skipped = true
			pf.SkipReason = "no parsed AST site available for finding"
			plan.SkippedCount++
			plan.Fixes = append(plan.Fixes, pf)
			continue
		}

		// Deduplicate identical (file, callSpan, fixKind).
		dedupKey := fmt.Sprintf("%s:%d:%d:%s", tf.File, tf.Site.CallSpan.Start, tf.Site.CallSpan.End, tf.Finding.FixKind)
		if seenSiteFix[dedupKey] {
			pf.Skipped = true
			pf.SkipReason = "duplicate fix already planned for this derivation site"
			plan.SkippedCount++
			plan.Fixes = append(plan.Fixes, pf)
			continue
		}
		seenSiteFix[dedupKey] = true

		edits, desc, skipReason := planSiteFix(tf)
		if skipReason != "" || len(edits) == 0 {
			pf.Skipped = true
			if skipReason == "" {
				skipReason = "no edits required"
			}
			pf.SkipReason = skipReason
			plan.SkippedCount++
			plan.Fixes = append(plan.Fixes, pf)
			continue
		}

		pf.Description = desc
		pf.Edits = edits
		plan.PlannedCount++
		plan.Fixes = append(plan.Fixes, pf)

		b := buckets[tf.File]
		if b == nil {
			b = &fileBucket{
				file:     tf.File,
				scope:    tf.Scope,
				before:   tf.Site.ParsedFile.Src,
				fixKinds: make(map[string]bool),
			}
			buckets[tf.File] = b
		}
		if tf.Scope == ScopeOverlay && b.scope == "" {
			b.scope = ScopeOverlay
		}
		b.edits = append(b.edits, edits...)
		b.fixKinds[tf.Finding.FixKind] = true
		b.tracedSub = append(b.tracedSub, tf)
	}

	// Deterministic file ordering.
	filePaths := make([]string, 0, len(buckets))
	for fp := range buckets {
		filePaths = append(filePaths, fp)
	}
	sort.Strings(filePaths)

	for _, fp := range filePaths {
		b := buckets[fp]
		merged, after, err := mergeAndApplyEdits(b.before, b.edits)
		if err != nil {
			return nil, fmt.Errorf("apply planned edits to %s: %w", fp, err)
		}
		if len(merged) == 0 || string(after) == string(b.before) {
			continue
		}

		// Round-trip syntax verification with nixparse.ParseBytes.
		reparsed := nixparse.ParseBytes(fp, after)
		parseOK := len(reparsed.Errors) == 0

		// Strict pass-2 idempotence check: re-indexing afterBytes and re-planning
		// the same findings must produce 0 edits.
		idempotent := false
		if parseOK {
			idempotent = checkPass2Idempotent(fp, after, b.tracedSub)
		}

		if !parseOK || !idempotent {
			// Refuse to emit a patch that fails syntax or idempotence verification.
			reason := "round-trip nixparse syntax check failed"
			if parseOK && !idempotent {
				reason = "pass-2 idempotence check failed"
			}
			for i := range plan.Fixes {
				if plan.Fixes[i].File == fp && !plan.Fixes[i].Skipped {
					plan.Fixes[i].Skipped = true
					plan.Fixes[i].SkipReason = reason
					plan.Fixes[i].Edits = nil
					plan.PlannedCount--
					plan.SkippedCount++
				}
			}
			continue
		}

		kinds := make([]string, 0, len(b.fixKinds))
		for k := range b.fixKinds {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)

		patch := FilePatch{
			File:        fp,
			Scope:       b.scope,
			BeforeBytes: append([]byte(nil), b.before...),
			AfterBytes:  after,
			Diff:        lint.UnifiedDiff(fp, b.before, after),
			Edits:       merged,
			FixKinds:    kinds,
			ParseOK:     parseOK,
			Idempotent:  idempotent,
		}
		plan.Patches = append(plan.Patches, patch)
	}

	plan.FileCount = len(plan.Patches)
	return plan, nil
}

func checkPass2Idempotent(filePath string, afterBytes []byte, prevTraced []TracedFinding) bool {
	sites, parseErrs := IndexFile(filePath, afterBytes)
	if len(parseErrs) > 0 {
		return false
	}
	for _, tf := range prevTraced {
		rematched := rematchSiteAfterRewrite(sites, tf)
		if rematched == nil {
			continue
		}
		nextTF := tf
		nextTF.Site = rematched
		edits, _, skipReason := planSiteFix(nextTF)
		if skipReason == "" && len(edits) > 0 {
			return false
		}
	}
	return true
}

func rematchSiteAfterRewrite(sites []*IndexedDrvSite, prev TracedFinding) *IndexedDrvSite {
	if len(sites) == 0 {
		return nil
	}
	if len(sites) == 1 {
		return sites[0]
	}
	var best *IndexedDrvSite
	bestScore := -1_000_000
	for _, s := range sites {
		score := 0
		if prev.Site != nil {
			if s.Pname != "" && s.Pname == prev.Site.Pname {
				score += 100
			}
			if s.Name != "" && s.Name == prev.Site.Name {
				score += 100
			}
			if s.EnclosingAttr != "" && s.EnclosingAttr == prev.Site.EnclosingAttr {
				score += 60
			}
			dist := s.Line - prev.Site.Line
			if dist < 0 {
				dist = -dist
			}
			score -= dist
		}
		if best == nil || score > bestScore {
			best = s
			bestScore = score
		}
	}
	return best
}

// ApplyFixes applies (when apply == true) or dry-runs (when apply == false) a FixPlan.
// It enforces strict safety gates and refuses to write upstream or `/nix/store` files.
func ApplyFixes(plan *FixPlan, apply bool) (*FixResult, error) {
	if plan == nil {
		return &FixResult{Applied: apply}, nil
	}
	res := &FixResult{
		Applied:      apply,
		SkippedCount: plan.SkippedCount,
		Patches:      make([]FilePatch, 0, len(plan.Patches)),
	}
	for _, p := range plan.Patches {
		if p.Scope != ScopeUser && p.Scope != ScopeOverlay {
			return nil, fmt.Errorf("refusing to apply patch to non-user scope %q: %s", p.Scope, p.File)
		}
		if isNixStorePath(p.File) {
			return nil, fmt.Errorf("refusing to apply patch to /nix/store path: %s", p.File)
		}
		if !p.ParseOK || !p.Idempotent {
			res.SkippedCount++
			continue
		}
		outPatch := p
		if apply {
			perm := os.FileMode(0o644)
			if st, err := os.Stat(p.File); err == nil {
				perm = st.Mode().Perm()
			}
			if err := os.WriteFile(p.File, p.AfterBytes, perm); err != nil {
				return nil, fmt.Errorf("write patched file %s: %w", p.File, err)
			}
			outPatch.Applied = true
			res.FilesModified++
		}
		res.EditsApplied += len(outPatch.Edits)
		res.Patches = append(res.Patches, outPatch)
	}
	return res, nil
}

// planSiteFix generates deterministic TextEdits for a single TracedFinding.
func planSiteFix(tf TracedFinding) ([]TextEdit, string, string) {
	site := tf.Site
	file := site.ParsedFile
	kind := tf.Finding.FixKind
	ruleID := tf.Finding.RuleID

	switch kind {
	case FixEnableParallelBuilding:
		return planInsertBoolAttr(site, file, "enableParallelBuilding", "true", kind, ruleID)

	case FixEnableParallelChecking:
		return planInsertBoolAttr(site, file, "enableParallelChecking", "true", kind, ruleID)

	case FixDontConfigure:
		return planInsertBoolAttr(site, file, "dontConfigure", "true", kind, ruleID)

	case FixDontBuild:
		return planInsertBoolAttr(site, file, "dontBuild", "true", kind, ruleID)

	case FixPreferLocalBuild:
		// writeShellScript/writeShellScriptBin take (name, text) with no attrset, and
		// writeShellApplication only forwards derivation attrs via `derivationArgs`:
		// a top-level preferLocalBuild would be rejected or silently ignored.
		switch site.BuilderBase {
		case "writeShellScript", "writeShellScriptBin", "writeShellApplication":
			return nil, "", fmt.Sprintf("%s does not accept top-level preferLocalBuild/allowSubstitutes (never auto-patched)", site.BuilderBase)
		}
		if !site.HasAttrSet || site.AttrSet == nil {
			return nil, "", "derivation site has no attribute set"
		}
		if _, exists := site.Attrs["preferLocalBuild"]; exists {
			return nil, "", "preferLocalBuild already present"
		}
		var edits []TextEdit
		ed1, err := makeAttrInsertEdit(file, site.AttrSet, "preferLocalBuild", "true", kind, ruleID, "insert preferLocalBuild = true;")
		if err != nil {
			return nil, "", err.Error()
		}
		edits = append(edits, ed1)
		desc := "insert preferLocalBuild = true;"
		if _, hasAllow := site.Attrs["allowSubstitutes"]; !hasAllow {
			ed2, err := makeAttrInsertEdit(file, site.AttrSet, "allowSubstitutes", "false", kind, ruleID, "insert allowSubstitutes = false;")
			if err == nil {
				edits = append(edits, ed2)
				desc = "insert preferLocalBuild = true; and allowSubstitutes = false;"
			}
		}
		return edits, desc, ""

	case FixAllowSubstitutes:
		return planRemoveAllowSubstitutesFalse(site, file, kind, ruleID)

	case FixStdenvNoCC:
		return planStdenvNoCC(site, file, kind, ruleID)

	case FixCleanSource:
		return planCleanSource(site, file, kind, ruleID)

	case FixAddNinja:
		return planAddNinja(site, file, kind, ruleID)

	default:
		return nil, "", fmt.Sprintf("unsupported fix_kind %q", kind)
	}
}

func planInsertBoolAttr(site *IndexedDrvSite, file *nixparse.File, attrName, val, kind, ruleID string) ([]TextEdit, string, string) {
	if !site.HasAttrSet || site.AttrSet == nil {
		return nil, "", "derivation site has no attribute set"
	}
	if _, exists := site.Attrs[attrName]; exists {
		return nil, "", fmt.Sprintf("%s already present", attrName)
	}
	desc := fmt.Sprintf("insert %s = %s;", attrName, val)
	ed, err := makeAttrInsertEdit(file, site.AttrSet, attrName, val, kind, ruleID, desc)
	if err != nil {
		return nil, "", err.Error()
	}
	return []TextEdit{ed}, desc, ""
}

func makeAttrInsertEdit(file *nixparse.File, as *nixparse.AttrSetExpr, attrName, val, kind, ruleID, desc string) (TextEdit, error) {
	if as == nil || as.Span.End <= as.Span.Start || as.Span.End > len(file.Src) {
		return TextEdit{}, fmt.Errorf("invalid attrset span")
	}
	closeIdx := as.Span.End - 1
	if file.Src[closeIdx] != '}' {
		return TextEdit{}, fmt.Errorf("attrset span does not end with '}'")
	}
	openLn, closeLn := file.SpanLines(as.Span)
	stmt := fmt.Sprintf("%s = %s;", attrName, val)

	// Single-line attrset: `{ pname = "foo"; }`
	if openLn == closeLn {
		// Check if there is trailing space before '}'.
		prefix := " "
		suffix := " "
		if closeIdx > as.Span.Start && (file.Src[closeIdx-1] == ' ' || file.Src[closeIdx-1] == '\t') {
			prefix = ""
		}
		if len(as.Bindings) == 0 && closeIdx == as.Span.Start+1 {
			prefix = " "
			suffix = " "
		}
		return TextEdit{
			Start:       closeIdx,
			End:         closeIdx,
			Replacement: prefix + stmt + suffix,
			FixKind:     kind,
			RuleID:      ruleID,
			Description: desc,
		}, nil
	}

	// Multi-line attrset: determine indentation from existing bindings, or closing brace + 2 spaces.
	closeLineStart := file.Lines.LineStart(closeLn)
	beforeClose := string(file.Src[closeLineStart:closeIdx])
	if strings.TrimSpace(beforeClose) == "" {
		indent := detectAttrIndent(file, as, beforeClose)
		return TextEdit{
			Start:       closeLineStart,
			End:         closeLineStart,
			Replacement: indent + stmt + "\n",
			FixKind:     kind,
			RuleID:      ruleID,
			Description: desc,
		}, nil
	}

	// Closing brace shares line with last binding: insert before `}` with matching space.
	return TextEdit{
		Start:       closeIdx,
		End:         closeIdx,
		Replacement: " " + stmt + " ",
		FixKind:     kind,
		RuleID:      ruleID,
		Description: desc,
	}, nil
}

func detectAttrIndent(file *nixparse.File, as *nixparse.AttrSetExpr, closeIndent string) string {
	for _, b := range as.Bindings {
		sp := b.GetSpan()
		ln := file.Lines.LineCol(sp.Start).Line
		ls := file.Lines.LineStart(ln)
		prefix := string(file.Src[ls:sp.Start])
		if strings.TrimSpace(prefix) == "" {
			return prefix
		}
	}
	return closeIndent + "  "
}

func planRemoveAllowSubstitutesFalse(site *IndexedDrvSite, file *nixparse.File, kind, ruleID string) ([]TextEdit, string, string) {
	if !site.HasAttrSet || site.AttrSet == nil {
		return nil, "", "derivation site has no attribute set"
	}
	ent, exists := site.Attrs["allowSubstitutes"]
	if !exists {
		return nil, "", "allowSubstitutes is not present"
	}
	if ent.IsInherit {
		return nil, "", "allowSubstitutes is inherited; refusing to remove"
	}
	if ent.BoolVal == nil || *ent.BoolVal {
		return nil, "", "allowSubstitutes is not literal false"
	}
	// Safety: refuse removal if any comment touches the binding's line range.
	startLn, endLn := file.SpanLines(ent.Span)
	for _, c := range file.Comments {
		if c.Line <= endLn && c.EndLn >= startLn {
			return nil, "", "allowSubstitutes binding has comments; skipping removal"
		}
	}

	// Expand deletion to whole line(s) when binding occupies its own line(s).
	delStart := ent.Span.Start
	delEnd := ent.Span.End
	lineStart := file.Lines.LineStart(startLn)
	var lineEnd int
	if endLn < file.Lines.LineCount() {
		lineEnd = file.Lines.LineStart(endLn + 1)
	} else {
		lineEnd = len(file.Src)
	}
	beforeOnLine := string(file.Src[lineStart:delStart])
	afterOnLine := string(file.Src[delEnd:lineEnd])
	if strings.TrimSpace(beforeOnLine) == "" && strings.TrimSpace(afterOnLine) == "" {
		delStart = lineStart
		delEnd = lineEnd
	} else if delEnd < len(file.Src) && file.Src[delEnd] == ' ' {
		delEnd++
	} else if delStart > 0 && file.Src[delStart-1] == ' ' {
		delStart--
	}

	desc := "remove allowSubstitutes = false;"
	return []TextEdit{{
		Start:       delStart,
		End:         delEnd,
		Replacement: "",
		FixKind:     kind,
		RuleID:      ruleID,
		Description: desc,
	}}, desc, ""
}

func planStdenvNoCC(site *IndexedDrvSite, file *nixparse.File, kind, ruleID string) ([]TextEdit, string, string) {
	if strings.Contains(site.Builder, "stdenvNoCC") {
		return nil, "", "already uses stdenvNoCC"
	}
	// Qualified form like `pkgs.stdenv.mkDerivation` or `final.stdenv.mkDerivation`:
	if strings.HasSuffix(site.Builder, ".stdenv.mkDerivation") {
		prefix := strings.TrimSuffix(site.Builder, ".stdenv.mkDerivation")
		// Only package-set namespaces (`pkgs`, `final`, ...) are guaranteed to
		// expose `stdenvNoCC`; e.g. `pkgs.llvmPackages.stdenvNoCC` does not exist.
		if !isPkgsNamespace(prefix) {
			return nil, "", fmt.Sprintf("builder %q: prefix %q is not a package-set namespace", site.Builder, prefix)
		}
		repl := prefix + ".stdenvNoCC.mkDerivation"
		desc := fmt.Sprintf("rewrite %s -> %s", site.Builder, repl)
		return []TextEdit{{
			Start:       site.CalleeSpan.Start,
			End:         site.CalleeSpan.End,
			Replacement: repl,
			FixKind:     kind,
			RuleID:      ruleID,
			Description: desc,
		}}, desc, ""
	}
	if site.Builder != "stdenv.mkDerivation" {
		return nil, "", fmt.Sprintf("builder %q is not stdenv.mkDerivation", site.Builder)
	}

	sc := site.CalleeScope
	if sc.Shadowed["stdenv"] || sc.InnerLambdaParams["stdenv"] {
		return nil, "", "stdenv is shadowed in lexical scope"
	}
	if sc.Shadowed["stdenvNoCC"] || sc.InnerLambdaParams["stdenvNoCC"] {
		return nil, "", "stdenvNoCC is shadowed in lexical scope"
	}

	// Case 1: stdenvNoCC is already in scope (formal param, standard let alias, or enclosing `with pkgs;`).
	if isIdentifierInScope(sc, "stdenvNoCC") {
		desc := "rewrite stdenv.mkDerivation -> stdenvNoCC.mkDerivation"
		return []TextEdit{{
			Start:       site.CalleeSpan.Start,
			End:         site.CalleeSpan.End,
			Replacement: "stdenvNoCC.mkDerivation",
			FixKind:     kind,
			RuleID:      ruleID,
			Description: desc,
		}}, desc, ""
	}

	// Case 2: can cleanly add `stdenvNoCC` to top-level `{ stdenv, ... }:` formals without shadowing.
	if sc.TopLambda != nil && sc.TopLambda.HasFormals && sc.TopFormals["stdenv"] && !sc.TopFormals["stdenvNoCC"] {
		formalEdit, err := makeAddFormalEdit(file, sc.TopLambda, "stdenv", "stdenvNoCC", kind, ruleID)
		if err != nil {
			return nil, "", err.Error()
		}
		calleeEdit := TextEdit{
			Start:       site.CalleeSpan.Start,
			End:         site.CalleeSpan.End,
			Replacement: "stdenvNoCC.mkDerivation",
			FixKind:     kind,
			RuleID:      ruleID,
			Description: "rewrite stdenv.mkDerivation -> stdenvNoCC.mkDerivation",
		}
		return []TextEdit{formalEdit, calleeEdit}, "add stdenvNoCC formal and rewrite stdenv.mkDerivation -> stdenvNoCC.mkDerivation", ""
	}

	return nil, "", "stdenvNoCC is not in scope and cannot safely add top-level formal"
}

func makeAddFormalEdit(file *nixparse.File, lam *nixparse.LambdaExpr, afterName, newFormal, kind, ruleID string) (TextEdit, error) {
	var anchor *nixparse.Formal
	anchorIdx := -1
	for i := range lam.Formals {
		if lam.Formals[i].Name == afterName {
			anchor = &lam.Formals[i]
			anchorIdx = i
			break
		}
	}
	if anchor == nil {
		return TextEdit{}, fmt.Errorf("formal %q not found in top-level lambda", afterName)
	}

	// Find whether a comma follows anchor (ignoring whitespace).
	pos := anchor.Span.End
	for pos < len(file.Src) && (file.Src[pos] == ' ' || file.Src[pos] == '\t') {
		pos++
	}
	hasComma := pos < len(file.Src) && file.Src[pos] == ','

	// Determine whether formals are multi-line.
	anchorLn := file.Lines.LineCol(anchor.Span.Start).Line
	lamStartLn := file.Lines.LineCol(lam.Span.Start).Line
	isMultiLine := anchorLn > lamStartLn || (anchorIdx+1 < len(lam.Formals) && file.Lines.LineCol(lam.Formals[anchorIdx+1].Span.Start).Line > anchorLn)

	if isMultiLine {
		// Insert on a new line right after anchor's line (matching anchor's indentation).
		anchorLineStart := file.Lines.LineStart(anchorLn)
		indent := string(file.Src[anchorLineStart:anchor.Span.Start])
		if strings.TrimSpace(indent) != "" {
			indent = "  "
		}
		if hasComma {
			insertAt := pos + 1
			// Preserve any trailing comment on anchor's line by inserting at the start of the next line.
			// Use the line of the comma that ends the anchor formal (not its start),
			// so multi-line defaults like `stdenv ? (\n...).stdenv,` are never split.
			anchorEndLn := file.Lines.LineCol(pos).Line
			if anchorEndLn < file.Lines.LineCount() {
				nextLineStart := file.Lines.LineStart(anchorEndLn + 1)
				return TextEdit{
					Start:       nextLineStart,
					End:         nextLineStart,
					Replacement: indent + newFormal + ",\n",
					FixKind:     kind,
					RuleID:      ruleID,
					Description: fmt.Sprintf("add %s to formal parameters", newFormal),
				}, nil
			}
			return TextEdit{
				Start:       insertAt,
				End:         insertAt,
				Replacement: "\n" + indent + newFormal + ",",
				FixKind:     kind,
				RuleID:      ruleID,
				Description: fmt.Sprintf("add %s to formal parameters", newFormal),
			}, nil
		}
		// No comma after anchor (e.g. last formal on its own line without trailing comma).
		return TextEdit{
			Start:       anchor.Span.End,
			End:         anchor.Span.End,
			Replacement: ",\n" + indent + newFormal,
			FixKind:     kind,
			RuleID:      ruleID,
			Description: fmt.Sprintf("add %s to formal parameters", newFormal),
		}, nil
	}

	// Single-line formals: `{ stdenv, lib }:` or `{ stdenv }:`.
	if hasComma {
		return TextEdit{
			Start:       pos + 1,
			End:         pos + 1,
			Replacement: " " + newFormal + ",",
			FixKind:     kind,
			RuleID:      ruleID,
			Description: fmt.Sprintf("add %s to formal parameters", newFormal),
		}, nil
	}
	return TextEdit{
		Start:       anchor.Span.End,
		End:         anchor.Span.End,
		Replacement: ", " + newFormal,
		FixKind:     kind,
		RuleID:      ruleID,
		Description: fmt.Sprintf("add %s to formal parameters", newFormal),
	}, nil
}

func planCleanSource(site *IndexedDrvSite, file *nixparse.File, kind, ruleID string) ([]TextEdit, string, string) {
	if !site.HasAttrSet || site.AttrSet == nil {
		return nil, "", "derivation site has no attribute set"
	}
	ent, exists := site.Attrs["src"]
	if !exists {
		return nil, "", "src attribute not present"
	}
	if ent.IsInherit {
		return nil, "", "src is inherited; cannot wrap"
	}
	ab, ok := ent.Binding.(*nixparse.AttrBinding)
	if !ok {
		return nil, "", "src binding is not a simple attribute assignment"
	}
	val := nixparse.UnwrapParen(ab.Value)
	if isAlreadyFilteredSource(val) {
		return nil, "", "src is already wrapped in cleanSource/fileset/filterSource"
	}
	if _, isPath := val.(*nixparse.PathExpr); !isPath {
		return nil, "", "src is not a local path literal"
	}

	sc := site.AttrScope
	if sc.Shadowed["lib"] || sc.InnerLambdaParams["lib"] {
		return nil, "", "lib is shadowed in scope"
	}
	if !isIdentifierInScope(sc, "lib") {
		return nil, "", "lib is not in scope"
	}

	orig := file.Slice(ab.Value.GetSpan())
	repl := "lib.cleanSource " + orig
	desc := fmt.Sprintf("wrap src = %s with lib.cleanSource", orig)
	return []TextEdit{{
		Start:       ab.Value.GetSpan().Start,
		End:         ab.Value.GetSpan().End,
		Replacement: repl,
		FixKind:     kind,
		RuleID:      ruleID,
		Description: desc,
	}}, desc, ""
}

func isAlreadyFilteredSource(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	app, ok := u.(*nixparse.AppExpr)
	if !ok {
		return false
	}
	fn, _ := nixparse.FlattenApp(app)
	callee, ok := nixparse.StaticCallPath(fn)
	if !ok {
		return false
	}
	lower := strings.ToLower(callee)
	return strings.Contains(lower, "cleansource") ||
		strings.Contains(lower, "fileset") ||
		strings.Contains(lower, "filtersource") ||
		strings.Contains(lower, "sourcebyregex") ||
		strings.Contains(lower, "sourcefilesbysuffices")
}

func planAddNinja(site *IndexedDrvSite, file *nixparse.File, kind, ruleID string) ([]TextEdit, string, string) {
	if !site.HasAttrSet || site.AttrSet == nil {
		return nil, "", "derivation site has no attribute set"
	}
	ent, exists := site.Attrs["nativeBuildInputs"]
	if !exists {
		return nil, "", "nativeBuildInputs attribute not present"
	}
	if ent.IsInherit {
		return nil, "", "nativeBuildInputs is inherited"
	}
	ab, ok := ent.Binding.(*nixparse.AttrBinding)
	if !ok {
		return nil, "", "nativeBuildInputs is not a simple attribute assignment"
	}

	// Support both `nativeBuildInputs = [ ... ];` and `nativeBuildInputs = with pkgs; [ ... ];`.
	listScope := site.AttrScope.Clone()
	val := nixparse.UnwrapParen(ab.Value)
	for {
		w, isWith := val.(*nixparse.WithExpr)
		if !isWith {
			break
		}
		if ns, ok := nixparse.StaticCallPath(w.Namespace); ok && ns != "" {
			listScope.WithNamespaces = append(listScope.WithNamespaces, ns)
		}
		val = nixparse.UnwrapParen(w.Body)
	}
	listExpr, ok := val.(*nixparse.ListExpr)
	if !ok {
		return nil, "", "nativeBuildInputs is not a static list expression"
	}

	// Check if ninja is already listed.
	for _, el := range listExpr.Elems {
		if p, ok := nixparse.StaticCallPath(el); ok {
			if p == "ninja" || strings.HasSuffix(p, ".ninja") {
				return nil, "", "ninja already present in nativeBuildInputs"
			}
		}
	}

	// Verify ninja is in scope and unshadowed.
	if listScope.Shadowed["ninja"] || listScope.InnerLambdaParams["ninja"] {
		return nil, "", "ninja is shadowed in scope"
	}
	if !isIdentifierInScope(listScope, "ninja") {
		return nil, "", "ninja is not in scope"
	}

	ed, err := makeListAppendEdit(file, listExpr, "ninja", kind, ruleID, "append ninja to nativeBuildInputs")
	if err != nil {
		return nil, "", err.Error()
	}
	return []TextEdit{ed}, "append ninja to nativeBuildInputs", ""
}

func makeListAppendEdit(file *nixparse.File, list *nixparse.ListExpr, elem, kind, ruleID, desc string) (TextEdit, error) {
	if list == nil || list.Span.End <= list.Span.Start || list.Span.End > len(file.Src) {
		return TextEdit{}, fmt.Errorf("invalid list span")
	}
	if len(list.Elems) == 0 {
		return TextEdit{
			Start:       list.Span.Start,
			End:         list.Span.End,
			Replacement: "[ " + elem + " ]",
			FixKind:     kind,
			RuleID:      ruleID,
			Description: desc,
		}, nil
	}

	openLn, closeLn := file.SpanLines(list.Span)
	lastElem := list.Elems[len(list.Elems)-1]
	lastEnd := lastElem.GetSpan().End
	_, lastElemEndLn := file.SpanLines(lastElem.GetSpan())

	// Single-line list or closing `]` on same line as last element: `[ cmake pkg-config ]`
	if openLn == closeLn || lastElemEndLn == closeLn {
		return TextEdit{
			Start:       lastEnd,
			End:         lastEnd,
			Replacement: " " + elem,
			FixKind:     kind,
			RuleID:      ruleID,
			Description: desc,
		}, nil
	}

	// Multi-line list: insert on a new line right before the closing `]` line,
	// matching the last element's indentation so inline comments on the last element stay intact.
	closeLineStart := file.Lines.LineStart(closeLn)
	lastStartLn := file.Lines.LineCol(lastElem.GetSpan().Start).Line
	lastLineStart := file.Lines.LineStart(lastStartLn)
	indent := string(file.Src[lastLineStart:lastElem.GetSpan().Start])
	if strings.TrimSpace(indent) != "" {
		closePrefix := string(file.Src[closeLineStart : list.Span.End-1])
		if strings.TrimSpace(closePrefix) == "" {
			indent = closePrefix + "  "
		} else {
			indent = "  "
		}
	}
	return TextEdit{
		Start:       closeLineStart,
		End:         closeLineStart,
		Replacement: indent + elem + "\n",
		FixKind:     kind,
		RuleID:      ruleID,
		Description: desc,
	}, nil
}

func isIdentifierInScope(sc ScopeInfo, name string) bool {
	if sc.Shadowed[name] || sc.InnerLambdaParams[name] {
		return false
	}
	if sc.TopFormals[name] || sc.StandardAliases[name] || sc.InScope[name] {
		return true
	}
	for _, ns := range sc.WithNamespaces {
		if isPkgsNamespace(ns) {
			return true
		}
	}
	return false
}

// mergeAndApplyEdits deduplicates, merges zero-width insertions at identical offsets,
// drops conflicting overlapping non-zero edits, and produces the updated source bytes.
func mergeAndApplyEdits(src []byte, edits []TextEdit) ([]TextEdit, []byte, error) {
	if len(edits) == 0 {
		return nil, src, nil
	}

	// Copy & sort deterministically by Start, End, Replacement.
	sorted := make([]TextEdit, 0, len(edits))
	for _, ed := range edits {
		if ed.Start < 0 || ed.End > len(src) || ed.Start > ed.End {
			continue
		}
		sorted = append(sorted, ed)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Start != sorted[j].Start {
			return sorted[i].Start < sorted[j].Start
		}
		if sorted[i].End != sorted[j].End {
			return sorted[i].End < sorted[j].End
		}
		if sorted[i].FixKind != sorted[j].FixKind {
			return sorted[i].FixKind < sorted[j].FixKind
		}
		return sorted[i].Replacement < sorted[j].Replacement
	})

	// Merge zero-width insertions at identical offsets and filter overlapping spans.
	var accepted []TextEdit
	for _, ed := range sorted {
		if len(accepted) == 0 {
			accepted = append(accepted, ed)
			continue
		}
		prev := &accepted[len(accepted)-1]
		// Exact duplicate edit.
		if ed.Start == prev.Start && ed.End == prev.End && ed.Replacement == prev.Replacement {
			continue
		}
		// Multiple zero-width insertions at the exact same offset: concatenate deterministically!
		if ed.Start == ed.End && prev.Start == prev.End && ed.Start == prev.Start {
			if !strings.Contains(prev.Replacement, ed.Replacement) {
				prev.Replacement += ed.Replacement
				if prev.FixKind != ed.FixKind {
					prev.FixKind += "+" + ed.FixKind
				}
				if prev.Description != ed.Description {
					prev.Description += "; " + ed.Description
				}
			}
			continue
		}
		// Reject overlapping span.
		if ed.Start < prev.End {
			continue
		}
		accepted = append(accepted, ed)
	}

	if len(accepted) == 0 {
		return nil, src, nil
	}

	var b strings.Builder
	b.Grow(len(src) + 128)
	cursor := 0
	for _, ed := range accepted {
		b.Write(src[cursor:ed.Start])
		b.WriteString(ed.Replacement)
		cursor = ed.End
	}
	b.Write(src[cursor:])
	return accepted, []byte(b.String()), nil
}

// FormatLLM renders a concise Markdown summary of a FixPlan (including unified diffs).
func FormatLLM(plan *FixPlan) string {
	if plan == nil {
		return "# Nix Build Auto-Fix Plan\n\nNo fix plan data.\n"
	}
	var b strings.Builder
	b.WriteString("# Nix Build Auto-Fix Plan\n\n")
	fmt.Fprintf(&b, "- **Traced Findings**: %d | **Planned Fixes**: %d | **Skipped**: %d | **Files to Patch**: %d\n\n",
		plan.TotalTraced, plan.PlannedCount, plan.SkippedCount, plan.FileCount)

	if len(plan.Patches) > 0 {
		b.WriteString("## Planned File Patches\n\n")
		for _, p := range plan.Patches {
			rel := filepath.Base(p.File)
			fmt.Fprintf(&b, "### `%s` (`%s`, scope: `%s`, fixes: `%s`)\n\n",
				rel, p.File, p.Scope, strings.Join(p.FixKinds, "`, `"))
			fmt.Fprintf(&b, "- Parse verified: `%v` | Pass-2 idempotent: `%v` | Applied: `%v`\n\n",
				p.ParseOK, p.Idempotent, p.Applied)
			if p.Diff != "" {
				b.WriteString("```diff\n")
				b.WriteString(p.Diff)
				if !strings.HasSuffix(p.Diff, "\n") {
					b.WriteByte('\n')
				}
				b.WriteString("```\n\n")
			}
		}
	}

	if plan.SkippedCount > 0 {
		b.WriteString("## Skipped Findings\n\n")
		for _, f := range plan.Fixes {
			if !f.Skipped {
				continue
			}
			fmt.Fprintf(&b, "- `%s` (`%s`, scope: `%s`): %s\n", f.RuleID, f.DrvName, f.Scope, f.SkipReason)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// FormatJSON serializes a FixPlan as indented JSON using report.MarshalJSON.
func FormatJSON(plan *FixPlan) (string, error) {
	if plan == nil {
		return "{}\n", nil
	}
	return report.MarshalJSON(plan)
}

// FormatTraceLLM renders a concise Markdown summary of a 3-channel TraceReport.
func FormatTraceLLM(rep *TraceReport) string {
	if rep == nil {
		return "# Nix Build Finding Source Trace-Back\n\nNo trace data.\n"
	}
	var b strings.Builder
	b.WriteString("# Nix Build Finding Source Trace-Back\n\n")
	fmt.Fprintf(&b, "- **Total Findings**: %d | **User**: %d | **Overlay**: %d | **Upstream (immutable)**: %d\n\n",
		rep.TotalFindings, rep.UserCount, rep.OverlayCount, rep.UpstreamCount)
	if len(rep.ProbeWarnings) > 0 {
		b.WriteString("- **Probe Warnings**: " + strings.Join(rep.ProbeWarnings, "; ") + "\n\n")
	}
	if len(rep.Traced) > 0 {
		b.WriteString("| Rule | Derivation | Scope | Method | Location |\n")
		b.WriteString("| --- | --- | --- | --- | --- |\n")
		for _, t := range rep.Traced {
			loc := "-"
			if t.File != "" {
				loc = fmt.Sprintf("`%s:%d`", t.File, t.Line)
			}
			fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | `%s` | %s |\n",
				t.Finding.RuleID, t.Finding.DrvName, t.Scope, t.MatchMethod, loc)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// FormatTraceJSON serializes a TraceReport as indented JSON using report.MarshalJSON.
func FormatTraceJSON(rep *TraceReport) (string, error) {
	if rep == nil {
		return "{}\n", nil
	}
	return report.MarshalJSON(rep)
}

// FormatResultLLM renders a concise Markdown summary of a FixResult.
func FormatResultLLM(res *FixResult) string {
	if res == nil {
		return "# Nix Build Auto-Fix Result\n\nNo result data.\n"
	}
	mode := "dry-run"
	if res.Applied {
		mode = "applied"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Nix Build Auto-Fix Result (%s)\n\n", mode)
	fmt.Fprintf(&b, "- **Files Modified**: %d | **Edits Applied**: %d | **Skipped**: %d\n\n",
		res.FilesModified, res.EditsApplied, res.SkippedCount)
	for _, p := range res.Patches {
		fmt.Fprintf(&b, "### `%s` (`%s`, fixes: `%s`)\n\n", p.File, p.Scope, strings.Join(p.FixKinds, "`, `"))
		if p.Diff != "" {
			b.WriteString("```diff\n")
			b.WriteString(p.Diff)
			if !strings.HasSuffix(p.Diff, "\n") {
				b.WriteByte('\n')
			}
			b.WriteString("```\n\n")
		}
	}
	return b.String()
}

// FormatResultJSON serializes a FixResult as indented JSON using report.MarshalJSON.
func FormatResultJSON(res *FixResult) (string, error) {
	if res == nil {
		return "{}\n", nil
	}
	return report.MarshalJSON(res)
}
