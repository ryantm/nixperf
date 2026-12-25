package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF219: Empty recursive attrset helpers:
//   - `lib.updateManyAttrsByPath [ ] s` -> `s`
//   - `lib.filterAttrsRecursive p { }` -> `{ }`
//   - `lib.mapAttrsRecursive f { }` -> `{ }`
//   - `lib.mapAttrsRecursiveCond c f { }` -> `{ }`
func (a *analyzer) checkEmptyRecursiveAttrsetOps(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	switch short {
	case "updateManyAttrsByPath":
		if len(args) != 2 {
			return
		}
		lst, ok := nixparse.UnwrapParen(args[0]).(*nixparse.ListExpr)
		if !ok || len(lst.Elems) != 0 {
			return
		}
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(args[1].GetSpan())))
		a.emit("PERF219", app.Span,
			fmt.Sprintf("`%s [ ] s` invokes pure-Nix recursive path-update scaffolding on an empty update list.", fnName),
			fmt.Sprintf("Replace directly with `%s`.", repl),
			&Fix{
				Title: "Remove no-op `updateManyAttrsByPath [ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case "filterAttrsRecursive", "mapAttrsRecursive":
		if len(args) != 2 || !isEmptyAttrSet(args[1]) {
			return
		}
		a.emit("PERF219", app.Span,
			fmt.Sprintf("`%s f { }` invokes pure-Nix recursive attrset traversal on an empty attrset only to return `{ }`.", fnName),
			"Replace directly with `{ }`.",
			&Fix{
				Title: fmt.Sprintf("Replace `%s` on `{ }` with `{ }`", short),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
			})
	case "mapAttrsRecursiveCond":
		if len(args) != 3 || !isEmptyAttrSet(args[2]) {
			return
		}
		a.emit("PERF219", app.Span,
			fmt.Sprintf("`%s cond f { }` invokes pure-Nix recursive attrset traversal on an empty attrset only to return `{ }`.", fnName),
			"Replace directly with `{ }`.",
			&Fix{
				Title: "Replace `mapAttrsRecursiveCond` on `{ }` with `{ }`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
			})
	}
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

func nixEscapeNixStringValue(s string) string {
	// Matches `lib.strings.escapeNixString`: `escape ["$"] (builtins.toJSON s)` for printable ASCII.
	var b strings.Builder
	b.Grow(len(s) + 4)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '$':
			b.WriteString(`\$`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

func isShellAlreadyEscaped(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == ',' || c == '.' || c == '_' || c == '+' || c == ':' || c == '@' || c == '%' || c == '/' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// PERF220: Static `lib.escapeShellArg` (when quoting is required across all nixpkgs versions),
// `lib.strings.escapeNixIdentifier`, and `lib.strings.escapeNixString` on constant ASCII strings.
func (a *analyzer) checkStaticEscapeHelpers(app *nixparse.AppExpr, fnName, short string, strArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := staticDoubleQuotedString(strArg)
	if !ok || !isPlainASCII(s) || len(s) > 128 {
		return
	}
	var out string
	switch short {
	case "escapeShellArg":
		// Skip already-escaped simple tokens because older nixpkgs wrapped them in single quotes
		// while newer nixpkgs leaves them unquoted; strings requiring quotes are 100% identical across all versions.
		if isShellAlreadyEscaped(s) {
			return
		}
		out = "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	case "escapeNixString":
		out = nixEscapeNixStringValue(s)
	case "escapeNixIdentifier":
		if isValidNixIdentifier(s) {
			out = s
		} else {
			out = nixEscapeNixStringValue(s)
		}
	default:
		return
	}
	repl := escapeNixString(out)
	a.emit("PERF220", app.Span,
		fmt.Sprintf("`%s` on a constant string literal runs regex/string escaping at evaluation time.", fnName),
		fmt.Sprintf("Replace with the precomputed string literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold constant `%s`", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func isValidNixIdentifier(s string) bool {
	if len(s) == 0 {
		return false
	}
	switch s {
	case "assert", "else", "if", "in", "inherit", "let", "or", "rec", "then", "with":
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

// PERF221: `lib.strings.sanitizeDerivationName` on a constant ASCII string literal.
func (a *analyzer) checkStaticSanitizeDerivationName(app *nixparse.AppExpr, fnName string, strArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := staticDoubleQuotedString(strArg)
	if !ok || !isPlainASCII(s) || len(s) > 256 {
		return
	}
	// Exact mirror of `nixpkgs/lib/strings.nix:sanitizeDerivationName`:
	// 1. Strip all leading `.`
	trimmed := strings.TrimLeft(s, ".")
	// 2. Replace any contiguous run of chars outside [A-Za-z0-9+._?=-] with "-"
	var b strings.Builder
	b.Grow(len(trimmed))
	inBad := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		okChar := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '+' || c == '.' || c == '_' || c == '?' || c == '=' || c == '-'
		if okChar {
			b.WriteByte(c)
			inBad = false
		} else if !inBad {
			b.WriteByte('-')
			inBad = true
		}
	}
	res := b.String()
	// 3. Truncate to last 207 chars
	if len(res) > 207 {
		res = res[len(res)-207:]
	}
	// 4. Empty -> "unknown"
	if res == "" {
		res = "unknown"
	}
	repl := escapeNixString(res)
	a.emit("PERF221", app.Span,
		fmt.Sprintf("`%s` on a constant string literal runs regex splitting and pipeline allocation at evaluation time.", fnName),
		fmt.Sprintf("Replace with the precomputed derivation name `%s`.", repl),
		&Fix{
			Title: "Fold constant `sanitizeDerivationName`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}
