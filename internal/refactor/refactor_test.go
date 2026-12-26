package refactor

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// =============================================================================
// Transform 1: Capture-Avoiding Loop-Invariant lib.* Hoisting (PERF112)
// =============================================================================

func TestHoistLib_BasicAndNested(t *testing.T) {
	cases := []struct {
		name        string
		src         string
		wantContain []string
		wantAbsent  []string
	}{
		{
			name: "map with two lib.<fn> selects",
			src:  `{ lib, xs }: builtins.map (x: lib.hasPrefix "a" x && lib.hasSuffix "b" x) xs`,
			wantContain: []string{
				`inherit (lib) hasPrefix hasSuffix;`,
				`hasPrefix "a" x && hasSuffix "b" x`,
			},
			wantAbsent: []string{`lib.hasPrefix`, `lib.hasSuffix`},
		},
		{
			name: "filter with deep lib.<mod>.<fn> selects",
			src:  `{ lib, xs }: builtins.filter (x: lib.strings.hasPrefix "a" x && lib.strings.hasSuffix "b" x) xs`,
			wantContain: []string{
				`inherit (lib.strings) hasPrefix hasSuffix;`,
				`hasPrefix "a" x && hasSuffix "b" x`,
			},
			wantAbsent: []string{`lib.strings.hasPrefix`, `lib.strings.hasSuffix`},
		},
		{
			name: "repeated identical lib.<fn> select",
			src:  `{ lib, xs }: builtins.map (x: lib.hasPrefix "a" x || lib.hasPrefix "b" x) xs`,
			wantContain: []string{
				`inherit (lib) hasPrefix;`,
				`hasPrefix "a" x || hasPrefix "b" x`,
			},
			wantAbsent: []string{`lib.hasPrefix`},
		},
		{
			name: "merges into immediately enclosing let",
			src: `{ lib, xs }:
let
  prefix = "a";
in
builtins.map (x: lib.hasPrefix prefix x && lib.hasSuffix "b" x) xs`,
			wantContain: []string{
				`prefix = "a";`,
				`inherit (lib) hasPrefix hasSuffix;`,
				`hasPrefix prefix x && hasSuffix "b" x`,
			},
			wantAbsent: []string{`lib.hasPrefix`, `lib.hasSuffix`},
		},
		{
			name: "parenthesizes let in binary expression context",
			src:  `{ lib, xs, ys }: ys ++ builtins.map (x: lib.hasPrefix "a" x && lib.hasSuffix "b" x) xs`,
			wantContain: []string{
				`ys ++ (let inherit (lib) hasPrefix hasSuffix; in builtins.map (x: hasPrefix "a" x && hasSuffix "b" x) xs)`,
			},
		},
		{
			name: "mapAttrs with 2-arg curried lambda",
			src:  `{ lib, attrs }: lib.mapAttrs (n: v: lib.hasPrefix "a" n && lib.hasSuffix "b" v) attrs`,
			wantContain: []string{
				`inherit (lib) hasPrefix hasSuffix;`,
				`hasPrefix "a" n && hasSuffix "b" v`,
			},
		},
		{
			name: "genList with repeated lib selects",
			src:  `{ lib }: builtins.genList (i: lib.toLower (lib.toUpper (toString i))) 5`,
			wantContain: []string{
				`inherit (lib) toLower toUpper;`,
				`toLower (toUpper (toString i))`,
			},
		},
		{
			name: "foldl' with repeated lib selects",
			src:  `{ lib, xs }: builtins.foldl' (acc: x: acc + (if lib.hasPrefix "a" x && lib.hasSuffix "b" x then 1 else 0)) 0 xs`,
			wantContain: []string{
				`inherit (lib) hasPrefix hasSuffix;`,
				`hasPrefix "a" x && hasSuffix "b" x`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changes, err := RefactorSource("test.nix", []byte(tc.src))
			if err != nil {
				t.Fatalf("RefactorSource error: %v", err)
			}
			if len(changes) == 0 {
				t.Fatalf("expected >= 1 change, got 0; output:\n%s", got)
			}
			if changes[0].RuleID != "PERF112" || changes[0].Kind != TransformHoistLib {
				t.Errorf("unexpected change metadata: %+v", changes[0])
			}
			parsed := nixparse.ParseBytes("test.nix", got)
			if len(parsed.Errors) > 0 {
				t.Fatalf("refactored code failed to parse: %v\nsource:\n%s", parsed.Errors, got)
			}
			s := string(got)
			for _, w := range tc.wantContain {
				if !strings.Contains(s, w) {
					t.Errorf("expected output to contain %q, got:\n%s", w, s)
				}
			}
			for _, a := range tc.wantAbsent {
				if strings.Contains(s, a) {
					t.Errorf("expected output NOT to contain %q, got:\n%s", a, s)
				}
			}
		})
	}
}

