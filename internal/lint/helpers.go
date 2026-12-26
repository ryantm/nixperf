package lint

// Shared AST, literal, identifier, string-escaping, wrapping, and scope helpers for lint rules.

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// hasStaticString returns true if e is a static string literal with no interpolations.
func hasStaticString(e nixparse.Expr) bool {
	_, ok := nixparse.StaticString(e)
	return ok
}

// isNonNegIntLit parses a non-negative integer literal (excluding unary negated literals like -0).
func isNonNegIntLit(e nixparse.Expr) (int, bool) {
	if _, isUn := nixparse.UnwrapParen(e).(*nixparse.UnaryExpr); isUn {
		return 0, false
	}
	v, ok := nixparse.StaticInt(e)
	if !ok || v < 0 || v > int64(int(^uint(0)>>1)) {
		return 0, false
	}
	return int(v), true
}

// isIdentityFn checks if e is an identity lambda (x: x) or lib.id / lib.trivial.id
// (and bare id when allowBareID is true).
func isIdentityFn(e nixparse.Expr, allowBareID bool) bool {
	u := nixparse.UnwrapParen(e)
	if lam, ok := u.(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" && lam.Param != "_" {
		return isIdentNamed(lam.Body, lam.Param)
	}
	if p, ok := nixparse.StaticCallPath(u); ok {
		if p == "lib.id" || p == "lib.trivial.id" || (allowBareID && p == "id") {
			return true
		}
	}
	return false
}

// escapeNixStringContent escapes raw string contents for inclusion inside a Nix double-quoted string.
func escapeNixStringContent(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				b.WriteString(`\$`)
			} else {
				b.WriteByte('$')
			}
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// escapeNixString formats s as a safely escaped Nix double-quoted string literal.
func escapeNixString(s string) string {
	return "\"" + escapeNixStringContent(s) + "\""
}

func isStringLiteralList(e nixparse.Expr) bool {
	lst, ok := nixparse.UnwrapParen(e).(*nixparse.ListExpr)
	if !ok {
		return false
	}
	for _, el := range lst.Elems {
		se, ok := nixparse.UnwrapParen(el).(*nixparse.StringExpr)
		if !ok {
			return false
		}
		if _, static := se.StaticString(); !static {
			return false
		}
	}
	return true
}

func isNonStringLiteral(e nixparse.Expr) bool {
	switch x := nixparse.UnwrapParen(e).(type) {
	case *nixparse.IntLit, *nixparse.FloatLit, *nixparse.ListExpr, *nixparse.AttrSetExpr, *nixparse.PathExpr:
		return true
	case *nixparse.Ident:
		return x.Name == "null" || x.Name == "true" || x.Name == "false"
	}
	return false
}

func freshParam(base string, used map[string]bool) string {
	if !used[base] {
		return base
	}
	for i := 1; ; i++ {
		cand := fmt.Sprintf("%s%d", base, i)
		if !used[cand] {
			return cand
		}
	}
}

func applyRelativeEdits(src string, edits []TextEdit) string {
	// Edits are disjoint and in AST order; sort descending by Start to splice safely.
	for i := 0; i < len(edits); i++ {
		for j := i + 1; j < len(edits); j++ {
			if edits[j].Start > edits[i].Start {
				edits[i], edits[j] = edits[j], edits[i]
			}
		}
	}
	out := src
	for _, ed := range edits {
		if ed.Start >= 0 && ed.End <= len(out) && ed.Start <= ed.End {
			out = out[:ed.Start] + ed.Replacement + out[ed.End:]
		}
	}
	return out
}

func isCheapExprForAny(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.Ident, *nixparse.IntLit, *nixparse.FloatLit:
		return true
	case *nixparse.StringExpr:
		_, ok := n.StaticString()
		return ok
	case *nixparse.SelectExpr:
		return isPureAtomOrSimpleSelect(n)
	}
	return false
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			return false
		}
	}
	return true
}

