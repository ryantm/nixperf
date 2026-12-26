package nixparse

import (
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseCoreConstructs(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"int", `42`},
		{"float", `3.14e-2`},
		{"leading_dot_float", `.5`},
		{"ident_with_prime_and_dash", `foldl'-foo`},
		{"string_interp", `"hello ${if a then "b" else "${c}"} world"`},
		{"indented_string", "''\n  hello ''${not_interp} '''escaped''' ${real_interp} ''\\n\n''"},
		{"division_vs_path", `let a = 10; b = 2; in [ (a / b) a/b (a /b) ]`},
		{"dollar_in_string", `"$$foo $bar ${a} \${b}"`},
		{"paths", `[ ./. ../foo/bar.nix /nix/store/abc ~/test ./dir/${name}/default.nix <nixpkgs/lib> ]`},
		{"uri", `https://nixos.org/channels/nixpkgs-unstable`},
		{"lambdas", `a: { b, c ? 1, ... }@args: args2@{ d ? { x = 1; } }: a + b + c + d.x`},
		{"select_or", `a.b."c".${d} or e.f or 1`},
		{"has_attr", `a ? b.${c}."d"`},
		{"or_as_attr_and_arg", `let x = { or = 1; }; in f or x.or`},
		{"let_and_inherit", `let inherit a b; inherit (pkgs) hello "world" ${dyn}; x.y = 1; in x`},
		{"legacy_let", `let { body = x + 1; x = 2; }`},
		{"rec_attrset", `rec { a = 1; b = a + 2; }`},
		{"with_assert_if", `assert true; with pkgs; if a -> b || c && !d then e // f else g ++ h`},
		{"unary_neg_and_sub", `let x = -1; in x - -2 + (-3)`},
		{"comments", "# line\n/* block\n comment */ let a = 1; /* mid */ in a # tail\n"},
		{"empty_formal_lambda", `{}: 1`},
		{"ellipsis_only_lambda", `{ ... }: 1`},
		{"nested_braces_in_interp", `"${ { a = 1; }.a }"`},
		{"trailing_comma_formals", `{ a, b ? 1, }: a + b`},
		{"path_with_two_interps", `./a/${b}/${c}.nix`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := ParseBytes(tc.name+".nix", []byte(tc.src))
			if len(f.Errors) > 0 {
				t.Fatalf("parse errors for %q: %v", tc.src, f.Errors)
			}
			if f.Root == nil {
				t.Fatalf("nil root for %q", tc.src)
			}
		})
	}
}

func TestParseRealWorldCorpus(t *testing.T) {
	// Battle-test against real nix repos if present on this machine.
	dirs := []struct {
		path  string
		limit int
	}{
		{"/home/ryantm/p/nixarchy-eval-perf", 1000},
		{"/home/ryantm/p/nixpkgs/lib", 1000},
		{"/home/ryantm/p/nixpkgs/nixos/modules", 2000},
		{"/home/ryantm/p/nixpkgs/pkgs/top-level", 1000},
		{"/home/ryantm/p/nixpkgs/pkgs/development", 2000},
	}

	totalFiles := 0
	var failures []string

	for _, d := range dirs {
		if _, err := os.Stat(d.path); err != nil {
			continue
		}
		count := 0
		_ = filepath.WalkDir(d.path, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entry.IsDir() {
				name := entry.Name()
				if name == ".git" || name == "result" {
					return filepath.SkipDir
				}
				return nil
			}
			if filepath.Ext(path) != ".nix" {
				return nil
			}
			if count >= d.limit {
				return filepath.SkipAll
			}
			count++
			totalFiles++
			f, err := ParseFile(path)
			if err != nil {
				failures = append(failures, path+": read err: "+err.Error())
				return nil
			}
			if len(f.Errors) > 0 {
				failures = append(failures, path+": "+f.Errors[0].Error())
			}
			return nil
		})
	}

	if totalFiles == 0 {
		t.Skip("no local nix corpora found")
	}
	t.Logf("Parsed %d real-world .nix files with %d failures", totalFiles, len(failures))
	if len(failures) > 0 {
		maxShow := len(failures)
		if maxShow > 25 {
			maxShow = 25
		}
		for _, fail := range failures[:maxShow] {
			t.Errorf("parse failure: %s", fail)
		}
	}
}

