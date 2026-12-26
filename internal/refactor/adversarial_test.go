package refactor

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func TestAdversarialCaptureAvoidancePERF112(t *testing.T) {
	cases := []struct {
		name        string
		src         string
		mustNotHave []string // hoisted strings or fragments that must NOT appear
		wantChanges int      // -1 means don't assert exact count, >=0 means assert exact count
	}{
		{
			name: "shadowed_lib_callback_param",
			src: `{ lib, xs }:
map (lib: lib.toLower "a" + lib.toUpper "b") xs
`,
			wantChanges: 0,
		},
		{
			name: "shadowed_lib_formal_param",
			src: `{ lib, xs }:
map ({ lib, val }: lib.toLower val + lib.toUpper val) xs
`,
			wantChanges: 0,
		},
		{
			name: "shadowed_lib_inner_let",
			src: `{ lib, xs }:
map (x:
  let
    lib = { toLower = s: s; toUpper = s: s; };
  in
  lib.toLower x + lib.toUpper x
) xs
`,
			wantChanges: 0,
		},
		{
			name: "shadowed_lib_inner_rec",
			src: `{ lib, xs }:
map (x: rec {
  lib = { toLower = s: s; toUpper = s: s; };
  a = lib.toLower x;
  b = lib.toUpper x;
}) xs
`,
			wantChanges: 0,
		},
		{
			name: "shadowed_callback_param_matches_leaf",
			src: `{ lib, xs }:
map (toLower: lib.toLower toLower + lib.toUpper toLower) xs
`,
			mustNotHave: []string{"inherit (lib) toLower"},
			wantChanges: 0,
		},
		{
			name: "inner_let_shadows_leaf_name",
			src: `{ lib, xs }:
map (x:
  let toLower = s: "local:" + s; in
  (lib.toLower x) + (toLower x) + (lib.toUpper x)
) xs
`,
			mustNotHave: []string{"toLower"},
			wantChanges: 0,
		},
		{
			name: "inner_rec_shadows_leaf_name",
			src: `{ lib, xs }:
map (x: rec {
  toLower = "rec-field";
  a = lib.toLower x;
  b = lib.toUpper x;
}) xs
`,
			wantChanges: 0,
		},
		{
			name: "inner_with_blocks_hoisting",
			src: `{ lib, xs, env }:
map (x:
  with env;
  lib.toLower x + lib.toUpper x
) xs
`,
			wantChanges: 0,
		},
		{
			name: "free_var_in_with_prevents_capture",
			src: `{ lib, xs, env }:
with env;
map (x: (lib.toLower x) + (lib.toUpper x) + (toLower x)) xs
`,
			wantChanges: 0,
		},
		{
			name: "cross_module_leaf_collision_head",
			src: `{ lib, xs }:
map (x: {
  a = lib.lists.head x;
  b = lib.strings.head x;
}) xs
`,
			wantChanges: 0,
		},
		{
			name: "cross_module_collision_with_other_safe_leaves",
			src: `{ lib, xs }:
map (x: {
  a = lib.lists.head x;
  b = lib.strings.head x;
  c = lib.strings.toLower x;
  d = lib.strings.toUpper x;
}) xs
`,
			mustNotHave: []string{"inherit (lib.lists) head", "inherit (lib.strings) head"},
			wantChanges: 1,
		},
		{
			name: "enclosing_let_free_var_prevents_unsafe_merge",
			src: `{ lib, xs, env }:
with env;
let
  other = toLower "keep-with";
in
map (x: lib.toLower x + lib.toUpper x) xs
`,
			// Cannot merge `inherit (lib) toLower` into outer let because `other` references `toLower` from `with env;`.
			// Wrapping `map` itself in a new inner `let` IS safe because `other` is outside `map`.
			wantChanges: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, changes, err := RefactorSource("test.nix", []byte(tc.src))
			if err != nil {
				t.Fatalf("RefactorSource error: %v", err)
			}
			parsed := nixparse.ParseBytes("test.nix", out)
			if len(parsed.Errors) > 0 {
				t.Fatalf("refactored output failed to parse: %v\n%s", parsed.Errors, string(out))
			}
			if tc.wantChanges >= 0 && len(changes) != tc.wantChanges {
				t.Fatalf("expected %d changes, got %d (%+v)\nout:\n%s", tc.wantChanges, len(changes), changes, string(out))
			}
			for _, bad := range tc.mustNotHave {
				if strings.Contains(string(out), bad) && len(changes) > 0 {
					t.Fatalf("output must not contain %q:\n%s", bad, string(out))
				}
			}
			// Idempotence check on every case!
			out2, changes2, err := RefactorSource("test.nix", out)
			if err != nil {
				t.Fatalf("second RefactorSource error: %v", err)
			}
			if len(changes2) != 0 || string(out2) != string(out) {
				t.Fatalf("RefactorSource is NOT idempotent on %s:\npass2 changes: %+v\npass1:\n%s\npass2:\n%s",
					tc.name, changes2, string(out), string(out2))
			}
		})
	}
}

