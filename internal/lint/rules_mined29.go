package lint

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF207: Static `lib.showAttrPath [ "a" "b" "c" ]` -> `"a.b.c"`.
func (a *analyzer) checkStaticShowAttrPath(app *nixparse.AppExpr, fnName string, listArg nixparse.Expr) {
	if fnName == "showAttrPath" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) > 16 {
		return
	}
	if len(lst.Elems) == 0 {
		a.emit("PERF207", app.Span,
			fmt.Sprintf("`%s [ ]` invokes pure-Nix path formatting for an empty attribute path.", fnName),
			`Replace with `+"`\"\"`"+`.`,
			&Fix{
				Title: "Fold empty `lib.showAttrPath [ ]` to `\"\"`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: `""`}},
			})
		return
	}
	parts := make([]string, len(lst.Elems))
	for i, el := range lst.Elems {
		s, ok := staticDoubleQuotedString(el)
		if !ok {
			return
		}
		// Match `lib.strings.escapeNixIdentifier`: unquoted if valid non-keyword Nix ident, else Nix-quoted string.
		parts[i] = formatStaticAttrPath([]string{s})
	}
	repl := formatNixStringLit(strings.Join(parts, "."))
	a.emit("PERF207", app.Span,
		fmt.Sprintf("`%s` on a constant string list runs pure-Nix identifier escaping and joining at evaluation time.", fnName),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.showAttrPath` into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF208: Static `builtins.baseNameOf "/a/b/c.nix"` and `builtins.dirOf "/a/b/c.nix"`.
func (a *analyzer) checkStaticBaseNameOrDirOf(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := staticDoubleQuotedString(arg)
	if !ok || s == "" || !strings.ContainsRune(s, '/') || strings.HasSuffix(s, "/") || strings.Contains(s, "//") {
		return
	}
	var out string
	switch short {
	case "baseNameOf":
		idx := strings.LastIndexByte(s, '/')
		out = s[idx+1:]
	case "dirOf":
		idx := strings.LastIndexByte(s, '/')
		if idx == 0 {
			out = "/"
		} else {
			out = s[:idx]
		}
	default:
		return
	}
	_ = path.Base
	repl := formatNixStringLit(out)
	a.emit("PERF208", app.Span,
		fmt.Sprintf("`%s %q` invokes a string-slicing primop on a constant path string at evaluation time.", fnName, s),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `%s` into string literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF209: Static `builtins.toJSON` on simple constant literals (`{}`, `[]`, `true`, `false`, `null`, int)
// and `builtins.typeOf` on plain attrset/list literals (`{ ... }` -> `"set"`, `[ ... ]` -> `"list"`).
func (a *analyzer) checkStaticToJSONOrTypeOf(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	u := nixparse.UnwrapParen(arg)
	switch short {
	case "toJSON":
		var out string
		switch {
		case isEmptyAttrSet(u):
			out = "{}"
		case isEmptyList(u):
			out = "[]"
		case isIdentNamed(u, "true"):
			out = "true"
		case isIdentNamed(u, "false"):
			out = "false"
		case isIdentNamed(u, "null"):
			out = "null"
		default:
			if n, ok := extractSignedIntLit(u); ok {
				out = strconv.FormatInt(n, 10)
			} else {
				return
			}
		}
		repl := formatNixStringLit(out)
		a.emit("PERF209", app.Span,
			fmt.Sprintf("`%s` on a trivial constant literal invokes JSON serialization and allocates a string at eval time.", fnName),
			fmt.Sprintf("Replace with constant literal `%s`.", repl),
			&Fix{
				Title: "Fold trivial `builtins.toJSON` into string literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case "typeOf":
		var out string
		switch e := u.(type) {
		case *nixparse.AttrSetExpr:
			if e.Rec {
				return
			}
			out = "set"
		case *nixparse.ListExpr:
			out = "list"
		default:
			return
		}
		repl := formatNixStringLit(out)
		a.emit("PERF209", app.Span,
			fmt.Sprintf("`%s` on a literal `%s` allocates the literal container just to return `%s`.", fnName, out, repl),
			fmt.Sprintf("Replace with constant `%s`.", repl),
			&Fix{
				Title: "Fold `builtins.typeOf` on container literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF210: Unlocked remote `builtins.getFlake` and `builtins.trace` / `lib.traceVal*` inside traversal loops.
func (a *analyzer) checkUnpinnedGetFlake(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	s, ok := staticDoubleQuotedString(arg)
	if !ok {
		return
	}
	isRemote := strings.HasPrefix(s, "github:") ||
		strings.HasPrefix(s, "gitlab:") ||
		strings.HasPrefix(s, "sourcehut:") ||
		strings.HasPrefix(s, "git+http://") ||
		strings.HasPrefix(s, "git+https://") ||
		strings.HasPrefix(s, "https://") ||
		strings.HasPrefix(s, "http://") ||
		strings.HasPrefix(s, "flake:")
	if !isRemote {
		return
	}
	if strings.Contains(s, "rev=") || strings.Contains(s, "narHash=") {
		return
	}
	a.emit("PERF210", app.Span,
		fmt.Sprintf("`%s %q` fetches an unpinned remote flake during evaluation, bypassing `flake.lock` and eval caching.", fnName, s),
		"Pass the flake as a pinned `inputs` entry in `flake.nix`, or include an immutable `?rev=...&narHash=...` lock parameter.",
		nil)
}

func (a *analyzer) checkTraceInLoop(app *nixparse.AppExpr, fnName string) {
	if a.loopDepth == 0 {
		return
	}
	a.emit("PERF210", app.Span,
		fmt.Sprintf("`%s` inside a traversal loop forces eager debug formatting and stderr I/O on every iteration.", fnName),
		"Remove debug trace calls from hot loops or guard them outside the traversal.",
		nil)
}