func TestHoistLib_CaptureAvoidanceNegative(t *testing.T) {
	noChangeCases := []struct {
		name string
		src  string
	}{
		{
			name: "only single lib select (< 2)",
			src:  `{ lib, xs }: builtins.map (x: lib.hasPrefix "a" x) xs`,
		},
		{
			name: "hoisted name shadowed by callback parameter",
			src:  `{ lib, xs }: builtins.map (hasPrefix: lib.hasPrefix "a" hasPrefix && lib.hasPrefix "b" hasPrefix) xs`,
		},
		{
			name: "hoisted name shadowed by inner let inside callback",
			src:  `{ lib, xs }: builtins.map (x: let hasPrefix = y: y; in hasPrefix x && lib.hasPrefix "a" x && lib.hasPrefix "b" x) xs`,
		},
		{
			name: "hoisted name shadowed by enclosing let",
			src: `{ lib, xs }:
let
  hasPrefix = a: b: false;
  hasSuffix = a: b: false;
in
builtins.map (x: lib.hasPrefix "a" x && lib.hasSuffix "b" x) xs`,
		},
		{
			name: "hoisted name shadowed by enclosing lambda formal",
			src:  `{ lib, hasPrefix, hasSuffix, xs }: builtins.map (x: lib.hasPrefix "a" x && lib.hasSuffix "b" x) xs`,
		},
		{
			name: "hoisted name used free as loop list argument",
			src:  `{ lib, hasPrefix }: builtins.map (x: lib.hasPrefix "a" x || lib.hasPrefix "b" x) hasPrefix`,
		},
		{
			name: "lib itself shadowed by callback parameter",
			src:  `{ xs }: builtins.map (lib: lib.hasPrefix "a" "ab" && lib.hasSuffix "b" "ab") xs`,
		},
		{
			name: "lib shadowed inside callback let",
			src:  `{ xs }: builtins.map (x: let lib = x; in lib.hasPrefix "a" "ab" && lib.hasSuffix "b" "ab") xs`,
		},
		{
			name: "lib select inside callback with",
			src:  `{ xs }: builtins.map (x: with x; lib.hasPrefix "a" "ab" && lib.hasSuffix "b" "ab") xs`,
		},
		{
			name: "colliding leaf names from different lib modules",
			src:  `{ lib, xs }: builtins.map (x: lib.strings.foo x && lib.lists.foo x) xs`,
		},
		{
			name: "hoisted name used free inside callback alongside lib select",
			src:  `{ lib, xs }: builtins.map (x: hasPrefix x && lib.hasPrefix "a" x && lib.hasPrefix "b" x) xs`,
		},
		{
			name: "rec attrset inside callback binds same name as hoisted lib fn (would cause infinite recursion)",
			src:  `{ lib, xs }: builtins.map (x: rec { hasPrefix = lib.hasPrefix "a" x; hasSuffix = lib.hasSuffix "b" x; }) xs`,
		},
	}

	for _, tc := range noChangeCases {
		t.Run(tc.name, func(t *testing.T) {
			got, changes, err := RefactorSource("neg.nix", []byte(tc.src))
			if err != nil {
				t.Fatalf("RefactorSource error: %v", err)
			}
			for _, ch := range changes {
				if ch.RuleID == "PERF112" {
					t.Errorf("MUST NOT apply PERF112 hoist for %q, but got change %+v\noutput:\n%s", tc.name, ch, got)
				}
			}
			if string(got) != tc.src {
				t.Errorf("expected source unchanged, got:\n%s", got)
			}
		})
	}
}

func TestHoistLib_EnclosingLetSiblingFreeRefDoesNotCapture(t *testing.T) {
	// Enclosing let has sibling binding `other = hasPrefix;` (free reference to outer/with var).
	// Must NOT merge `inherit (lib) hasPrefix;` into that enclosing let; wrapping the loop itself
	// (or skipping) must preserve `other`'s meaning!
	src := `{ lib, xs }:
with { hasPrefix = 42; };
let
  other = hasPrefix;
  res = builtins.map (x: lib.hasPrefix "a" x && lib.hasSuffix "b" x) xs;
in { inherit other res; }`

	got, changes, err := RefactorSource("sibling.nix", []byte(src))
	if err != nil {
		t.Fatalf("RefactorSource error: %v", err)
	}
	// Here `res` is an AttrBinding.Value, so `let inherit (lib) ...; in builtins.map ...` wraps ONLY `res`'s RHS,
	// leaving `other = hasPrefix;` completely untouched!
	if len(changes) == 0 {
		t.Fatalf("expected safe local hoist inside res")
	}
	s := string(got)
	if !strings.Contains(s, "res = let inherit (lib) hasPrefix hasSuffix; in builtins.map") {
		t.Errorf("expected local let around res RHS only, got:\n%s", s)
	}
}

// =============================================================================
// Transform 2: Loop-Invariant Expensive Expression Hoisting (PERF228)
// =============================================================================

func TestHoistInvariant_PositiveAndNested(t *testing.T) {
	cases := []struct {
		name        string
		src         string
		wantContain []string
	}{
		{
			name: "splitString hoisted out of map",
			src:  `{ lib, envPath, items }: builtins.map (x: lib.splitString ":" envPath ++ [ x ]) items`,
			wantContain: []string{
				`__hoisted = lib.splitString ":" envPath;`,
				`builtins.map (x: __hoisted ++ [ x ]) items`,
			},
		},
		{
			name: "fromJSON hoisted out of map",
			src:  `{ raw, items }: builtins.map (x: (builtins.fromJSON raw).prefix + x) items`,
			wantContain: []string{
				`__hoisted = builtins.fromJSON raw;`,
				`__hoisted.prefix + x`,
			},
		},
		{
			name: "sort hoisted out of mapAttrs",
			src:  `{ lib, nums, attrs }: lib.mapAttrs (k: v: { inherit k v; sorted = builtins.sort builtins.lessThan nums; }) attrs`,
			wantContain: []string{
				`__hoisted = builtins.sort builtins.lessThan nums;`,
				`sorted = __hoisted;`,
			},
		},
		{
			name: "unique hoisted out of foldl'",
			src:  `{ lib, ys, xs }: builtins.foldl' (acc: x: acc ++ lib.unique ys ++ [ x ]) [] xs`,
			wantContain: []string{
				`__hoisted = lib.unique ys;`,
				`acc ++ __hoisted ++ [ x ]`,
			},
		},
		{
			name: "nested loops hoist to outermost invariant loop",
			src:  `{ lib, env, xs, ys }: builtins.map (x: builtins.map (y: lib.splitString ":" env ++ [ x y ]) ys) xs`,
			wantContain: []string{
				`let __hoisted = lib.splitString ":" env; in builtins.map (x: builtins.map (y: __hoisted ++ [ x y ]) ys) xs`,
			},
		},
		{
			name: "nested loops hoist to inner loop when dependent on outer param",
			src:  `{ lib, xs, ys }: builtins.map (x: builtins.map (y: lib.splitString ":" x ++ [ y ]) ys) xs`,
			wantContain: []string{
				`builtins.map (x: let __hoisted = lib.splitString ":" x; in builtins.map (y: __hoisted ++ [ y ]) ys) xs`,
			},
		},
		{
			name: "fresh name avoids existing __hoisted identifier",
			src:  `{ lib, __hoisted, env, items }: builtins.map (x: lib.splitString ":" env ++ __hoisted ++ [ x ]) items`,
			wantContain: []string{
				`__hoisted_2 = lib.splitString ":" env;`,
				`__hoisted_2 ++ __hoisted ++ [ x ]`,
			},
		},
		{
			name: "duplicate invariant expressions share one binding",
			src:  `{ lib, env, items }: builtins.map (x: (lib.splitString ":" env) ++ (lib.splitString ":" env) ++ [ x ]) items`,
			wantContain: []string{
				`__hoisted = lib.splitString ":" env;`,
				`__hoisted ++ __hoisted ++ [ x ]`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changes, err := RefactorSource("inv.nix", []byte(tc.src))
			if err != nil {
				t.Fatalf("RefactorSource error: %v", err)
			}
			has228 := false
			for _, ch := range changes {
				if ch.RuleID == "PERF228" && ch.Kind == TransformHoistInvariant {
					has228 = true
				}
			}
			if !has228 {
				t.Fatalf("expected PERF228 change, got %+v\noutput:\n%s", changes, got)
			}
			parsed := nixparse.ParseBytes("inv.nix", got)
			if len(parsed.Errors) > 0 {
				t.Fatalf("refactored code failed to parse: %v\nsource:\n%s", parsed.Errors, got)
			}
			for _, w := range tc.wantContain {
				if !strings.Contains(string(got), w) {
					t.Errorf("expected output to contain %q, got:\n%s", w, got)
				}
			}
		})
	}
}

