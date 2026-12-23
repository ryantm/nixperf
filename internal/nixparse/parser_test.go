package nixparse

import (
	"io/fs"
	"os"
	"path/filepath"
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