// normalizedCondKey returns a canonical whitespace-collapsed string for comparing pure conditions,
// returning ("", false) if the expression contains comments or trace calls.
func normalizedCondKey(file *nixparse.File, e nixparse.Expr) (string, bool) {
	u := nixparse.UnwrapParen(e)
	raw := strings.TrimSpace(file.Slice(u.GetSpan()))
	if raw == "" || strings.Contains(raw, "#") || strings.Contains(raw, "/*") || strings.Contains(raw, "trace") {
		return "", false
	}
	return strings.Join(strings.Fields(raw), " "), true
}

func (a *analyzer) hasOverlappingFix(span nixparse.Span) bool {
	for _, d := range a.diags {
		if d.Fix == nil {
			continue
		}
		for _, ed := range d.Fix.Edits {
			if ed.Start < span.End && span.Start < ed.End {
				return true
			}
		}
	}
	return false
}

func (a *analyzer) hasOverlappingRule(span nixparse.Span, ruleID string) bool {
	for _, d := range a.diags {
		if d.RuleID != ruleID {
			continue
		}
		if d.Span.Start < span.End && span.Start < d.Span.End {
			return true
		}
	}
	return false
}

func (a *analyzer) maybeWrapUpdateExpr(expr string) string {
	p := a.parent()
	switch pn := p.(type) {
	case *nixparse.AppExpr, *nixparse.SelectExpr, *nixparse.ListExpr, *nixparse.UnaryExpr, *nixparse.HasAttrExpr:
		return "(" + expr + ")"
	case *nixparse.BinaryExpr:
		switch pn.Op {
		case nixparse.TokConcat, nixparse.TokStar, nixparse.TokSlash, nixparse.TokPlus, nixparse.TokMinus:
			return "(" + expr + ")"
		case nixparse.TokUpdate:
			// `//` is right-associative, so wrap if this appears on the left of another `//`
			if pn.Left != nil {
				return "(" + expr + ")"
			}
		}
	}
	return expr
}

func formatAsConcatOperand(file *nixparse.File, e nixparse.Expr) string {
	raw := strings.TrimSpace(file.Slice(e.GetSpan()))
	u := nixparse.UnwrapParen(e)
	if u != e {
		return raw
	}
	switch n := u.(type) {
	case *nixparse.IfExpr, *nixparse.LetExpr, *nixparse.WithExpr, *nixparse.AssertExpr, *nixparse.LambdaExpr:
		return "(" + raw + ")"
	case *nixparse.UnaryExpr:
		if n.Op == nixparse.TokNot {
			return "(" + raw + ")"
		}
	case *nixparse.BinaryExpr:
		if n.Op != nixparse.TokConcat {
			return "(" + raw + ")"
		}
	}
	return raw
}

func (a *analyzer) maybeWrapConcatExpr(expr string) string {
	p := a.parent()
	switch pn := p.(type) {
	case *nixparse.AppExpr, *nixparse.SelectExpr, *nixparse.ListExpr, *nixparse.UnaryExpr, *nixparse.HasAttrExpr:
		return "(" + expr + ")"
	case *nixparse.BinaryExpr:
		if pn.Op == nixparse.TokConcat {
			return "(" + expr + ")"
		}
	}
	return expr
}

func isCheapConstValue(e nixparse.Expr) bool {
	if isCheapExprForAny(e) {
		return true
	}
	u := nixparse.UnwrapParen(e)
	if id, ok := u.(*nixparse.Ident); ok && (id.Name == "true" || id.Name == "false" || id.Name == "null") {
		return true
	}
	return isEmptyList(u) || isEmptyAttrSet(u)
}

var nixKeywords = map[string]bool{
	"assert":  true,
	"else":    true,
	"if":      true,
	"in":      true,
	"inherit": true,
	"let":     true,
	"or":      true,
	"rec":     true,
	"then":    true,
	"with":    true,
}