func TestHoistInvariant_NegativeCaptureAvoidance(t *testing.T) {
	noChangeCases := []struct {
		name string
		src  string
	}{
		{
			name: "depends on map param",
			src:  `{ lib, items }: builtins.map (x: lib.splitString ":" x) items`,
		},
		{
			name: "depends on foldl' accumulator",
			src:  `{ lib, items }: builtins.foldl' (acc: x: lib.unique (acc ++ [ x ])) [] items`,
		},
		{
			name: "depends on mapAttrs value",
			src:  `{ lib, attrs }: lib.mapAttrs (n: v: lib.flatten v) attrs`,
		},
		{
			name: "depends on loop-local let binding",
			src:  `{ lib, items }: builtins.map (x: let y = x + ":a"; in lib.splitString ":" y) items`,
		},
		{
			name: "depends on loop-local rec attrset binding",
			src:  `{ lib, items }: builtins.map (x: rec { a = x; b = lib.splitString ":" a; }) items`,
		},
		{
			name: "inside inner with block in callback",
			src:  `{ lib, env, items }: builtins.map (x: with x; lib.splitString ":" env) items`,
		},
		{
			name: "callee lib shadowed by loop param",
			src:  `{ env, items }: builtins.map (lib: lib.splitString ":" env) items`,
		},
	}

	for _, tc := range noChangeCases {
		t.Run(tc.name, func(t *testing.T) {
			got, changes, err := RefactorSource("neg_inv.nix", []byte(tc.src))
			if err != nil {
				t.Fatalf("RefactorSource error: %v", err)
			}
			for _, ch := range changes {
				if ch.RuleID == "PERF228" {
					t.Errorf("MUST NOT apply PERF228 for %q, got %+v\noutput:\n%s", tc.name, ch, got)
				}
			}
			if string(got) != tc.src {
				t.Errorf("expected unchanged source, got:\n%s", got)
			}
		})
	}
}

// =============================================================================
// Transform 3: Intra-File Duplicate Parse Consolidation (PERF229)
// =============================================================================

func TestConsolidateParse_PositiveAndNegative(t *testing.T) {
	t.Run("duplicate fromJSON in AttrSetExpr", func(t *testing.T) {
		src := `{ raw }:
{
  a = (builtins.fromJSON raw).a;
  b = (builtins.fromJSON raw).b;
}`
		got, changes, err := RefactorSource("parse.nix", []byte(src))
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(changes) != 1 || changes[0].RuleID != "PERF229" || changes[0].Kind != TransformConsolidateParse {
			t.Fatalf("unexpected changes: %+v", changes)
		}
		s := string(got)
		if !strings.Contains(s, "parsedData = builtins.fromJSON raw;") ||
			!strings.Contains(s, "a = parsedData.a;") ||
			!strings.Contains(s, "b = parsedData.b;") {
			t.Errorf("unexpected refactored output:\n%s", s)
		}
	})

	t.Run("duplicate fromTOML in LetExpr", func(t *testing.T) {
		src := `{ raw }:
let
  a = (builtins.fromTOML raw).a;
  b = (builtins.fromTOML raw).b;
in a + b`
		got, changes, err := RefactorSource("parse_let.nix", []byte(src))
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(changes) != 1 || changes[0].RuleID != "PERF229" {
			t.Fatalf("unexpected changes: %+v", changes)
		}
		s := string(got)
		if !strings.Contains(s, "parsedData = builtins.fromTOML raw;") ||
			!strings.Contains(s, "a = parsedData.a;") ||
			!strings.Contains(s, "b = parsedData.b;") {
			t.Errorf("unexpected output:\n%s", s)
		}
	})

	t.Run("duplicate lib.importJSON ./data.json", func(t *testing.T) {
		src := `{ lib }:
{
  name = (lib.importJSON ./data.json).name;
  version = (lib.importJSON ./data.json).version;
}`
		got, changes, err := RefactorSource("import_json.nix", []byte(src))
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(changes) != 1 || changes[0].RuleID != "PERF229" {
			t.Fatalf("unexpected changes: %+v", changes)
		}
		s := string(got)
		if !strings.Contains(s, "parsedData = lib.importJSON ./data.json;") ||
			!strings.Contains(s, "name = parsedData.name;") ||
			!strings.Contains(s, "version = parsedData.version;") {
			t.Errorf("unexpected output:\n%s", s)
		}
	})

	t.Run("avoids colliding with existing parsedData ident", func(t *testing.T) {
		src := `{ raw, parsedData }:
{
  orig = parsedData;
  a = (builtins.fromJSON raw).a;
  b = (builtins.fromJSON raw).b;
}`
		got, changes, err := RefactorSource("fresh.nix", []byte(src))
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(changes) != 1 {
			t.Fatalf("expected 1 change, got %d", len(changes))
		}
		if !strings.Contains(string(got), "parsedData_2 = builtins.fromJSON raw;") {
			t.Errorf("expected fresh name parsedData_2, got:\n%s", got)
		}
	})

	t.Run("NEGATIVE: distinct inputs not consolidated", func(t *testing.T) {
		src := `{ raw1, raw2 }: { a = (builtins.fromJSON raw1).a; b = (builtins.fromJSON raw2).b; }`
		got, changes, err := RefactorSource("distinct.nix", []byte(src))
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(changes) != 0 || string(got) != src {
			t.Errorf("expected no change, got %+v\n%s", changes, got)
		}
	})

	t.Run("NEGATIVE: rec attrset self-bound argument not hoisted outside rec", func(t *testing.T) {
		src := `rec { raw = ''{"a":1,"b":2}''; a = (builtins.fromJSON raw).a; b = (builtins.fromJSON raw).b; }`
		got, changes, err := RefactorSource("rec.nix", []byte(src))
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(changes) != 0 || string(got) != src {
			t.Errorf("MUST NOT hoist self-bound rec variable outside rec, got %+v\n%s", changes, got)
		}
	})

	t.Run("NEGATIVE: shadowed arg in one call site prevents consolidation", func(t *testing.T) {
		src := `{ raw }: { a = (builtins.fromJSON raw).a; b = let raw = ''{"b":9}''; in (builtins.fromJSON raw).b; }`
		got, changes, err := RefactorSource("shadow_parse.nix", []byte(src))
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(changes) != 0 || string(got) != src {
			t.Errorf("MUST NOT consolidate when one site shadows raw, got %+v\n%s", changes, got)
		}
	})
}

