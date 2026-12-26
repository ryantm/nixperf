package lint

// Derivation & package build rules: overrides, build flags, drv names, wrapProgram, and isDerivation.

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF169: Chained `(pkg.overrideAttrs ...).overrideAttrs ...` or `(pkg.override ...).override ...`.
func (a *analyzer) checkChainedPackageOverride(app *nixparse.AppExpr, sel *nixparse.SelectExpr, method string) {
	// Only report on the outermost call in a chain.
	if pSel, ok := a.enclosingNonParenParent().(*nixparse.SelectExpr); ok && len(pSel.Path) == 1 && !pSel.Path[0].IsDynamic {
		if pSel.Path[0].Static == method && nixparse.UnwrapParen(pSel.Target) == app {
			return
		}
	}
	innerApp, ok := nixparse.UnwrapParen(sel.Target).(*nixparse.AppExpr)
	if !ok {
		return
	}
	innerFn, innerArgs := nixparse.FlattenApp(innerApp)
	if len(innerArgs) < 1 {
		return
	}
	innerSel, ok := nixparse.UnwrapParen(innerFn).(*nixparse.SelectExpr)
	if !ok || len(innerSel.Path) == 0 {
		return
	}
	lastSeg := innerSel.Path[len(innerSel.Path)-1]
	if lastSeg.IsDynamic || lastSeg.Static != method {
		return
	}
	a.emit("PERF169", app.Span,
		fmt.Sprintf("Chained `.%s` calls evaluate the derivation and its hooks multiple times, allocating redundant intermediate derivations.", method),
		fmt.Sprintf("Combine the chained `.%s` calls into a single `.%s` call.", method, method),
		nil)
}