func isValidNixIdent(s string) bool {
	if len(s) == 0 || nixKeywords[s] {
		return false
	}
	c0 := s[0]
	if !((c0 >= 'a' && c0 <= 'z') || (c0 >= 'A' && c0 <= 'Z') || c0 == '_') {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '\'' || c == '-') {
			return false
		}
	}
	return true
}

func formatNixAttrSegment(seg string) string {
	if isValidNixIdent(seg) {
		return seg
	}
	return escapeNixString(seg)
}

func formatStaticAttrPath(segs []string) string {
	out := make([]string, len(segs))
	for i, s := range segs {
		out[i] = formatNixAttrSegment(s)
	}
	return strings.Join(out, ".")
}

func extractStaticStringList(e nixparse.Expr) ([]string, bool) {
	lst, ok := nixparse.UnwrapParen(e).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) == 0 {
		return nil, false
	}
	out := make([]string, 0, len(lst.Elems))
	for _, el := range lst.Elems {
		se, ok := nixparse.UnwrapParen(el).(*nixparse.StringExpr)
		if !ok {
			return nil, false
		}
		s, static := se.StaticString()
		if !static {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// formatAsSelectTarget formats an expression safely as the left-hand side of `.a.b` or `? a.b`.
func formatAsSelectTarget(f *nixparse.File, e nixparse.Expr) string {
	raw := strings.TrimSpace(f.Slice(e.GetSpan()))
	switch x := e.(type) {
	case *nixparse.Ident, *nixparse.ParenExpr, *nixparse.AttrSetExpr, *nixparse.ListExpr,
		*nixparse.IntLit, *nixparse.FloatLit, *nixparse.StringExpr, *nixparse.PathExpr:
		return raw
	case *nixparse.SelectExpr:
		if x.Default == nil {
			return raw
		}
		return "(" + raw + ")"
	default:
		return "(" + raw + ")"
	}
}

// formatAsOrDefault formats an expression safely as the fallback operand after `or`.
func formatAsOrDefault(f *nixparse.File, e nixparse.Expr) string {
	raw := strings.TrimSpace(f.Slice(e.GetSpan()))
	switch x := e.(type) {
	case *nixparse.Ident, *nixparse.IntLit, *nixparse.FloatLit, *nixparse.StringExpr,
		*nixparse.PathExpr, *nixparse.ListExpr, *nixparse.AttrSetExpr, *nixparse.ParenExpr:
		return raw
	case *nixparse.SelectExpr:
		if x.Default == nil {
			return raw
		}
		return "(" + raw + ")"
	default:
		return "(" + raw + ")"
	}
}

// maybeWrapCompound wraps expressions with `or`, `?`, or spaces when their parent could bind tighter.
func (a *analyzer) maybeWrapCompound(replacement string, isHasAttrOrOr bool) string {
	p := a.parent()
	switch p.(type) {
	case *nixparse.AppExpr, *nixparse.SelectExpr, *nixparse.UnaryExpr, *nixparse.ListExpr, *nixparse.HasAttrExpr:
		if isHasAttrOrOr || strings.Contains(replacement, " ") {
			return "(" + replacement + ")"
		}
	case *nixparse.BinaryExpr:
		if isHasAttrOrOr {
			return "(" + replacement + ")"
		}
	}
	return replacement
}

func extractThreeArgLambda(e nixparse.Expr) (p1, p2, p3 string, body nixparse.Expr, ok bool) {
	l1, ok1 := nixparse.UnwrapParen(e).(*nixparse.LambdaExpr)
	if !ok1 || l1.HasFormals || l1.Param == "" {
		return "", "", "", nil, false
	}
	l2, ok2 := nixparse.UnwrapParen(l1.Body).(*nixparse.LambdaExpr)
	if !ok2 || l2.HasFormals || l2.Param == "" {
		return "", "", "", nil, false
	}
	l3, ok3 := nixparse.UnwrapParen(l2.Body).(*nixparse.LambdaExpr)
	if !ok3 || l3.HasFormals || l3.Param == "" {
		return "", "", "", nil, false
	}
	return l1.Param, l2.Param, l3.Param, l3.Body, true
}

func isStaticAttrPathFn(fnName string) string {
	short := shortFnName(fnName)
	switch short {
	case "attrByPath", "hasAttrByPath", "getAttrFromPath", "setAttrByPath":
		if fnName == short || strings.HasPrefix(fnName, "lib.") || strings.HasPrefix(fnName, "attrsets.") {
			return short
		}
	}
	return ""
}

// unescapeNixDoubleQuoted decodes Nix double-quoted string escapes (\n, \r, \t, \x -> x).
func unescapeNixDoubleQuoted(raw string) string {
	if !strings.ContainsRune(raw, '\\') {
		return raw
	}
	var sb strings.Builder
	sb.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			i++
			switch raw[i] {
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			default:
				sb.WriteByte(raw[i])
			}
			continue
		}
		sb.WriteByte(raw[i])
	}
	return sb.String()
}