// =============================================================================
// Live nix-instantiate --eval --strict Semantic Equivalence & Perf Stats Tests
// =============================================================================

type nixEvalStats struct {
	NrThunks        int64 `json:"nrThunks"`
	NrFunctionCalls int64 `json:"nrFunctionCalls"`
	NrPrimOpCalls   int64 `json:"nrPrimOpCalls"`
	NrLookups       int64 `json:"nrLookups"`
	NrOpUpdates     int64 `json:"nrOpUpdates"`
	Values          struct {
		Number int64 `json:"number"`
	} `json:"values"`
	Envs struct {
		Number int64 `json:"number"`
	} `json:"envs"`
}

func evalNixJSONWithStats(t *testing.T, nixBin string, expr string) (string, *nixEvalStats) {
	t.Helper()
	tmpDir := t.TempDir()
	exprPath := filepath.Join(tmpDir, "expr.nix")
	statsPath := filepath.Join(tmpDir, "stats.json")
	if err := os.WriteFile(exprPath, []byte(expr), 0o644); err != nil {
		t.Fatalf("write expr: %v", err)
	}
	cmd := exec.Command(nixBin, "--eval", "--strict", "--json", exprPath)
	cmd.Env = append(os.Environ(), "NIX_SHOW_STATS=1", "NIX_SHOW_STATS_PATH="+statsPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("nix-instantiate failed: %v\noutput:\n%s\nexpr:\n%s", err, out, expr)
	}
	var st *nixEvalStats
	if raw, err := os.ReadFile(statsPath); err == nil && len(raw) > 0 {
		var parsed nixEvalStats
		if json.Unmarshal(raw, &parsed) == nil {
			st = &parsed
		}
	}
	return strings.TrimSpace(string(out)), st
}

func TestLiveNixSemanticEquivalenceAndPerfReduction(t *testing.T) {
	nixBin, err := exec.LookPath("nix-instantiate")
	if err != nil {
		t.Skip("nix-instantiate not on PATH")
	}

	// Pure self-contained mini-lib so tests need zero network/channel access!
	miniLibPreamble := `let
  lib = {
    strings = {
      hasPrefix = p: s: builtins.substring 0 (builtins.stringLength p) s == p;
      hasSuffix = p: s:
        let
          sl = builtins.stringLength s;
          pl = builtins.stringLength p;
        in sl >= pl && builtins.substring (sl - pl) pl s == p;
    };
    hasPrefix = p: s: builtins.substring 0 (builtins.stringLength p) s == p;
    hasSuffix = p: s:
      let
        sl = builtins.stringLength s;
        pl = builtins.stringLength p;
      in sl >= pl && builtins.substring (sl - pl) pl s == p;
    splitString = sep: str: builtins.filter builtins.isString (builtins.split sep str);
    unique = xs: builtins.foldl' (acc: x: if builtins.elem x acc then acc else acc ++ [ x ]) [] xs;
    filterAttrs = pred: set:
      builtins.listToAttrs (builtins.concatMap (n:
        let v = set.${n}; in if pred n v then [{ name = n; value = v; }] else []
      ) (builtins.attrNames set));
  };
  items = builtins.genList (i: if (i / 2) * 2 == i then "pre_${toString i}_suf" else "other_${toString i}") 150;
  envPath = "alpha:beta:gamma:delta:epsilon:zeta:eta:theta";
  rawJson = ''{"prefix":"p_","suffix":"_s","multiplier":3,"nested":[1,2,3,4,5]}'';
  rawToml = ''
    name = "nixperf"
    count = 42
  '';
in `

	cases := []struct {
		name           string
		body           string
		wantRule       string
		expectPerfDrop bool
	}{
		{
			name:           "Transform 1 (PERF112): lib.strings.* hoisting in map",
			body:           `builtins.map (x: lib.strings.hasPrefix "pre_" x && lib.strings.hasSuffix "_suf" x) items`,
			wantRule:       "PERF112",
			expectPerfDrop: true,
		},
		{
			name:           "Transform 1 (PERF112): lib.* hoisting in filter + foldl'",
			body:           `builtins.foldl' (acc: x: acc + (if lib.hasPrefix "pre_" x && lib.hasSuffix "_suf" x then 1 else 0)) 0 items`,
			wantRule:       "PERF112",
			expectPerfDrop: true,
		},
		{
			name:           "Transform 2 (PERF228): loop-invariant lib.splitString hoisted out of map",
			body:           `builtins.map (x: builtins.length (lib.splitString ":" envPath) + builtins.stringLength x) items`,
			wantRule:       "PERF228",
			expectPerfDrop: true,
		},
		{
			name:           "Transform 2 (PERF228): loop-invariant builtins.fromJSON hoisted out of map",
			body:           `builtins.map (x: (builtins.fromJSON rawJson).prefix + x + (builtins.fromJSON rawJson).suffix) items`,
			wantRule:       "PERF228",
			expectPerfDrop: true,
		},
		{
			name:           "Transform 2 (PERF228): lazy semantics preserved on empty list",
			body:           `builtins.map (x: builtins.fromJSON "NOT VALID JSON" // { inherit x; }) []`,
			wantRule:       "PERF228",
			expectPerfDrop: false,
		},
		{
			name: "Transform 3 (PERF229): duplicate fromJSON & fromTOML consolidation in AttrSet",
			body: `{
  p = (builtins.fromJSON rawJson).prefix;
  s = (builtins.fromJSON rawJson).suffix;
  m = (builtins.fromJSON rawJson).multiplier;
  n = (builtins.fromTOML rawToml).name;
  c = (builtins.fromTOML rawToml).count;
}`,
			wantRule:       "PERF229",
			expectPerfDrop: true,
		},
		{
			name:           "Transform 1 (PERF112): non-rec attrset keys same as hoisted lib fn names",
			body:           `builtins.map (x: { hasPrefix = lib.hasPrefix "pre_" x; hasSuffix = lib.hasSuffix "_suf" x; }) items`,
			wantRule:       "PERF112",
			expectPerfDrop: true,
		},
		{
			name: "Combined all 3 transforms in one file",
			body: `{
  matched = builtins.map (x: lib.strings.hasPrefix "pre_" x && lib.strings.hasSuffix "_suf" x) items;
  lengths = builtins.map (x: builtins.length (lib.splitString ":" envPath) + builtins.stringLength x) items;
  p = (builtins.fromJSON rawJson).prefix;
  s = (builtins.fromJSON rawJson).suffix;
}`,
			wantRule:       "PERF112",
			expectPerfDrop: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := miniLibPreamble + tc.body
			refactored, changes, err := RefactorSource("live.nix", []byte(orig))
			if err != nil {
				t.Fatalf("RefactorSource error: %v", err)
			}
			foundRule := false
			for _, ch := range changes {
				if ch.RuleID == tc.wantRule {
					foundRule = true
				}
			}
			if !foundRule {
				t.Fatalf("expected change for %s, got %+v\nrefactored:\n%s", tc.wantRule, changes, refactored)
			}

			origVal, origStats := evalNixJSONWithStats(t, nixBin, orig)
			refVal, refStats := evalNixJSONWithStats(t, nixBin, string(refactored))
			if origVal != refVal {
				t.Fatalf("SEMANTIC MISMATCH!\norig val: %s\nref  val: %s\nrefactored:\n%s", origVal, refVal, refactored)
			}

			if tc.expectPerfDrop && origStats != nil && refStats != nil {
				t.Logf("%s stats: lookups %d -> %d, calls %d -> %d, primops %d -> %d, thunks %d -> %d, values %d -> %d",
					tc.name,
					origStats.NrLookups, refStats.NrLookups,
					origStats.NrFunctionCalls, refStats.NrFunctionCalls,
					origStats.NrPrimOpCalls, refStats.NrPrimOpCalls,
					origStats.NrThunks, refStats.NrThunks,
					origStats.Values.Number, refStats.Values.Number)
				improved := refStats.NrLookups < origStats.NrLookups ||
					refStats.NrFunctionCalls < origStats.NrFunctionCalls ||
					refStats.NrPrimOpCalls < origStats.NrPrimOpCalls ||
					refStats.Values.Number < origStats.Values.Number ||
					refStats.NrThunks < origStats.NrThunks
				if !improved {
					t.Errorf("expected refactored code to reduce Nix eval work, but got orig=%+v ref=%+v", origStats, refStats)
				}
			}
		})
	}
}