func TestParseEdgeCasesAST(t *testing.T) {
	t.Run("double_dollar_in_strings", func(t *testing.T) {
		// In Nix, `$$` consumes both `$` as literals, so `$${foo}` is NOT interpolated,
		// while `$$${foo}` IS interpolated (two literal `$` followed by `${foo}`).
		staticCases := []string{
			`"$${foo}"`,
			`"$$$${foo}"`,
			`"\${foo}"`,
			`"\\$${foo}"`,
			`''$${foo}''`,
			`''$$$${foo}''`,
			`''a'''$${1}''`,
			`''a''\${1}''`,
			`''$${GITHUB_TOKEN:+" -u \":$GITHUB_TOKEN\""}''`,
		}
		for _, src := range staticCases {
			f := ParseBytes("test.nix", []byte(src))
			if len(f.Errors) > 0 {
				t.Fatalf("unexpected parse errors for %s: %v", src, f.Errors)
			}
			se, ok := f.Root.(*StringExpr)
			if !ok {
				t.Fatalf("%s: expected *StringExpr, got %T", src, f.Root)
			}
			if _, isStatic := se.StaticString(); !isStatic {
				t.Errorf("%s: expected static string (no interpolation), got parts=%+v", src, se.Parts)
			}
		}

		interpCases := []string{
			`"$$${foo}"`,
			`"$$$$${foo}"`,
			`"\\$$${foo}"`,
			`''$$${foo}''`,
			`''$$$$${foo}''`,
			`''''$${foo}''`,
			`''a''$${1}''`,
			`''a''\$${1}''`,
			`''a''''${1}''`,
		}
		for _, src := range interpCases {
			f := ParseBytes("test.nix", []byte(src))
			if len(f.Errors) > 0 {
				t.Fatalf("unexpected parse errors for %s: %v", src, f.Errors)
			}
			se, ok := f.Root.(*StringExpr)
			if !ok {
				t.Fatalf("%s: expected *StringExpr, got %T", src, f.Root)
			}
			if _, isStatic := se.StaticString(); isStatic {
				t.Errorf("%s: expected interpolated string, got static string", src)
			}
		}
	})

	t.Run("indented_string_escapes", func(t *testing.T) {
		valid := []string{
			`''''`,
			`'''''''`,
			`''$''`,
			`''$$''`,
			`''$$$''`,
			`''''$''`,
			`''''${x}''`,
			`'''''${x}''`,
			`''\''`,
			`''\'a''`,
			"''a''\\\n''",
			`''a''\'''`,
			`''a''\\''`,
			`''''''a''`,
			"''\r\n  hello\r\n''",
		}
		for _, src := range valid {
			f := ParseBytes("test.nix", []byte(src))
			if len(f.Errors) > 0 {
				t.Errorf("unexpected parse errors for %q: %v", src, f.Errors)
			}
			if _, ok := f.Root.(*StringExpr); !ok {
				t.Errorf("%q: expected *StringExpr, got %T", src, f.Root)
			}
		}
	})

	t.Run("float_and_int_literals", func(t *testing.T) {
		floats := []string{"0.5", ".5", "1.", "1.e5", "1.e+5", "1.e-5", "1.E5", "1.0e+5", ".5e5", ".5e-5", "0.0e5"}
		for _, src := range floats {
			f := ParseBytes("test.nix", []byte(src))
			if len(f.Errors) > 0 {
				t.Fatalf("unexpected parse errors for %q: %v", src, f.Errors)
			}
			fl, ok := f.Root.(*FloatLit)
			if !ok || fl.Raw != src {
				t.Errorf("%q: expected FloatLit(%q), got %T %+v", src, src, f.Root, f.Root)
			}
		}

		// 00.5 -> (00 .5)
		f := ParseBytes("test.nix", []byte("00.5"))
		if len(f.Errors) > 0 {
			t.Fatalf("00.5: %v", f.Errors)
		}
		app, ok := f.Root.(*AppExpr)
		if !ok {
			t.Fatalf("00.5: expected *AppExpr, got %T", f.Root)
		}
		if il, ok := app.Fn.(*IntLit); !ok || il.Raw != "00" {
			t.Errorf("00.5: expected Fn=IntLit(00), got %T %+v", app.Fn, app.Fn)
		}
		if fl, ok := app.Arg.(*FloatLit); !ok || fl.Raw != ".5" {
			t.Errorf("00.5: expected Arg=FloatLit(.5), got %T %+v", app.Arg, app.Arg)
		}

		// 0.e5 -> (0).e5
		f = ParseBytes("test.nix", []byte("0.e5"))
		if len(f.Errors) > 0 {
			t.Fatalf("0.e5: %v", f.Errors)
		}
		sel, ok := f.Root.(*SelectExpr)
		if !ok {
			t.Fatalf("0.e5: expected *SelectExpr, got %T", f.Root)
		}
		if il, ok := sel.Target.(*IntLit); !ok || il.Raw != "0" {
			t.Errorf("0.e5: expected Target=IntLit(0), got %T", sel.Target)
		}
		if len(sel.Path) != 1 || sel.Path[0].Static != "e5" {
			t.Errorf("0.e5: expected Path=[e5], got %+v", sel.Path)
		}

		// 1.a -> (1. a) and 1..2 -> (1. .2)
		for _, src := range []string{"1.a", "1..2", "1.2.3", "1.2e3.4", "1e-5"} {
			f := ParseBytes("test.nix", []byte(src))
			if len(f.Errors) > 0 {
				t.Errorf("%q: unexpected errors: %v", src, f.Errors)
			}
			if _, ok := f.Root.(*AppExpr); !ok {
				t.Errorf("%q: expected *AppExpr, got %T", src, f.Root)
			}
		}
	})

	t.Run("paths_and_search_paths", func(t *testing.T) {
		// ./a/${b}//c is a single interpolated PathExpr (NOT TokUpdate)
		f := ParseBytes("test.nix", []byte(`./a/${b}//c`))
		if len(f.Errors) > 0 {
			t.Fatalf("./a/${b}//c: %v", f.Errors)
		}
		if _, ok := f.Root.(*PathExpr); !ok {
			t.Errorf("./a/${b}//c: expected *PathExpr, got %T", f.Root)
		}

		// ./a/${b} // c IS BinaryExpr(TokUpdate, PathExpr, Ident)
		f = ParseBytes("test.nix", []byte(`./a/${b} // c`))
		if len(f.Errors) > 0 {
			t.Fatalf("./a/${b} // c: %v", f.Errors)
		}
		bin, ok := f.Root.(*BinaryExpr)
		if !ok || bin.Op != TokUpdate {
			t.Errorf("./a/${b} // c: expected BinaryExpr(//), got %T %+v", f.Root, f.Root)
		}

		for _, src := range []string{`./a+b`, `-1/2`, `+1/2`, `.5/2`, `a+b/c`, `~/${a}`, `~/a/${b}`, `<nixpkgs/lib>`, `<1/2>`} {
			f := ParseBytes("test.nix", []byte(src))
			if len(f.Errors) > 0 {
				t.Errorf("%q: unexpected errors: %v", src, f.Errors)
			}
		}
	})

	t.Run("or_keyword_and_select", func(t *testing.T) {
		// `[ f or ]` -> ListExpr([AppExpr(f, or)])
		f := ParseBytes("test.nix", []byte(`[ f or ]`))
		if len(f.Errors) > 0 {
			t.Fatalf("[ f or ]: %v", f.Errors)
		}
		lst, ok := f.Root.(*ListExpr)
		if !ok || len(lst.Elems) != 1 {
			t.Fatalf("[ f or ]: expected 1-elem ListExpr, got %T %+v", f.Root, f.Root)
		}
		app, ok := lst.Elems[0].(*AppExpr)
		if !ok {
			t.Fatalf("[ f or ]: expected AppExpr elem, got %T", lst.Elems[0])
		}
		if id, ok := app.Arg.(*Ident); !ok || id.Name != "or" {
			t.Errorf("[ f or ]: expected Arg=Ident(or), got %T %+v", app.Arg, app.Arg)
		}

		for _, src := range []string{
			`f or`, `f or 1`, `f a or`, `f a or b`, `[ f or 1 ]`,
			`a.or`, `a.or or 1`, `a.b or f or 1`, `a.b or c.d or e`,
			`{ or = 1; }`, `{ or.a = 1; }`, `let or = 1; in 1`, `a ? or`, `{ inherit or; }`, `{ inherit (x) or; }`,
		} {
			f := ParseBytes("test.nix", []byte(src))
			if len(f.Errors) > 0 {
				t.Errorf("%q: unexpected errors: %v", src, f.Errors)
			}
		}
	})

	t.Run("unary_and_binary_precedence", func(t *testing.T) {
		// `1 + !a + b` => 1 + (!(a + b))
		f := ParseBytes("test.nix", []byte(`1 + !a + b`))
		if len(f.Errors) > 0 {
			t.Fatalf("1 + !a + b: %v", f.Errors)
		}
		bin, ok := f.Root.(*BinaryExpr)
		if !ok || bin.Op != TokPlus {
			t.Fatalf("1 + !a + b: expected +, got %T", f.Root)
		}
		un, ok := bin.Right.(*UnaryExpr)
		if !ok || un.Op != TokNot {
			t.Fatalf("1 + !a + b: expected RHS UnaryExpr(!), got %T", bin.Right)
		}
		if inner, ok := un.Expr.(*BinaryExpr); !ok || inner.Op != TokPlus {
			t.Errorf("1 + !a + b: expected !(a + b), got %T", un.Expr)
		}

		// `-!a + b` => -(!(a + b))
		f = ParseBytes("test.nix", []byte(`-!a + b`))
		if len(f.Errors) > 0 {
			t.Fatalf("-!a + b: %v", f.Errors)
		}
		neg, ok := f.Root.(*UnaryExpr)
		if !ok || neg.Op != TokMinus {
			t.Fatalf("-!a + b: expected UnaryExpr(-), got %T", f.Root)
		}
		if notExpr, ok := neg.Expr.(*UnaryExpr); !ok || notExpr.Op != TokNot {
			t.Errorf("-!a + b: expected -(!(...)), got %T", neg.Expr)
		}

		// `!a == b` => (!a) == b
		f = ParseBytes("test.nix", []byte(`!a == b`))
		if len(f.Errors) > 0 {
			t.Fatalf("!a == b: %v", f.Errors)
		}
		if eq, ok := f.Root.(*BinaryExpr); !ok || eq.Op != TokEq {
			t.Errorf("!a == b: expected BinaryExpr(==), got %T", f.Root)
		}

		// `-a ? b` => (-a) ? b, while `!a ? b` => !(a ? b)
		f = ParseBytes("test.nix", []byte(`-a ? b`))
		if len(f.Errors) > 0 {
			t.Fatalf("-a ? b: %v", f.Errors)
		}
		if _, ok := f.Root.(*HasAttrExpr); !ok {
			t.Errorf("-a ? b: expected HasAttrExpr, got %T", f.Root)
		}
		f = ParseBytes("test.nix", []byte(`!a ? b`))
		if len(f.Errors) > 0 {
			t.Fatalf("!a ? b: %v", f.Errors)
		}
		if un, ok := f.Root.(*UnaryExpr); !ok || un.Op != TokNot {
			t.Errorf("!a ? b: expected UnaryExpr(!), got %T", f.Root)
		}

		for _, src := range []string{
			`1 + !a`, `1 * !a`, `a // !b`, `a ++ !b`, `!!a`, `!-a + b`,
			`1 < 2 == true`, `1 <= 2 != false`, `a ? b ? c`,
		} {
			f := ParseBytes("test.nix", []byte(src))
			if len(f.Errors) > 0 {
				t.Errorf("%q: unexpected errors: %v", src, f.Errors)
			}
		}
	})

	t.Run("formals_uri_unicode_comments", func(t *testing.T) {
		valid := []string{
			`{}@a: a`,
			`a@{}: a`,
			`a@{ ... }: a`,
			`{ ... }@a: a`,
			`{ a ? { b = 1; }, ... }@args: args`,
			`args@{ a ? "${ { x = 1; }.x }", ... }: args`,
			`x:(x + 1)`,
			`a_b:c`,
			`a'b:c`,
			`a:"b"`,
			`a:[1]`,
			`a:{b=1;}`,
			`a:b`,
			`http://example.com/a?b=1&c=2`,
			"# café 🚀\n\"café 🚀\" + ''café 🚀''",
			`/***/ 1`,
			`/**/ 1`,
			`/*/ */ 1`,
		}
		for _, src := range valid {
			f := ParseBytes("test.nix", []byte(src))
			if len(f.Errors) > 0 {
				t.Errorf("%q: unexpected errors: %v", src, f.Errors)
			}
		}
	})
}