func TestAdversarialCaptureAvoidancePERF228AndPERF229(t *testing.T) {
	cases := []struct {
		name        string
		src         string
		wantChanges int
	}{
		{
			name: "perf228_depends_on_loop_param_not_hoisted",
			src: `{ lib, xs }:
map (x: lib.splitString "," x) xs
`,
			wantChanges: 0,
		},
		{
			name: "perf228_depends_on_inner_let_not_hoisted",
			src: `{ lib, xs }:
map (x:
  let s = x + ",b"; in
  lib.splitString "," s
) xs
`,
			wantChanges: 0,
		},
		{
			name: "perf228_shadowed_callee_in_inner_rec_not_hoisted",
			src: `{ lib, xs, raw }:
map (x: rec {
  builtins = { fromJSON = s: x; };
  v = builtins.fromJSON raw;
}) xs
`,
			wantChanges: 0,
		},
		{
			name: "perf228_inside_inner_with_not_hoisted",
			src: `{ lib, xs, env }:
map (x: with env; lib.splitString "," raw) xs
`,
			wantChanges: 0,
		},
		{
			name: "perf228_existing_hoisted_name_collision_avoids_capture",
			src: `{ lib, xs, s }:
let
  __hoisted = "outer-val";
in
map (x: (lib.splitString "," s) ++ [ __hoisted x ]) xs
`,
			wantChanges: 1,
		},
		{
			name: "perf229_rec_self_bound_not_consolidated",
			src: `{ raw }:
rec {
  local = raw;
  a = builtins.fromJSON local;
  b = builtins.fromJSON local;
}
`,
			wantChanges: 0,
		},
		{
			name: "perf229_inner_with_not_consolidated",
			src: `{ env }:
{
  a = with env; builtins.fromJSON raw;
  b = with env; builtins.fromJSON raw;
}
`,
			wantChanges: 0,
		},
		{
			name: "perf229_existing_parsedData_name_avoids_capture",
			src: `{ raw }:
let
  parsedData = "keep-me";
in
{
  keep = parsedData;
  a = (builtins.fromJSON raw).a;
  b = (builtins.fromJSON raw).b;
}
`,
			wantChanges: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, changes, err := RefactorSource("test.nix", []byte(tc.src))
			if err != nil {
				t.Fatalf("RefactorSource error: %v", err)
			}
			if len(changes) != tc.wantChanges {
				t.Fatalf("expected %d changes, got %d (%+v)\nout:\n%s", tc.wantChanges, len(changes), changes, string(out))
			}
			if parsed := nixparse.ParseBytes("test.nix", out); len(parsed.Errors) > 0 {
				t.Fatalf("parse errors after refactor: %v\n%s", parsed.Errors, string(out))
			}
			// Idempotence!
			out2, changes2, err := RefactorSource("test.nix", out)
			if err != nil || len(changes2) != 0 || string(out2) != string(out) {
				t.Fatalf("not idempotent on %s: changes2=%+v err=%v", tc.name, changes2, err)
			}
		})
	}
}