// =============================================================================
// Flake Lock .follows Impact Simulator Tests (Advisory Only!)
// =============================================================================

func TestAuditFlakeLock_RiskTiersAndSavings(t *testing.T) {
	// Root nixpkgs lastModified = 1800000000
	// dup_low:    3 days older  -> LOW risk (< 7d)
	// dup_med:    15 days older -> MEDIUM risk (7-30d)
	// dup_high:   90 days older -> HIGH risk (> 30d)
	lockJSON := `{
  "nodes": {
    "root": {
      "inputs": {
        "nixpkgs": "nixpkgs",
        "home-manager": "home-manager",
        "tool-fresh": "tool-fresh",
        "tool-mid": "tool-mid",
        "tool-stale": "tool-stale"
      }
    },
    "nixpkgs": {
      "locked": {
        "lastModified": 1800000000,
        "owner": "NixOS",
        "repo": "nixpkgs",
        "rev": "aaaaaaa111111111111111111111111111111111",
        "type": "github"
      }
    },
    "nixpkgs_2": {
      "locked": {
        "lastModified": 1799740800,
        "owner": "NixOS",
        "repo": "nixpkgs",
        "rev": "bbbbbbb222222222222222222222222222222222",
        "type": "github"
      }
    },
    "nixpkgs_3": {
      "locked": {
        "lastModified": 1798704000,
        "owner": "NixOS",
        "repo": "nixpkgs",
        "rev": "ccccccc333333333333333333333333333333333",
        "type": "github"
      }
    },
    "nixpkgs_4": {
      "locked": {
        "lastModified": 1792224000,
        "owner": "NixOS",
        "repo": "nixpkgs",
        "rev": "ddddddd444444444444444444444444444444444",
        "type": "github"
      }
    },
    "nixpkgs-lib": {
      "locked": {
        "lastModified": 1790000000,
        "owner": "nix-community",
        "repo": "nixpkgs.lib",
        "rev": "eeeeeee555555555555555555555555555555555",
        "type": "github"
      }
    },
    "home-manager": {
      "inputs": { "nixpkgs": ["nixpkgs"] },
      "locked": { "lastModified": 1799900000, "owner": "nix-community", "repo": "home-manager", "rev": "1111111", "type": "github" }
    },
    "home-manager_2": {
      "inputs": { "nixpkgs": ["tool-mid", "nixpkgs"] },
      "locked": { "lastModified": 1798000000, "owner": "nix-community", "repo": "home-manager", "rev": "2222222", "type": "github" }
    },
    "systems": {
      "locked": { "lastModified": 1790000000, "owner": "nix-systems", "repo": "default", "rev": "sys1111", "type": "github" }
    },
    "systems_2": {
      "locked": { "lastModified": 1780000000, "owner": "nix-systems", "repo": "default-linux", "rev": "sys2222", "type": "github" }
    },
    "tool-fresh": {
      "inputs": { "nixpkgs": "nixpkgs_2", "systems": "systems" },
      "locked": { "lastModified": 1799900000, "owner": "org", "repo": "tool-fresh", "rev": "f1", "type": "github" }
    },
    "tool-mid": {
      "inputs": { "nixpkgs": "nixpkgs_3", "home-manager": "home-manager_2", "systems": "systems_2" },
      "locked": { "lastModified": 1799000000, "owner": "org", "repo": "tool-mid", "rev": "f2", "type": "github" }
    },
    "sub-stale": {
      "inputs": { "nixpkgs": "nixpkgs_4" },
      "locked": { "lastModified": 1793000000, "owner": "org", "repo": "sub-stale", "rev": "f3", "type": "github" }
    },
    "tool-stale": {
      "inputs": { "sub-stale": "sub-stale", "nixpkgs-lib": "nixpkgs-lib" },
      "locked": { "lastModified": 1795000000, "owner": "org", "repo": "tool-stale", "rev": "f4", "type": "github" }
    }
  },
  "root": "root",
  "version": 7
}`

	rep, err := AuditFlakeLockBytes("flake.lock", []byte(lockJSON))
	if err != nil {
		t.Fatalf("AuditFlakeLockBytes error: %v", err)
	}
	if !rep.AdvisoryOnly {
		t.Errorf("expected AdvisoryOnly=true")
	}
	if rep.TotalNixpkgsNodes != 4 {
		t.Errorf("expected 4 full nixpkgs nodes (excluding nixpkgs-lib), got %d", rep.TotalNixpkgsNodes)
	}
	if rep.DistinctNixpkgsRevs != 4 {
		t.Errorf("expected 4 distinct nixpkgs revs, got %d", rep.DistinctNixpkgsRevs)
	}
	if rep.DuplicateNixpkgsCount != 3 {
		t.Errorf("expected 3 duplicate nixpkgs revs, got %d", rep.DuplicateNixpkgsCount)
	}
	if rep.EstimatedRAMSaveCppMin != 450 || rep.EstimatedRAMSaveCppMax != 1050 {
		t.Errorf("unexpected C++ Nix RAM estimate: %d-%d MiB", rep.EstimatedRAMSaveCppMin, rep.EstimatedRAMSaveCppMax)
	}
	if rep.EstimatedRAMSaveIetsMin != 240 || rep.EstimatedRAMSaveIetsMax != 540 {
		t.Errorf("unexpected iets RAM estimate: %d-%d MiB", rep.EstimatedRAMSaveIetsMin, rep.EstimatedRAMSaveIetsMax)
	}
	if len(rep.NixpkgsDuplicates) != 3 {
		t.Fatalf("expected 3 nixpkgs duplicate suggestions, got %d: %+v", len(rep.NixpkgsDuplicates), rep.NixpkgsDuplicates)
	}

	// Sorted LOW -> MEDIUM -> HIGH
	if rep.NixpkgsDuplicates[0].Risk != RiskLow || rep.NixpkgsDuplicates[0].AgeDeltaDays != 3.0 {
		t.Errorf("expected first dup LOW 3.0d, got %+v", rep.NixpkgsDuplicates[0])
	}
	if rep.NixpkgsDuplicates[0].SuggestedFollows != `inputs.tool-fresh.inputs.nixpkgs.follows = "nixpkgs";` {
		t.Errorf("unexpected snippet: %s", rep.NixpkgsDuplicates[0].SuggestedFollows)
	}
	if rep.NixpkgsDuplicates[1].Risk != RiskMedium || rep.NixpkgsDuplicates[1].AgeDeltaDays != 15.0 {
		t.Errorf("expected second dup MEDIUM 15.0d, got %+v", rep.NixpkgsDuplicates[1])
	}
	if rep.NixpkgsDuplicates[2].Risk != RiskHigh || rep.NixpkgsDuplicates[2].AgeDeltaDays != 90.0 {
		t.Errorf("expected third dup HIGH 90.0d, got %+v", rep.NixpkgsDuplicates[2])
	}
	if rep.NixpkgsDuplicates[2].SuggestedFollows != `inputs.tool-stale.inputs.sub-stale.inputs.nixpkgs.follows = "nixpkgs";` {
		t.Errorf("unexpected 2-hop snippet: %s", rep.NixpkgsDuplicates[2].SuggestedFollows)
	}

	// OtherDuplicates should include home-manager and systems.
	foundHM, foundSys := false, false
	for _, g := range rep.OtherDuplicates {
		if g.Family == "home-manager" && g.TotalNodes == 2 {
			foundHM = true
		}
		if g.Family == "systems" && g.TotalNodes == 2 {
			foundSys = true
		}
	}
	if !foundHM || !foundSys {
		t.Errorf("expected home-manager and systems in OtherDuplicates, got %+v", rep.OtherDuplicates)
	}
}