func staticDoubleQuotedString(e nixparse.Expr) (string, bool) {
	st, ok := nixparse.UnwrapParen(e).(*nixparse.StringExpr)
	if !ok || st.Indented {
		return "", false
	}
	raw, ok := st.StaticString()
	if !ok {
		return "", false
	}
	return unescapeNixDoubleQuoted(raw), true
}

// evalNixIndentedString evaluates a static Nix indented string (`”...”`) interior,
// performing Nix's exact stripIndentation algorithm and indented-string unescaping.
func evalNixIndentedString(raw string) (string, bool) {
	// Reject raw carriage returns conservatively to avoid CRLF/LF ambiguity across platforms.
	if strings.ContainsRune(raw, '\r') {
		return "", false
	}
	s := raw
	// Step 1: If the first line (up to the first '\n') consists solely of spaces, strip it.
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		allSpaces := true
		for i := 0; i < nl; i++ {
			if s[i] != ' ' {
				allSpaces = false
				break
			}
		}
		if allSpaces {
			s = s[nl+1:]
		}
	}

	// Step 2: Split into lines (preserving '\n' at end of each non-final line).
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}

	// Step 3: Find minimum leading space count among lines with non-space content.
	minIndent := -1
	for idx, ln := range lines {
		hasNL := len(ln) > 0 && ln[len(ln)-1] == '\n'
		body := ln
		if hasNL {
			body = ln[:len(ln)-1]
		}
		spaces := 0
		for spaces < len(body) && body[spaces] == ' ' {
			spaces++
		}
		// Blank / whitespace-only lines (and all-space trailing line before closing '') do not bound minIndent.
		if spaces == len(body) {
			if idx == len(lines)-1 && !hasNL {
				lines[idx] = ""
			}
			continue
		}
		if minIndent < 0 || spaces < minIndent {
			minIndent = spaces
		}
	}
	if minIndent < 0 {
		minIndent = 0
	}

	// Step 4: Strip minIndent leading spaces from every line.
	var dedented strings.Builder
	dedented.Grow(len(s))
	for _, ln := range lines {
		strip := 0
		for strip < minIndent && strip < len(ln) && ln[strip] == ' ' {
			strip++
		}
		dedented.WriteString(ln[strip:])
	}

	// Step 5: Unescape indented-string escapes: ''' -> '', ''$ -> $, ''\<c> -> \n/\r/\t/<c>.
	text := dedented.String()
	if !strings.Contains(text, "''") {
		return text, true
	}
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); i++ {
		if text[i] == '\'' && i+2 < len(text) && text[i+1] == '\'' {
			c3 := text[i+2]
			switch c3 {
			case '\'':
				out.WriteString("''")
				i += 2
				continue
			case '$':
				out.WriteByte('$')
				i += 2
				continue
			case '\\':
				if i+3 < len(text) {
					switch text[i+3] {
					case 'n':
						out.WriteByte('\n')
					case 'r':
						out.WriteByte('\r')
					case 't':
						out.WriteByte('\t')
					default:
						out.WriteByte(text[i+3])
					}
					i += 3
					continue
				}
			}
		}
		out.WriteByte(text[i])
	}
	return out.String(), true
}