// PERF191: Static-argument build flag helpers (`lib.cmakeBool`, `lib.cmakeFeature`, `lib.mesonBool`,
// `lib.mesonEnable`, `lib.mesonOption`, `lib.enableFeature`, `lib.enableFeatureAs`, `lib.withFeature`, `lib.withFeatureAs`).
func (a *analyzer) checkStaticBuildFlagHelper(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	var out string
	switch short {
	case "cmakeBool":
		if len(args) != 2 {
			return
		}
		feat, ok1 := staticDoubleQuotedString(args[0])
		b, ok2 := staticBoolLit(args[1])
		if !ok1 || !ok2 {
			return
		}
		if b {
			out = "-D" + feat + ":BOOL=TRUE"
		} else {
			out = "-D" + feat + ":BOOL=FALSE"
		}
	case "cmakeFeature":
		if len(args) != 2 {
			return
		}
		feat, ok1 := staticDoubleQuotedString(args[0])
		val, ok2 := staticDoubleQuotedString(args[1])
		if !ok1 || !ok2 {
			return
		}
		out = "-D" + feat + ":STRING=" + val
	case "mesonBool":
		if len(args) != 2 {
			return
		}
		feat, ok1 := staticDoubleQuotedString(args[0])
		b, ok2 := staticBoolLit(args[1])
		if !ok1 || !ok2 {
			return
		}
		if b {
			out = "-D" + feat + "=true"
		} else {
			out = "-D" + feat + "=false"
		}
	case "mesonEnable":
		if len(args) != 2 {
			return
		}
		feat, ok1 := staticDoubleQuotedString(args[0])
		b, ok2 := staticBoolLit(args[1])
		if !ok1 || !ok2 {
			return
		}
		if b {
			out = "-D" + feat + "=enabled"
		} else {
			out = "-D" + feat + "=disabled"
		}
	case "mesonOption":
		if len(args) != 2 {
			return
		}
		feat, ok1 := staticDoubleQuotedString(args[0])
		val, ok2 := staticDoubleQuotedString(args[1])
		if !ok1 || !ok2 {
			return
		}
		out = "-D" + feat + "=" + val
	case "enableFeature":
		if len(args) != 2 {
			return
		}
		b, ok1 := staticBoolLit(args[0])
		feat, ok2 := staticDoubleQuotedString(args[1])
		if !ok1 || !ok2 {
			return
		}
		if b {
			out = "--enable-" + feat
		} else {
			out = "--disable-" + feat
		}
	case "withFeature":
		if len(args) != 2 {
			return
		}
		b, ok1 := staticBoolLit(args[0])
		feat, ok2 := staticDoubleQuotedString(args[1])
		if !ok1 || !ok2 {
			return
		}
		if b {
			out = "--with-" + feat
		} else {
			out = "--without-" + feat
		}
	case "enableFeatureAs":
		if len(args) != 3 {
			return
		}
		b, ok1 := staticBoolLit(args[0])
		feat, ok2 := staticDoubleQuotedString(args[1])
		val, ok3 := staticDoubleQuotedString(args[2])
		if !ok1 || !ok2 || !ok3 {
			return
		}
		if b {
			out = "--enable-" + feat + "=" + val
		} else {
			out = "--disable-" + feat
		}
	case "withFeatureAs":
		if len(args) != 3 {
			return
		}
		b, ok1 := staticBoolLit(args[0])
		feat, ok2 := staticDoubleQuotedString(args[1])
		val, ok3 := staticDoubleQuotedString(args[2])
		if !ok1 || !ok2 || !ok3 {
			return
		}
		if b {
			out = "--with-" + feat + "=" + val
		} else {
			out = "--without-" + feat
		}
	default:
		return
	}
	repl := escapeNixString(out)
	a.emit("PERF191", app.Span,
		fmt.Sprintf("`%s` with constant literal arguments evaluates pure-Nix assertions and string formatting at eval time.", fnName),
		fmt.Sprintf("Replace with constant flag literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold constant `%s` call into string literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF194: Static `lib.getName "pkg-1.2.3"` and `lib.getVersion "pkg-1.2.3"` on constant string literals.
// Uses exact C++ Nix `builtins.parseDrvName` split rule: first `-` followed by a non-letter (restricted here to ASCII digit).
func parseStaticDrvNameSimple(s string) (name, version string, ok bool) {
	if s == "" {
		return "", "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7e {
			return "", "", false
		}
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '-' && i+1 < len(s) {
			next := s[i+1]
			isLetter := (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z')
			if !isLetter {
				// Be extra conservative: only fold when next char is an ASCII digit so we match parseDrvName identically.
				if next < '0' || next > '9' {
					return "", "", false
				}
				return s[:i], s[i+1:], true
			}
		}
	}
	return s, "", true
}

func (a *analyzer) checkStaticGetNameOrVersion(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := staticDoubleQuotedString(arg)
	if !ok {
		return
	}
	name, ver, ok := parseStaticDrvNameSimple(s)
	if !ok {
		return
	}
	val := name
	if short == "getVersion" {
		val = ver
	}
	repl := escapeNixString(val)
	a.emit("PERF194", app.Span,
		fmt.Sprintf("`%s %q` invokes `builtins.parseDrvName` on a constant string literal at evaluation time.", fnName, s),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `%s` into string literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF202: Deprecated `lib.overrideDerivation` and no-op `pkg.override { }` / `pkg.overrideAttrs { }` / `pkg.overrideAttrs (_: { })`.
func (a *analyzer) checkDeprecatedOverrideDerivationOrNoop(app *nixparse.AppExpr, fn nixparse.Expr, fnName string, args []nixparse.Expr) {
	if len(args) == 2 && (fnName == "lib.overrideDerivation" || fnName == "pkgs.lib.overrideDerivation" || (fnName == "overrideDerivation" && a.withDepth > 0)) {
		a.emit("PERF202", app.Span,
			"`lib.overrideDerivation` forces `drv.drvAttrs`, breaks `finalAttrs`, and duplicates derivation evaluation.",
			"Use `drv.overrideAttrs (finalAttrs: previousAttrs: { ... })` instead.",
			nil)
		return
	}
	sel, ok := nixparse.UnwrapParen(fn).(*nixparse.SelectExpr)
	if !ok || len(sel.Path) == 0 || sel.Path[len(sel.Path)-1].IsDynamic || len(args) != 1 {
		return
	}
	last := sel.Path[len(sel.Path)-1].Static
	if last == "override" && isEmptyAttrSet(args[0]) {
		a.emit("PERF202", app.Span,
			"`.override { }` re-evaluates `callPackage` and `mkDerivation` from scratch with zero overridden arguments.",
			"Remove the no-op `.override { }` call unless intentionally forcing a fresh evaluation scope.",
			nil)
		return
	}
	if last == "overrideAttrs" {
		if isEmptyAttrSet(args[0]) {
			a.emit("PERF202", app.Span,
				"`.overrideAttrs { }` re-evaluates `mkDerivation` and its setup hooks with zero attribute changes.",
				"Remove the no-op `.overrideAttrs { }` call.",
				nil)
			return
		}
		if lam, ok := nixparse.UnwrapParen(args[0]).(*nixparse.LambdaExpr); ok && lam.Formals == nil {
			body := nixparse.UnwrapParen(lam.Body)
			if isEmptyAttrSet(body) {
				a.emit("PERF202", app.Span,
					"`.overrideAttrs (_: { })` re-evaluates `mkDerivation` and its setup hooks with zero attribute changes.",
					"Remove the no-op `.overrideAttrs` call.",
					nil)
				return
			}
			if lam2, ok := body.(*nixparse.LambdaExpr); ok && lam2.Formals == nil && isEmptyAttrSet(nixparse.UnwrapParen(lam2.Body)) {
				a.emit("PERF202", app.Span,
					"`.overrideAttrs (_: _: { })` re-evaluates `mkDerivation` and its setup hooks with zero attribute changes.",
					"Remove the no-op `.overrideAttrs` call.",
					nil)
			}
		}
	}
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

var wrapPrefixRe = regexp.MustCompile(`--(?:prefix|suffix)\s+([A-Za-z_][A-Za-z0-9_]*)`)
var wrapCmdSplitRe = regexp.MustCompile(`\b(?:wrapProgram|makeWrapper)\b`)

// PERF123: `wrapProgram` / `makeWrapper` with >=4 repeated `--prefix`/`--suffix` on the same env var (NixOS/nixpkgs#225871).
func (a *analyzer) checkWrapProgramRepeatedPrefix(s *nixparse.StringExpr) {
	raw := a.file.Slice(s.Span)
	if !strings.Contains(raw, "wrapProgram") && !strings.Contains(raw, "makeWrapper") {
		return
	}
	if !strings.Contains(raw, "--prefix") && !strings.Contains(raw, "--suffix") {
		return
	}
	// Count repeated `--prefix`/`--suffix VAR` per individual `wrapProgram`/`makeWrapper` invocation,
	// joining backslash-newline line continuations within each command.
	segments := wrapCmdSplitRe.Split(raw, -1)
	if len(segments) < 2 {
		return
	}
	maxVar := ""
	maxCnt := 0
	for _, seg := range segments[1:] {
		// Join shell line continuations (`\` + optional spaces + `\n`) so a single wrapped command stays on one line.
		joined := strings.ReplaceAll(seg, "\\\n", " ")
		if nl := strings.IndexByte(joined, '\n'); nl >= 0 {
			joined = joined[:nl]
		}
		if semi := strings.IndexByte(joined, ';'); semi >= 0 {
			joined = joined[:semi]
		}
		matches := wrapPrefixRe.FindAllStringSubmatch(joined, -1)
		if len(matches) < 4 {
			continue
		}
		counts := make(map[string]int)
		for _, m := range matches {
			v := m[1]
			counts[v]++
			if counts[v] > maxCnt {
				maxCnt = counts[v]
				maxVar = v
			}
		}
	}
	if maxCnt >= 4 {
		a.emit("PERF123", s.Span,
			fmt.Sprintf("`wrapProgram`/`makeWrapper` repeats `--prefix`/`--suffix %s` %d times, generating quadratic shell-string wrapper overhead on every program launch (NixOS/nixpkgs#225871).", maxVar, maxCnt),
			fmt.Sprintf("Pre-concatenate paths once with `lib.makeBinPath` / `lib.makeSearchPath` and pass a single `--prefix %s` flag.", maxVar),
			nil)
	}
}

// PERF131: `lib.isDerivation x` inside a traversal loop -> `(x.type or null) == "derivation"`.
func (a *analyzer) checkLibIsDerivationInLoop(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if a.loopDepth == 0 {
		return
	}
	if fnName == "isDerivation" && a.withDepth == 0 {
		return
	}
	target := formatAsSelectTarget(a.file, arg)
	repl := a.maybeWrapExpr(fmt.Sprintf(`(%s.type or null) == "derivation"`, target))
	a.emit("PERF131", app.Span,
		"`lib.isDerivation` inside a traversal loop adds a pure-Nix function call and `Env` frame on every element.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Inline `lib.isDerivation` as `(x.type or null) == \"derivation\"`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}