func TestAuditFlakeLock_RealNixfiles(t *testing.T) {
	const realLock = "/home/ryantm/p/nixfiles/flake.lock"
	if _, err := os.Stat(realLock); err != nil {
		t.Skip("local /home/ryantm/p/nixfiles/flake.lock not available")
	}
	rep, err := AuditFlakeLock(realLock)
	if err != nil {
		t.Fatalf("AuditFlakeLock(%s) failed: %v", realLock, err)
	}
	if rep.TotalNodes < 20 {
		t.Errorf("expected large real flake.lock (>20 nodes), got %d", rep.TotalNodes)
	}
	// /home/ryantm/p/nixfiles/flake.nix suppresses PERF078 on `determinate` via `# nixperf: ignore[PERF078]`.
	// Verify sibling flake.nix suppression is honored when present.
	if rep.SuppressedNixpkgsCount == 0 && rep.DuplicateNixpkgsCount == 0 {
		t.Errorf("expected either suppressed or duplicate nixpkgs entries in nixfiles flake.lock, got %+v", rep)
	}

	// Without sibling flake.nix, test-fixture inputs under `nix` (`nixpkgs-23-11`, `nixpkgs-regression`, etc.)
	// must be distinguished in TestFixtureDuplicates rather than inflating active RAM savings.
	raw, err := os.ReadFile(realLock)
	if err != nil {
		t.Fatalf("read %s: %v", realLock, err)
	}
	rawRep, err := AuditFlakeLockBytes(realLock, raw)
	if err != nil {
		t.Fatalf("AuditFlakeLockBytes(%s) failed: %v", realLock, err)
	}
	if rawRep.TestFixtureNixpkgsCount < 2 {
		t.Errorf("expected >= 2 test-fixture/indirect nix-flake inputs excluded from RAM savings, got %d (%+v)",
			rawRep.TestFixtureNixpkgsCount, rawRep.TestFixtureDuplicates)
	}
	t.Logf("nixfiles/flake.lock: active=%d suppressed=%d fixtures=%d (raw active=%d, est save %d-%d MiB C++ Nix)",
		rep.DuplicateNixpkgsCount, rep.SuppressedNixpkgsCount, rep.TestFixtureNixpkgsCount,
		rawRep.DuplicateNixpkgsCount, rawRep.EstimatedRAMSaveCppMin, rawRep.EstimatedRAMSaveCppMax)
}