// evalStaticString decodes any static Nix string literal (both `"..."` double-quoted
// and `”...”` indented strings) into its exact runtime string value.
func evalStaticString(e nixparse.Expr) (string, bool) {
	st, ok := nixparse.UnwrapParen(e).(*nixparse.StringExpr)
	if !ok {
		return "", false
	}
	raw, ok := st.StaticString()
	if !ok {
		return "", false
	}
	if st.Indented {
		return evalNixIndentedString(raw)
	}
	return unescapeNixDoubleQuoted(raw), true
}

// isSyntacticallyPureAttrSetExpr returns true when evaluating e to WHNF (its outer attrset shell)
// is syntactically pure/non-throwing: an identifier, a static attr-select chain without defaults,
// or an attrset literal with no dynamic attribute keys.
func isSyntacticallyPureAttrSetExpr(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.Ident:
		return n.Name != "null" && n.Name != "true" && n.Name != "false"
	case *nixparse.SelectExpr:
		if n.Default != nil {
			return false
		}
		for _, seg := range n.Path {
			if seg.IsDynamic {
				return false
			}
		}
		return isSyntacticallyPureAttrSetExpr(n.Target)
	case *nixparse.AttrSetExpr:
		for _, b := range n.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				for _, seg := range nb.Path {
					if seg.IsDynamic {
						return false
					}
				}
			case *nixparse.InheritBinding:
				for _, seg := range nb.Attrs {
					if seg.IsDynamic {
						return false
					}
				}
			}
		}
		return true
	}
	return false
}

// isSyntacticallyPureValue returns true when e is a literal value whose WHNF evaluation cannot throw.
func isSyntacticallyPureValue(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.IntLit, *nixparse.FloatLit, *nixparse.LambdaExpr:
		return true
	case *nixparse.Ident:
		return n.Name == "true" || n.Name == "false" || n.Name == "null"
	case *nixparse.StringExpr:
		_, ok := n.StaticString()
		return ok
	case *nixparse.PathExpr:
		_, ok := n.StaticPath()
		return ok
	case *nixparse.ListExpr:
		return true
	case *nixparse.AttrSetExpr:
		return isSyntacticallyPureAttrSetExpr(n)
	}
	return false
}

// spanHasNixComment reports whether file.Src[span.Start:span.End] contains any Nix
// `#` line comment or `/* ... */` block comment outside of string literals.
func spanHasNixComment(file *nixparse.File, span nixparse.Span) bool {
	if file == nil || span.Start < 0 || span.End > len(file.Src) || span.Start >= span.End {
		return false
	}
	src := file.Src[span.Start:span.End]
	n := len(src)
	const (
		modeCode = iota
		modeStr
		modeIndStr
	)
	stack := []int{modeCode}
	braceDepth := []int{0}
	for i := 0; i < n; i++ {
		mode := stack[len(stack)-1]
		switch mode {
		case modeCode:
			c := src[i]
			if c == '#' {
				return true
			}
			if c == '/' && i+1 < n && src[i+1] == '*' {
				return true
			}
			if c == '"' {
				stack = append(stack, modeStr)
				continue
			}
			if c == '\'' && i+1 < n && src[i+1] == '\'' {
				stack = append(stack, modeIndStr)
				i++
				continue
			}
			if c == '{' {
				braceDepth[len(braceDepth)-1]++
				continue
			}
			if c == '}' {
				if braceDepth[len(braceDepth)-1] > 0 {
					braceDepth[len(braceDepth)-1]--
				} else if len(stack) > 1 {
					stack = stack[:len(stack)-1]
					braceDepth = braceDepth[:len(braceDepth)-1]
				}
				continue
			}
		case modeStr:
			c := src[i]
			if c == '\\' {
				i++
				continue
			}
			if c == '$' && i+1 < n && src[i+1] == '{' {
				stack = append(stack, modeCode)
				braceDepth = append(braceDepth, 0)
				i++
				continue
			}
			if c == '"' {
				stack = stack[:len(stack)-1]
				continue
			}
		case modeIndStr:
			c := src[i]
			if c == '$' && i+1 < n && src[i+1] == '{' {
				stack = append(stack, modeCode)
				braceDepth = append(braceDepth, 0)
				i++
				continue
			}
			if c == '\'' && i+1 < n && src[i+1] == '\'' {
				if i+2 < n {
					c3 := src[i+2]
					if c3 == '\'' || c3 == '$' {
						i += 2
						continue
					}
					if c3 == '\\' {
						if i+3 < n {
							i += 3
						} else {
							i += 2
						}
						continue
					}
				}
				stack = stack[:len(stack)-1]
				i++
				continue
			}
		}
	}
	return false
}