func TestAdversarialCommentsMultilineAndParenthesization(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "line_and_block_comments_in_let_and_callback",
			src: `{ lib, xs, s }:
let
  # leading comment
  prefix = "p:"; # trailing inline comment
in
/* block comment before map */
map (x:
  # inside callback
  let v = prefix + x; in
  (lib.toLower v) + (lib.toUpper v) + /* mid */ builtins.head (lib.splitString "," s)
) xs
`,
		},
		{
			name: "multiline_invariant_call_with_comments",
			src: `{ lib, xs, raw }:
map (x:
  (builtins.fromJSON # parse JSON
    raw).a + x
) xs
`,
		},
		{
			name: "parenthesized_arg_to_function",
			src: `{ lib, xs, f, s }:
map (x: f (lib.splitString "," s) x) xs
`,
		},
		{
			name: "no_space_before_paren",
			src: `{ lib, xs, f, s }:
map (x: f(lib.splitString "," s) x) xs
`,
		},
		{
			name: "unary_not_before_paren",
			src: `{ raw }:
{
  a = !(builtins.fromJSON raw);
  b = !(builtins.fromJSON raw);
}
`,
		},
		{
			name: "empty_let_with_comment",
			src: `{ lib, xs }:
let # empty let comment
in
map (x: lib.toLower x + lib.toUpper x) xs
`,
		},
		{
			name: "combined_all_three_transforms_idempotent",
			src: `{ lib, xs, raw, sep }:
{
  mapped = map (x:
    (lib.toLower x)
    + (lib.toUpper x)
    + (builtins.head (lib.splitString sep raw))
  ) xs;
  p1 = (builtins.fromJSON raw).a;
  p2 = (builtins.fromJSON raw).b;
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, changes, err := RefactorSource("test.nix", []byte(tc.src))
			if err != nil {
				t.Fatalf("RefactorSource error: %v", err)
			}
			if len(changes) == 0 {
				t.Fatalf("expected at least 1 change for %s", tc.name)
			}
			if parsed := nixparse.ParseBytes("test.nix", out); len(parsed.Errors) > 0 {
				t.Fatalf("parse error on refactored %s: %v\nout:\n%s", tc.name, parsed.Errors, string(out))
			}
			// Strict idempotence check: pass 2 must produce 0 changes and identical bytes.
			out2, changes2, err := RefactorSource("test.nix", out)
			if err != nil {
				t.Fatalf("pass 2 error: %v", err)
			}
			if len(changes2) != 0 || !bytes.Equal(out, out2) {
				t.Fatalf("pass 2 not idempotent for %s: changes2=%+v\npass1:\n%s\npass2:\n%s",
					tc.name, changes2, string(out), string(out2))
			}
		})
	}
}

// TestAdversarialParenthesizationTokenMergeAfterCloseParen checks that stripping parens
// in replacementSpanForIdent NEVER merges the replacement identifier with a following token
// (e.g. `[(builtins.fromJSON raw)y]` -> `[parsedDatay]` or `(builtins.fromJSON raw)-1` -> `parsedData-1`).
func TestAdversarialParenthesizationTokenMergeAfterCloseParen(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		badTokens []string
	}{
		{
			name: "list_elem_paren_followed_by_ident_no_space",
			src: `let raw = "1"; y = 2; in {
  a = [(builtins.fromJSON raw)y];
  b = [(builtins.fromJSON raw)y];
}
`,
			badTokens: []string{"parsedDatay"},
		},
		{
			name: "paren_followed_by_minus_no_space_nix_ident_merge",
			src: `let raw = "10"; in {
  a = (builtins.fromJSON raw)-1;
  b = (builtins.fromJSON raw)-1;
}
`,
			badTokens: []string{"parsedData-1"},
		},
		{
			name: "perf228_list_elem_paren_followed_by_ident_no_space",
			src: `{ lib, xs, s, y }:
map (x: [(lib.splitString "," s)y]) xs
`,
			badTokens: []string{"__hoistedy"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, changes, err := RefactorSource("test.nix", []byte(tc.src))
			if err != nil {
				t.Fatalf("RefactorSource error: %v", err)
			}
			if len(changes) == 0 {
				t.Fatalf("expected refactor to trigger on %s", tc.name)
			}
			for _, bad := range tc.badTokens {
				if strings.Contains(string(out), bad) {
					t.Errorf("BUG in replacementSpanForIdent: stripping parens merged replacement ident with following token %q:\n%s",
						bad, string(out))
				}
			}
		})
	}
}

func TestAdversarialFlakeLockAndNeverMutatesFlakeFiles(t *testing.T) {
	// 1. Malformed JSON, empty nodes, missing root node.
	badLocks := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"malformed_json", `{"nodes": {`},
		{"empty_nodes", `{"version": 7, "root": "root", "nodes": {}}`},
		{"missing_root_node", `{"version": 7, "root": "missing", "nodes": {"nixpkgs": {}}}`},
	}
	for _, tc := range badLocks {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := AuditFlakeLockBytes("flake.lock", []byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}

	// 2. Cyclic inputs references AND cyclic follows arrays AND follows pointing to missing nodes.
	cyclicLock := `{
  "version": 7,
  "root": "root",
  "nodes": {
    "root": {
      "inputs": {
        "nixpkgs": "nixpkgs",
        "a": "nodeA",
        "selfFollow": ["selfFollow", "selfFollow"],
        "danglingFollow": ["noSuchInput", "nixpkgs"]
      }
    },
    "nixpkgs": {
      "locked": {
        "type": "github",
        "owner": "NixOS",
        "repo": "nixpkgs",
        "rev": "1111111111111111111111111111111111111111",
        "lastModified": 1700000000
      }
    },
    "nodeA": {
      "inputs": {
        "b": "nodeB",
        "nixpkgs": "nixpkgs_2",
        "badFollow": ["nodeA", "missing", "deep"]
      }
    },
    "nodeB": {
      "inputs": {
        "a": "nodeA",
        "cycleFollow": ["a", "b", "a"],
        "nixpkgs": ["a", "nixpkgs"]
      }
    },
    "nixpkgs_2": {
      "locked": {
        "type": "github",
        "owner": "NixOS",
        "repo": "nixpkgs",
        "rev": "2222222222222222222222222222222222222222",
        "lastModified": 1699000000
      }
    }
  }
}`
	audit, err := AuditFlakeLockBytes("cyclic/flake.lock", []byte(cyclicLock))
	if err != nil {
		t.Fatalf("cyclic flake.lock audit failed: %v", err)
	}
	if !audit.AdvisoryOnly {
		t.Fatalf("expected AdvisoryOnly=true")
	}
	if audit.DuplicateNixpkgsCount != 1 {
		t.Fatalf("expected 1 duplicate nixpkgs, got %d", audit.DuplicateNixpkgsCount)
	}

	// 3. HARD GUARANTEE: Run(Options{Apply: true, IncludeFlakeAudit: true}) NEVER modifies flake.nix or flake.lock.
	tmp := t.TempDir()
	flakeNix := filepath.Join(tmp, "flake.nix")
	flakeLock := filepath.Join(tmp, "flake.lock")
	origFlakeNix := `{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    a.url = "github:example/a";
  };
  outputs = { self, nixpkgs, a }: { };
}
`
	if err := os.WriteFile(flakeNix, []byte(origFlakeNix), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flakeLock, []byte(cyclicLock), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := Run(Options{
		Paths:             []string{tmp},
		Apply:             true,
		IncludeFlakeAudit: true,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if len(rep.FlakeAudits) != 1 || rep.FlakeAudits[0].DuplicateNixpkgsCount != 1 {
		t.Fatalf("expected 1 flake audit with 1 duplicate nixpkgs, got %+v", rep.FlakeAudits)
	}

	gotFlakeNix, err := os.ReadFile(flakeNix)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotFlakeNix) != origFlakeNix {
		t.Fatalf("HARD CONSTRAINT VIOLATION: flake.nix was modified!\nwant:\n%s\ngot:\n%s", origFlakeNix, string(gotFlakeNix))
	}
	gotFlakeLock, err := os.ReadFile(flakeLock)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotFlakeLock) != cyclicLock {
		t.Fatalf("HARD CONSTRAINT VIOLATION: flake.lock was modified!")
	}
}

func TestAdversarialLiveNixInstantiateEquivalence(t *testing.T) {
	nixInst, err := exec.LookPath("nix-instantiate")
	if err != nil {
		t.Skip("nix-instantiate not in PATH")
	}

	evalJSON := func(expr string) (any, string, error) {
		cmd := exec.Command(nixInst, "--eval", "--strict", "--json", "--expr", expr)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return nil, stderr.String(), err
		}
		var v any
		if err := json.Unmarshal(stdout.Bytes(), &v); err != nil {
			return nil, stdout.String(), err
		}
		return v, stdout.String(), nil
	}

	cases := []struct {
		name string
		expr string
	}{
		{
			name: "enclosing_let_with_shadowing_and_comments",
			expr: `
let
  lib = {
    toLower = s: "lo:" + s;
    toUpper = s: "hi:" + s;
    splitString = sep: s: [ s sep ];
  };
  xs = [ "a" "b" "c" ];
  raw = "hello";
in
with { toLower = s: "FROM_WITH:" + s; };
let
  kept = toLower "x"; # trailing comment
in
{
  inherit kept;
  # map with lib selects and invariant call
  res = map (x: (lib.toLower x) + "|" + (lib.toUpper x) + "|" + builtins.head (lib.splitString "," raw)) xs;
}
`,
		},
		{
			name: "cross_module_leaf_collision_live",
			expr: `
let
  lib = {
    lists.head = xs: builtins.head xs;
    strings.head = s: "str:" + s;
    strings.toLower = s: "lo:" + s;
    strings.toUpper = s: "hi:" + s;
  };
in
map (x: {
  a = lib.lists.head [ x ];
  b = lib.strings.head x;
  c = lib.strings.toLower x;
  d = lib.strings.toUpper x;
}) [ "one" "two" ]
`,
		},
		{
			name: "perf229_with_existing_parsedData_and_comments",
			expr: `
let
  raw = "{\"a\": 10, \"b\": 20}";
  parsedData = "preserve-outer";
in
{
  outer = parsedData;
  sum = (builtins.fromJSON /* c */ raw).a + (builtins.fromJSON raw).b;
}
`,
		},
		{
			name: "token_merge_paren_minus_live",
			expr: `
let raw = "10"; in {
  a = (builtins.fromJSON raw)-1;
  b = (builtins.fromJSON raw)-2;
}
`,
		},
		{
			name: "token_merge_list_elem_live",
			expr: `
let raw = "1"; y = 2; in {
  a = [(builtins.fromJSON raw)y];
  b = [(builtins.fromJSON raw)y];
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			origVal, origRaw, err := evalJSON(tc.expr)
			if err != nil {
				t.Fatalf("original expr failed nix-instantiate: %v\n%s", err, origRaw)
			}

			refactored, changes, err := RefactorSource("equiv.nix", []byte(tc.expr))
			if err != nil {
				t.Fatalf("RefactorSource error: %v", err)
			}
			if len(changes) == 0 {
				t.Fatalf("expected at least 1 refactor change on %s", tc.name)
			}

			newVal, newRaw, err := evalJSON(string(refactored))
			if err != nil {
				t.Fatalf("refactored expr failed nix-instantiate: %v\nstderr: %s\nrefactored:\n%s", err, newRaw, string(refactored))
			}

			origJSON, _ := json.Marshal(origVal)
			newJSON, _ := json.Marshal(newVal)
			if !bytes.Equal(origJSON, newJSON) {
				t.Fatalf("SEMANTIC MISMATCH on %s!\norig: %s\nnew:  %s\nrefactored:\n%s",
					tc.name, string(origJSON), string(newJSON), string(refactored))
			}
		})
	}
}