func TestParseInvalidSyntax(t *testing.T) {
	invalid := []string{
		// Unterminated strings & indented strings
		`"unterminated`,
		`"a\"`,
		`'''`,
		`'''''`,
		`''''''`,
		`''$'''`,
		`''a''\''`,
		// Invalid numbers
		`0.`,
		`1.0e+`,
		// Trailing slashes in paths & invalid search paths
		`./a/`,
		`a/b/`,
		`~/`,
		`~/a/`,
		`/a/`,
		`./a//b`,
		`./a/*c*/`,
		`./a/${b}/`,
		`./a/${b}//`,
		`./a/${b}//<nixpkgs>`,
		`./a/${b}/*x*/`,
		`<a/>`,
		`</a/b>`,
		`<a//b>`,
		// Non-associative comparisons
		`1 == 2 == 3`,
		`1 != 2 == 3`,
		`1 < 2 < 3`,
		`1 <= 2 > 3`,
		// Invalid `or`
		`or`,
		`f or or`,
		`f or.a`,
		`a.b or or`,
		`{ or }: 1`,
		`{ or ? 1 }: 1`,
		`or: 1`,
		`or@{ a }: 1`,
		`{ a }@or: 1`,
		`[ or ]`,
		`let or = 1; in or`,
		// Invalid formals
		`{ a, ..., }: a`,
		`{ ..., }: 1`,
		`{ ..., a }: a`,
		`{ , }: 1`,
		`a@{ b }@c: a`,
		// Invalid operator / expr positions
		`a.b or -1`,
		`a.b or !true`,
		`a.b or if true then 1 else 2`,
		`1 + if true then 2 else 3`,
		`[ -1 ]`,
		// Comments & non-ASCII ident
		`/* unterminated`,
		`/*/`,
		`café`,
	}

	for _, src := range invalid {
		f := ParseBytes("invalid.nix", []byte(src))
		if len(f.Errors) == 0 {
			t.Errorf("expected parse error for invalid Nix %q, got none (root=%T)", src, f.Root)
		}
	}
}