func staticBoolLit(e nixparse.Expr) (bool, bool) {
	u := nixparse.UnwrapParen(e)
	if isIdentNamed(u, "true") {
		return true, true
	}
	if isIdentNamed(u, "false") {
		return false, true
	}
	return false, false
}

// formatAsUpdateOperand formats an expression safely as an operand of `//`.
// In Nix, `//` binds looser than AppExpr/SelectExpr/UnaryExpr and tighter than `==`/`&&`/`||`/`if`/`let`/`with`/lambda.
func formatAsUpdateOperand(f *nixparse.File, e nixparse.Expr) string {
	raw := strings.TrimSpace(f.Slice(e.GetSpan()))
	switch x := e.(type) {
	case *nixparse.Ident, *nixparse.AttrSetExpr, *nixparse.ParenExpr, *nixparse.AppExpr:
		return raw
	case *nixparse.SelectExpr:
		if x.Default == nil {
			return raw
		}
		return "(" + raw + ")"
	default:
		return "(" + raw + ")"
	}
}

func formatListSlice(file *nixparse.File, elems []nixparse.Expr) string {
	if len(elems) == 0 {
		return "[ ]"
	}
	parts := make([]string, len(elems))
	for i, el := range elems {
		parts[i] = strings.TrimSpace(file.Slice(el.GetSpan()))
	}
	return "[ " + strings.Join(parts, " ") + " ]"
}

// isPlainASCII checks all bytes are printable ASCII (0x20..0x7e) so regex/JSON
// behavior is 100% locale-independent and identical across Nix versions.
func isPlainASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

type loopFrame struct {
	bound map[string]bool // callback parameters + any inner let/rec/lambda bindings inside this loop
}

func collectCallbackLambdaParams(e nixparse.Expr, maxParams int) (map[string]bool, bool) {
	u := nixparse.UnwrapParen(e)
	lam, ok := u.(*nixparse.LambdaExpr)
	if !ok {
		return nil, false
	}
	params := make(map[string]bool)
	cur := lam
	for depth := 0; depth < maxParams && cur != nil; depth++ {
		if cur.Param != "" && cur.Param != "_" {
			params[cur.Param] = true
		}
		for _, fm := range cur.Formals {
			if fm.Name != "" && fm.Name != "_" {
				params[fm.Name] = true
			}
		}
		next, ok := nixparse.UnwrapParen(cur.Body).(*nixparse.LambdaExpr)
		if !ok {
			break
		}
		cur = next
	}
	return params, true
}

func (a *analyzer) pushLoopLocals(names map[string]bool) {
	if len(a.loopFrames) == 0 || len(names) == 0 {
		return
	}
	top := a.loopFrames[len(a.loopFrames)-1]
	for k := range names {
		if k != "" && k != "_" {
			top.bound[k] = true
		}
	}
}

func (a *analyzer) isInsideLoopInvariantSpan(sp nixparse.Span) bool {
	for _, prev := range a.loopInvSpans {
		if sp.Start >= prev.Start && sp.End <= prev.End {
			return true
		}
	}
	return false
}