func TestAuditFlakeLock_SuppressionsAndTestFixtures(t *testing.T) {
	lockJSON := `{
  "nodes": {
    "root": {
      "inputs": {
        "nixpkgs": "nixpkgs",
        "determinate": "determinate",
        "tool": "tool"
      }
    },
    "nixpkgs": {
      "locked": { "lastModified": 1800000000, "owner": "NixOS", "repo": "nixpkgs", "rev": "aaaaaaa1", "type": "github" }
    },
    "nixpkgs_det": {
      "locked": { "lastModified": 1799000000, "owner": "NixOS", "repo": "nixpkgs", "rev": "bbbbbbb2", "type": "github" }
    },
    "nixpkgs_nix": {
      "locked": { "lastModified": 1798000000, "owner": "NixOS", "repo": "nixpkgs", "rev": "ccccccc3", "type": "github" }
    },
    "nixpkgs-23-11": {
      "locked": { "lastModified": 1700000000, "owner": "NixOS", "repo": "nixpkgs", "rev": "ddddddd4", "type": "github" }
    },
    "nixpkgs-regression": {
      "locked": { "lastModified": 1650000000, "owner": "NixOS", "repo": "nixpkgs", "rev": "eeeeeee5", "type": "github" }
    },
    "nixpkgs_tool": {
      "locked": { "lastModified": 1799800000, "owner": "NixOS", "repo": "nixpkgs", "rev": "fffffff6", "type": "github" }
    },
    "nix": {
      "inputs": {
        "nixpkgs": "nixpkgs_nix",
        "nixpkgs-23-11": "nixpkgs-23-11",
        "nixpkgs-regression": "nixpkgs-regression"
      },
      "locked": { "lastModified": 1799000000, "owner": "DeterminateSystems", "repo": "nix-src", "rev": "1111111", "type": "github" }
    },
    "determinate": {
      "inputs": { "nixpkgs": "nixpkgs_det", "nix": "nix" },
      "locked": { "lastModified": 1799500000, "owner": "DeterminateSystems", "repo": "determinate", "rev": "2222222", "type": "github" }
    },
    "tool": {
      "inputs": { "nixpkgs": "nixpkgs_tool" },
      "locked": { "lastModified": 1799900000, "owner": "example", "repo": "tool", "rev": "3333333", "type": "github" }
    }
  },
  "root": "root",
  "version": 7
}`

	// 1. Without flake.nix: determinate.nixpkgs + tool.nixpkgs = 2 active; nix's 3 inputs are fixtures/indirect.
	noFlake, err := AuditFlakeLockBytes("flake.lock", []byte(lockJSON))
	if err != nil {
		t.Fatalf("AuditFlakeLockBytes failed: %v", err)
	}
	if noFlake.DuplicateNixpkgsCount != 2 {
		t.Errorf("expected 2 active duplicate nixpkgs (determinate + tool), got %d: %+v", noFlake.DuplicateNixpkgsCount, noFlake.NixpkgsDuplicates)
	}
	if noFlake.TestFixtureNixpkgsCount != 3 {
		t.Errorf("expected 3 test-fixture/indirect nix inputs, got %d: %+v", noFlake.TestFixtureNixpkgsCount, noFlake.TestFixtureDuplicates)
	}
	if noFlake.EstimatedRAMSaveCppMin != 2*CppNixRAMMinPerNixpkgsMiB || noFlake.EstimatedRAMSaveCppMax != 2*CppNixRAMMaxPerNixpkgsMiB {
		t.Errorf("RAM estimate should reflect only 2 active duplicates, got %d-%d MiB", noFlake.EstimatedRAMSaveCppMin, noFlake.EstimatedRAMSaveCppMax)
	}

	// 2. With sibling flake.nix suppressing `determinate` via `# nixperf: ignore[PERF078]`:
	//    only `tool` remains active (150-350 MiB), and `determinate` entries move to SuppressedDuplicates.
	dir := t.TempDir()
	flakeNix := `{
  # nixperf: ignore[PERF078] Keep Determinate pinned for binary cache hits.
  inputs.determinate.url = "github:DeterminateSystems/determinate";
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  inputs.tool.url = "github:example/tool";
  outputs = { ... }: {};
}
`
	if err := os.WriteFile(filepath.Join(dir, "flake.nix"), []byte(flakeNix), 0o644); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, "flake.lock")
	if err := os.WriteFile(lockPath, []byte(lockJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	withSupp, err := AuditFlakeLock(lockPath)
	if err != nil {
		t.Fatalf("AuditFlakeLock failed: %v", err)
	}
	if withSupp.DuplicateNixpkgsCount != 1 || len(withSupp.NixpkgsDuplicates) != 1 || withSupp.NixpkgsDuplicates[0].DirectInput != "tool" {
		t.Errorf("expected only unsuppressed `tool` active, got count=%d dups=%+v", withSupp.DuplicateNixpkgsCount, withSupp.NixpkgsDuplicates)
	}
	if withSupp.SuppressedNixpkgsCount < 1 || len(withSupp.SuppressedDuplicates) < 1 {
		t.Errorf("expected determinate entries in SuppressedDuplicates, got count=%d list=%+v", withSupp.SuppressedNixpkgsCount, withSupp.SuppressedDuplicates)
	}
	if withSupp.EstimatedRAMSaveCppMin != CppNixRAMMinPerNixpkgsMiB || withSupp.EstimatedRAMSaveCppMax != CppNixRAMMaxPerNixpkgsMiB {
		t.Errorf("expected RAM estimate for 1 active duplicate (%d-%d MiB), got %d-%d MiB",
			CppNixRAMMinPerNixpkgsMiB, CppNixRAMMaxPerNixpkgsMiB, withSupp.EstimatedRAMSaveCppMin, withSupp.EstimatedRAMSaveCppMax)
	}

	// 3. File-level `# nixperf: ignore-file[PERF078]` suppresses all entries.
	allSupp, err := AuditFlakeLockWithFlakeNix("flake.lock", []byte(lockJSON), []byte("# nixperf: ignore-file[PERF078]\n{ inputs.tool.url = \"github:example/tool\"; outputs = { ... }: {}; }\n"))
	if err != nil {
		t.Fatalf("AuditFlakeLockWithFlakeNix failed: %v", err)
	}
	if allSupp.DuplicateNixpkgsCount != 0 || allSupp.EstimatedRAMSaveCppMin != 0 {
		t.Errorf("expected 0 active duplicates under ignore-file[PERF078], got %+v", allSupp)
	}
}

func TestRun_HardConstraintNeverEditsFlakeNixForPERF078(t *testing.T) {
	dir := t.TempDir()
	flakeNix := `{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    other.url = "github:example/other";
  };
  outputs = { self, nixpkgs, other }: {};
}
`
	flakeLock := `{
  "nodes": {
    "root": { "inputs": { "nixpkgs": "nixpkgs", "other": "other" } },
    "nixpkgs": { "locked": { "lastModified": 1800000000, "owner": "NixOS", "repo": "nixpkgs", "rev": "aaaaaaa1", "type": "github" } },
    "nixpkgs_2": { "locked": { "lastModified": 1799800000, "owner": "NixOS", "repo": "nixpkgs", "rev": "bbbbbbb2", "type": "github" } },
    "other": { "inputs": { "nixpkgs": "nixpkgs_2" }, "locked": { "lastModified": 1799900000, "owner": "example", "repo": "other", "rev": "ccccccc3", "type": "github" } }
  },
  "root": "root",
  "version": 7
}
`
	helperNix := `{ lib, xs }: builtins.map (x: lib.hasPrefix "a" x && lib.hasSuffix "b" x) xs`

	flakeNixPath := filepath.Join(dir, "flake.nix")
	flakeLockPath := filepath.Join(dir, "flake.lock")
	helperNixPath := filepath.Join(dir, "helper.nix")

	if err := os.WriteFile(flakeNixPath, []byte(flakeNix), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flakeLockPath, []byte(flakeLock), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helperNixPath, []byte(helperNix), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. DryRun should NOT modify any file on disk, while producing diffs & advisory flake audit.
	dryRep, err := Run(Options{
		Paths:             []string{dir},
		Apply:             true,
		DryRun:            true,
		IncludeFlakeAudit: true,
	})
	if err != nil {
		t.Fatalf("DryRun failed: %v", err)
	}
	if dryRep.Applied || !dryRep.DryRun {
		t.Errorf("expected DryRun=true, Applied=false; got %+v", dryRep)
	}
	if dryRep.FilesChanged != 1 || len(dryRep.FlakeAudits) != 1 {
		t.Errorf("expected 1 changed file and 1 flake audit, got files=%d audits=%d", dryRep.FilesChanged, len(dryRep.FlakeAudits))
	}
	if afterHelper, _ := os.ReadFile(helperNixPath); string(afterHelper) != helperNix {
		t.Errorf("DryRun modified helper.nix!")
	}

	// 2. Apply=true (DryRun=false) MUST refactor helper.nix, and MUST NEVER touch flake.nix or flake.lock!
	applyRep, err := Run(Options{
		Paths:             []string{dir},
		Apply:             true,
		DryRun:            false,
		IncludeFlakeAudit: true,
	})
	if err != nil {
		t.Fatalf("Apply Run failed: %v", err)
	}
	if !applyRep.Applied || applyRep.FilesChanged != 1 {
		t.Errorf("expected Applied=true, FilesChanged=1; got %+v", applyRep)
	}
	if afterFlakeNix, _ := os.ReadFile(flakeNixPath); string(afterFlakeNix) != flakeNix {
		t.Fatalf("HARD CONSTRAINT VIOLATION: flake.nix was modified during Apply+IncludeFlakeAudit!")
	}
	if afterFlakeLock, _ := os.ReadFile(flakeLockPath); string(afterFlakeLock) != flakeLock {
		t.Fatalf("HARD CONSTRAINT VIOLATION: flake.lock was modified!")
	}
	if afterHelper, _ := os.ReadFile(helperNixPath); !strings.Contains(string(afterHelper), "inherit (lib) hasPrefix hasSuffix;") {
		t.Errorf("expected helper.nix to be refactored on disk, got:\n%s", afterHelper)
	}

	// 3. Verify FormatLLM, FormatJSON, FormatText outputs.
	llmOut := FormatLLM(applyRep)
	if !strings.Contains(llmOut, "# Nix Structural Refactoring Report") ||
		!strings.Contains(llmOut, "```diff") ||
		!strings.Contains(llmOut, "Advisory Only") ||
		!strings.Contains(llmOut, `inputs.other.inputs.nixpkgs.follows = "nixpkgs";`) {
		t.Errorf("FormatLLM missing expected sections:\n%s", llmOut)
	}

	jsonOut, err := FormatJSON(applyRep)
	if err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	var roundTrip Report
	if err := json.Unmarshal([]byte(jsonOut), &roundTrip); err != nil {
		t.Fatalf("FormatJSON output invalid JSON: %v\n%s", err, jsonOut)
	}
	if roundTrip.TotalChanges != 1 || len(roundTrip.FlakeAudits) != 1 || !roundTrip.FlakeAudits[0].AdvisoryOnly {
		t.Errorf("unexpected JSON round-trip: %+v", roundTrip)
	}

	textOut := FormatText(applyRep)
	if !strings.Contains(textOut, "ADVISORY ONLY") || !strings.Contains(textOut, "PERF112") {
		t.Errorf("FormatText missing expected sections:\n%s", textOut)
	}
}

func TestAuditFlakeLock_EdgeCases(t *testing.T) {
	t.Run("cyclic follows terminates safely", func(t *testing.T) {
		cyclic := `{
  "nodes": {
    "root": { "inputs": { "a": ["b"], "b": ["a"] } }
  },
  "root": "root",
  "version": 7
}`
		rep, err := AuditFlakeLockBytes("cyclic.lock", []byte(cyclic))
		if err != nil {
			t.Fatalf("unexpected error on cyclic lock: %v", err)
		}
		if rep.DuplicateNixpkgsCount != 0 {
			t.Errorf("expected 0 duplicates, got %d", rep.DuplicateNixpkgsCount)
		}
	})

	t.Run("no nixpkgs inputs returns clean zero report", func(t *testing.T) {
		minimal := `{
  "nodes": {
    "root": { "inputs": { "systems": "systems" } },
    "systems": { "locked": { "lastModified": 1700000000, "owner": "nix-systems", "repo": "default", "rev": "abc1234", "type": "github" } }
  },
  "root": "root",
  "version": 7
}`
		rep, err := AuditFlakeLockBytes("minimal.lock", []byte(minimal))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.TotalNixpkgsNodes != 0 || rep.DuplicateNixpkgsCount != 0 || rep.EstimatedRAMSaveCppMin != 0 {
			t.Errorf("expected zero nixpkgs stats, got %+v", rep)
		}
	})

	t.Run("invalid JSON returns error", func(t *testing.T) {
		if _, err := AuditFlakeLockBytes("bad.lock", []byte(`{not json`)); err == nil {
			t.Errorf("expected error for invalid JSON")
		}
	})
}