func TestDifferentialAgainstNixAndIets(t *testing.T) {
	nixBin, errNix := exec.LookPath("nix-instantiate")
	ietsBin, errIets := exec.LookPath("iets")
	if errNix != nil && errIets != nil {
		t.Skip("neither nix-instantiate nor iets on PATH")
	}

	curated := []string{
		`"$${foo}"`, `"$$${foo}"`, `"$$$${foo}"`, `"$$$$${foo}"`, `"\${foo}"`, `"\\$${foo}"`,
		`''$${foo}''`, `''$$${foo}''`, `''$$$${foo}''`, `''$''`, `''''`, `'''`, `'''''`, `''''''`, `'''''''`,
		`''''$${x}''`, `''a'''$${1}''`, `''a''\$${1}''`, `''a''\${1}''`, `''a''\''`, `''a''\'''`,
		`0.5`, `.5`, `1.`, `0.`, `00.5`, `01.5`, `1.e-5`, `1.e+5`, `0.e5`, `1.a`, `1..2`, `1.0e+`,
		`./a+b`, `./a/`, `./a//b`, `./a // b`, `./a/${b}`, `./a/${b}//c`, `./a/${b}//<nixpkgs>`, `./a/${b}/`,
		`~/${a}`, `~/a`, `~/`, `<nixpkgs/lib>`, `<a/>`, `<a//b>`,
		`x:(x + 1)`, `a:b`, `a_b:c`, `a:''b''`, `a:"b"`,
		`or`, `f or`, `f or 1`, `f or or`, `f a or`, `[ f or ]`, `a.or`, `a.b or f or 1`,
		`{ or = 1; }`, `let or = 1; in 1`, `{ or }: 1`, `a ? or`,
		`{ a, }: a`, `{ a, ... }: a`, `{ a, ..., }: a`, `a@{ b }@c: a`, `{}@a: a`,
		`1 == 2 == 3`, `1 < 2 < 3`, `1 < 2 == true`,
		`1 + !a + b`, `-!a + b`, `!-a + b`, `!a == b`, `-a ? b`, `!a ? b`,
		`let { body = 1; }.body`, `rec { a = 1; }.a`, `1 + if true then 2 else 3`,
	}

	td := t.TempDir()
	for i, src := range curated {
		p := filepath.Join(td, fmt.Sprintf("c%03d.nix", i))
		if err := os.WriteFile(p, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
		np := ParseBytes(p, []byte(src))
		npOK := len(np.Errors) == 0

		if errNix == nil {
			out, err := exec.Command(nixBin, "--parse", p).CombinedOutput()
			s := string(out)
			nixOK := err == nil || (strings.Contains(s, "undefined variable") &&
				!strings.Contains(s, "syntax error") &&
				!strings.Contains(s, "unexpected") &&
				!strings.Contains(s, "path has a trailing slash"))
			if npOK != nixOK {
				t.Errorf("nix-instantiate mismatch for %q: nixparse=%v (errs=%v) nix=%v (out=%q)",
					src, npOK, np.Errors, nixOK, strings.Split(strings.TrimSpace(s), "\n")[0])
			}
		}

		if errIets == nil {
			_, err := exec.Command(ietsBin, "parse", "-q", p).CombinedOutput()
			ietsOK := err == nil
			if npOK != ietsOK {
				t.Errorf("iets parse mismatch for %q: nixparse=%v (errs=%v) iets=%v",
					src, npOK, np.Errors, ietsOK)
			}
		}
	}

	// Batch differential fuzz against `iets parse -q -` (500 deterministic expressions, <50ms)
	if errIets == nil {
		rng := rand.New(rand.NewSource(202604))
		atoms := []string{
			"a", "b", "1", "0.5", ".5", "1.", "1.e-5", "00.5", "0.",
			`"$${a}"`, `"$$${a}"`, `''$${a}''`, `''$$${a}''`, `''''`, `'''''`,
			`./a`, `./a/`, `./a/${b}`, `./a/${b}//c`, `./a/${b}/`, `<nixpkgs>`, `<a/>`,
			`a:b`, `or`, `{ a = 1; }`, `[ f or ]`, `{ a, ... }: a`, `{ a, ..., }: a`,
		}
		ops := []string{"+", "-", "*", "/", "//", "++", "==", "<", "&&", "||", "->", "?", ".", " or ", " ", " ! "}

		var files []string
		exprs := make([]string, 500)
		npOK := make([]bool, 500)
		for i := range exprs {
			n := 2 + rng.Intn(3)
			var sb strings.Builder
			if rng.Intn(4) == 0 {
				sb.WriteString("!")
			}
			sb.WriteString(atoms[rng.Intn(len(atoms))])
			for j := 1; j < n; j++ {
				sb.WriteString(ops[rng.Intn(len(ops))])
				sb.WriteString(atoms[rng.Intn(len(atoms))])
			}
			exprs[i] = sb.String()
			p := filepath.Join(td, fmt.Sprintf("f%04d.nix", i))
			_ = os.WriteFile(p, []byte(exprs[i]), 0644)
			files = append(files, p)
			f := ParseBytes(p, []byte(exprs[i]))
			npOK[i] = len(f.Errors) == 0 && f.Root != nil
		}

		cmd := exec.Command(ietsBin, "parse", "-q", "-")
		cmd.Stdin = strings.NewReader(strings.Join(files, "\n") + "\n")
		out, _ := cmd.CombinedOutput()
		ietsErr := map[string]bool{}
		for _, line := range strings.Split(string(out), "\n") {
			if idx := strings.Index(line, td); idx >= 0 {
				rest := line[idx:]
				if colon := strings.IndexByte(rest, ':'); colon > 0 {
					ietsErr[rest[:colon]] = true
				}
			}
		}

		for i, src := range exprs {
			iOK := !ietsErr[files[i]]
			if npOK[i] != iOK {
				t.Errorf("batch diff mismatch for %q: nixparse=%v iets=%v", src, npOK[i], iOK)
			}
		}
	}
}

func TestMalformedAndAdversarialNoPanic(t *testing.T) {
	// Deeply nested expressions must not overflow the stack or panic.
	deepCases := []string{
		strings.Repeat("(", 5000) + "1" + strings.Repeat(")", 5000),
		strings.Repeat("[", 5000) + "1" + strings.Repeat("]", 5000),
		strings.Repeat("{ a = ", 5000) + "1" + strings.Repeat("; }", 5000),
		strings.Repeat("!", 5000) + "a",
		strings.Repeat("-", 5000) + "1",
		strings.Repeat("a.b or ", 5000) + "1",
		strings.Repeat("let a = 1; in ", 5000) + "a",
		strings.Repeat(`"${`, 5000) + "a" + strings.Repeat(`}"`, 5000),
		// Deeply nested attrsets (tests O(1) isFormalLambda fast path)
		strings.Repeat("{ a = ", 1500) + "1" + strings.Repeat("; }", 1500),
	}
	for i, src := range deepCases {
		f := ParseBytes(fmt.Sprintf("deep%d.nix", i), []byte(src))
		if f == nil {
			t.Fatalf("deep%d: nil file", i)
		}
	}

	// Truncated prefixes of tricky constructs must never panic or hang.
	samples := []string{
		`{ a ? { x = 1; }, b ? "${c}", ... }@args: let x = ''$${FOO:+"bar"} ${a.x}''; in a.b or f or [ ./a/${b}/c <nixpkgs> ]`,
		`/* block */ rec { a."b".${c} = 1.e-5 + !d - -2; inherit (pkgs) hello "world"; }`,
	}
	for _, s := range samples {
		for cut := 0; cut <= len(s); cut++ {
			_ = ParseBytes("trunc.nix", []byte(s[:cut]))
		}
	}

	// Random byte soup including NUL, invalid UTF-8, quotes, braces, slashes.
	rng := rand.New(rand.NewSource(12345))
	alphabet := []byte("ab01.+-*/\"'$\\{}[]():;,=?@!<>#~\n\r\t \x00\xff\xfe")
	for i := 0; i < 500; i++ {
		n := rng.Intn(128)
		buf := make([]byte, n)
		for j := range buf {
			buf[j] = alphabet[rng.Intn(len(alphabet))]
		}
		_ = ParseBytes("soup.nix", buf)
	}
}

func BenchmarkParseNix(b *testing.B) {
	sample := []byte(`{ lib, stdenv, fetchFromGitHub, curl, jq, ... }@args:
let
  inherit (lib) optionalString concatMapStringsSep;
  version = "6.6.0";
  cfg = rec {
    a = 1.5e-2 + 42;
    b = ./dir/${version}/file.nix;
    c = args.foo or args.bar or [ "x" "$${LITERAL}" "$$${version}" ];
  };
in
stdenv.mkDerivation (finalAttrs: {
  pname = "bench-pkg";
  inherit version;
  src = fetchFromGitHub {
    owner = "example";
    repo = "bench";
    tag = "v${finalAttrs.version}";
    hash = "sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=";
  };
  installPhase = ''
    runHook preInstall
    NEW_VERSION=$(${lib.getExe curl} https://example.com/api $${TOKEN:+" -u \":$TOKEN\""} | ${lib.getExe jq} '.tag')
    echo '''quoted''' ''${escaped} ${cfg.b}
    runHook postInstall
  '';
  meta = {
    homepage = https://example.com/bench;
    platforms = lib.platforms.all;
  };
})
`)
	// Repeat into a ~30 KiB attrset to measure realistic throughput.
	var sb strings.Builder
	sb.WriteString("{\n")
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&sb, "  pkg%d = (%s);\n", i, sample)
	}
	sb.WriteString("}\n")
	src := []byte(sb.String())

	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f := ParseBytes("bench.nix", src)
		if len(f.Errors) > 0 {
			b.Fatalf("unexpected parse errors: %v", f.Errors)
		}
	}
}