// maybeWrapLetOrIf wraps a `let ... in ...` or `if ... then ... else ...` expression in parens
// whenever its parent could bind tighter in Nix grammar.
func (a *analyzer) maybeWrapLetOrIf(replacement string) string {
	switch a.parent().(type) {
	case *nixparse.AppExpr, *nixparse.BinaryExpr, *nixparse.UnaryExpr,
		*nixparse.ListExpr, *nixparse.SelectExpr, *nixparse.HasAttrExpr:
		return "(" + replacement + ")"
	}
	return replacement
}

func isProvablyFlatListFn(fnExpr nixparse.Expr) bool {
	if cp, ok := nixparse.StaticCallPath(fnExpr); ok {
		switch shortFnName(cp) {
		case "attrNames", "stringToCharacters":
			return cp == shortFnName(cp) || strings.HasPrefix(cp, "builtins.") || strings.HasPrefix(cp, "lib.")
		}
	}
	if _, spArgs, ok := matchCall(fnExpr, "splitString"); ok && len(spArgs) == 1 {
		return true
	}
	if lam, ok := nixparse.UnwrapParen(fnExpr).(*nixparse.LambdaExpr); ok {
		if bodyList, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.ListExpr); ok && isProvablyFlatList(bodyList) {
			return true
		}
	}
	return false
}

func isProvablyNonNullExpr(e nixparse.Expr) bool {
	switch nixparse.UnwrapParen(e).(type) {
	case *nixparse.StringExpr, *nixparse.IntLit, *nixparse.FloatLit,
		*nixparse.ListExpr, *nixparse.AttrSetExpr, *nixparse.PathExpr, *nixparse.LambdaExpr:
		return true
	case *nixparse.Ident:
		id := nixparse.UnwrapParen(e).(*nixparse.Ident)
		return id.Name == "true" || id.Name == "false"
	}
	return false
}

func isPlainDisjointStaticAttrSet(e nixparse.Expr) (*nixparse.AttrSetExpr, bool) {
	as, ok := nixparse.UnwrapParen(e).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || as.Legacy || len(as.Bindings) == 0 {
		return nil, false
	}
	seen := make(map[string]bool, len(as.Bindings))
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic || ab.Path[0].Static == "" {
			return nil, false
		}
		if seen[ab.Path[0].Static] {
			return nil, false
		}
		seen[ab.Path[0].Static] = true
	}
	return as, true
}

// wrapBinaryReplacement wraps a replacement containing binary operators (`||`, `&&`, `+`)
// in parentheses whenever the parent expression has higher or conflicting precedence.
func (a *analyzer) wrapBinaryReplacement(repl string) string {
	switch a.parent().(type) {
	case *nixparse.AppExpr, *nixparse.SelectExpr, *nixparse.UnaryExpr,
		*nixparse.ListExpr, *nixparse.BinaryExpr, *nixparse.HasAttrExpr:
		return "(" + repl + ")"
	}
	return repl
}

func isCheapPureAtom(e nixparse.Expr) bool {
	switch u := nixparse.UnwrapParen(e).(type) {
	case *nixparse.Ident, *nixparse.IntLit, *nixparse.FloatLit:
		return true
	case *nixparse.StringExpr:
		_, ok := u.StaticString()
		return ok
	case *nixparse.SelectExpr:
		if u.Default != nil {
			return false
		}
		for _, seg := range u.Path {
			if seg.IsDynamic {
				return false
			}
		}
		return isCheapPureAtom(u.Target)
	}
	return false
}

func formatForBoolAnd(f *nixparse.File, e nixparse.Expr) string {
	u := nixparse.UnwrapParen(e)
	txt := strings.TrimSpace(f.Slice(u.GetSpan()))
	switch n := u.(type) {
	case *nixparse.BinaryExpr:
		if n.Op == nixparse.TokOrOr || n.Op == nixparse.TokArrow {
			return "(" + txt + ")"
		}
		return txt
	case *nixparse.IfExpr, *nixparse.LetExpr, *nixparse.WithExpr, *nixparse.AssertExpr, *nixparse.LambdaExpr:
		return "(" + txt + ")"
	}
	return txt
}

// isPureAtomOrSimpleSelect returns true for an Ident or a static field select
// rooted at an Ident without a default (e.g., `x`, `cfg.host`, `p.path`).
// Re-referencing such an expression in `if x == null then d else x` does not
// duplicate arbitrary computation because attrset selections are memoized thunks.
func isPureAtomOrSimpleSelect(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.Ident:
		return true
	case *nixparse.SelectExpr:
		if n.Default != nil {
			return false
		}
		for _, seg := range n.Path {
			if seg.IsDynamic {
				return false
			}
		}
		return isPureAtomOrSimpleSelect(n.Target)
	}
	return false
}

// libPrefixFor extracts the qualifier prefix (e.g., "lib.", "pkgs.lib.", "lib.attrsets.")
// from a function call path, or falls back to "lib." if `lib` is in scope.
func (a *analyzer) libPrefixFor(fnName string, subModule string) (string, bool) {
	if idx := strings.LastIndexByte(fnName, '.'); idx >= 0 {
		prefix := fnName[:idx+1]
		// If prefix is e.g. "lib.attrsets." and caller wants a function in another submodule (like hasInfix in strings),
		// normalize "lib.strings." -> "lib." when subModule doesn't match.
		if subModule != "" && strings.HasSuffix(prefix, "."+subModule+".") {
			return prefix, true
		}
		if strings.HasSuffix(prefix, ".attrsets.") || strings.HasSuffix(prefix, ".strings.") || strings.HasSuffix(prefix, ".lists.") || strings.HasSuffix(prefix, ".trivial.") {
			// Strip submodule to get "lib." or "pkgs.lib."
			trimmed := prefix[:len(prefix)-1]
			if j := strings.LastIndexByte(trimmed, '.'); j >= 0 {
				return trimmed[:j+1], true
			}
		}
		if prefix == "attrsets." || prefix == "strings." || prefix == "lists." || prefix == "trivial." {
			if subModule != "" && prefix == subModule+"." {
				return prefix, true
			}
			if a.inScope("lib") {
				return "lib.", true
			}
			return "", false
		}
		return prefix, true
	}
	if a.inScope("lib") {
		return "lib.", true
	}
	return "", false
}

// isParentListToAttrsOfMapAttrsToList returns true when `matlApp` is the direct argument
// of a `listToAttrs` call handled by PERF129, preventing overlapping edits from PERF030/PERF097.
func (a *analyzer) isParentListToAttrsOfMapAttrsToList(matlApp *nixparse.AppExpr) bool {
	pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr)
	if !ok {
		return false
	}
	_, ltaArgs, ok := matchCall(pApp, "listToAttrs")
	if !ok || len(ltaArgs) != 1 || nixparse.UnwrapParen(ltaArgs[0]) != matlApp {
		return false
	}
	_, mArgs := nixparse.FlattenApp(matlApp)
	if len(mArgs) != 2 {
		return false
	}
	_, _, _, _, _, ok = extractNameValueFromMapAttrsToList(mArgs[0])
	return ok
}

// isParentMapAttrsOfGenAttrs returns true when `nvpApp` is inside a `mapAttrs' ... (genAttrs ...)`
// handled by PERF133, so PERF057 does not emit an overlapping edit.
func (a *analyzer) isParentMapAttrsOfGenAttrs(mapPrimeApp *nixparse.AppExpr) bool {
	_, args := nixparse.FlattenApp(mapPrimeApp)
	if len(args) != 2 {
		return false
	}
	_, gaArgs, ok := matchCall(args[1], "genAttrs")
	return ok && len(gaArgs) == 2
}
