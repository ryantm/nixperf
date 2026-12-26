package buildfix

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/closure"
)

func verifyNixParseLive(t *testing.T, src []byte, label string) {
	t.Helper()
	instBin, err := exec.LookPath("nix-instantiate")
	if err != nil {
		return
	}
	cmd := exec.Command(instBin, "--parse", "-")
	cmd.Stdin = bytes.NewReader(src)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: nix-instantiate --parse failed: %v\nstderr: %s\nsource:\n%s",
			label, err, stderr.String(), string(src))
	}
}

func TestAdversarialAll9FixKindsTrickyShapesAndIdempotence(t *testing.T) {
	type testCase struct {
		name           string
		fixKind        string
		ruleID         string
		src            string
		wantPlanned    bool
		wantContains   []string
		wantNotContain []string
	}

	cases := []testCase{
		// 1. enable_parallel_building across tricky Nix shapes
		{
			name:        "enable_parallel_building_finalAttrs",
			fixKind:     FixEnableParallelBuilding,
			ruleID:      "BLD005",
			src:         "{ stdenv }:\nstdenv.mkDerivation (finalAttrs: {\n  pname = \"fin\";\n  version = \"1.0\";\n})\n",
			wantPlanned: true,
			wantContains: []string{
				"finalAttrs: {",
				"enableParallelBuilding = true;",
			},
		},
		{
			name:        "enable_parallel_building_rec_attrset",
			fixKind:     FixEnableParallelBuilding,
			ruleID:      "BLD005",
			src:         "{ stdenv }:\nstdenv.mkDerivation rec {\n  pname = \"recpkg\";\n  version = \"1.0\";\n}\n",
			wantPlanned: true,
			wantContains: []string{
				"rec {",
				"enableParallelBuilding = true;",
			},
		},
		{
			name:        "enable_parallel_building_overrideAttrs",
			fixKind:     FixEnableParallelBuilding,
			ruleID:      "BLD005",
			src:         "final: prev: {\n  foo = prev.foo.overrideAttrs (old: {\n    makeFlags = [ \"PREFIX=$(out)\" ];\n  });\n}\n",
			wantPlanned: true,
			wantContains: []string{
				"overrideAttrs (old: {",
				"enableParallelBuilding = true;",
			},
		},
		{
			name:        "enable_parallel_building_explicit_false_must_skip",
			fixKind:     FixEnableParallelBuilding,
			ruleID:      "BLD005",
			src:         "{ stdenv }:\nstdenv.mkDerivation {\n  pname = \"serial\";\n  enableParallelBuilding = false;\n}\n",
			wantPlanned: false,
		},
		{
			name:        "enable_parallel_building_single_line_tight_tokens",
			fixKind:     FixEnableParallelBuilding,
			ruleID:      "BLD005",
			src:         `{stdenv}:stdenv.mkDerivation{pname="x";}`,
			wantPlanned: true,
			wantContains: []string{
				`pname="x";`,
				`enableParallelBuilding = true;`,
			},
		},
		{
			name:        "enable_parallel_building_inline_and_block_comments",
			fixKind:     FixEnableParallelBuilding,
			ruleID:      "BLD005",
			src:         "{ stdenv }:\nstdenv.mkDerivation {\n  pname = \"cmt\"; # inline comment\n  /* block\n     comment */\n}\n",
			wantPlanned: true,
			wantContains: []string{
				"# inline comment",
				"/* block\n     comment */",
				"enableParallelBuilding = true;",
			},
		},

		// 2. enable_parallel_checking
		{
			name:        "enable_parallel_checking_single_line",
			fixKind:     FixEnableParallelChecking,
			ruleID:      "BLD008",
			src:         `{ stdenv }: stdenv.mkDerivation { pname = "chk"; doCheck = true; }`,
			wantPlanned: true,
			wantContains: []string{
				`doCheck = true;`,
				`enableParallelChecking = true;`,
			},
		},
		{
			name:        "enable_parallel_checking_explicit_false_must_skip",
			fixKind:     FixEnableParallelChecking,
			ruleID:      "BLD008",
			src:         "{ stdenv }:\nstdenv.mkDerivation {\n  pname = \"chk\";\n  doCheck = true;\n  enableParallelChecking = false;\n}\n",
			wantPlanned: false,
		},

		// 3. stdenv_nocc
		{
			name:        "stdenv_nocc_adds_formal_and_rewrites",
			fixKind:     FixStdenvNoCC,
			ruleID:      "BLD006",
			src:         "{ stdenv, lib }:\nstdenv.mkDerivation {\n  pname = \"script\";\n  dontBuild = true;\n}\n",
			wantPlanned: true,
			wantContains: []string{
				"{ stdenv, stdenvNoCC, lib }:",
				"stdenvNoCC.mkDerivation {",
			},
		},
		{
			name:        "stdenv_nocc_shadowed_by_let_must_skip",
			fixKind:     FixStdenvNoCC,
			ruleID:      "BLD006",
			src:         "{ stdenv, lib }:\nlet\n  stdenvNoCC = \"shadow\";\nin\nstdenv.mkDerivation {\n  pname = \"shadowed\";\n  dontBuild = true;\n}\n",
			wantPlanned: false,
		},
		{
			name:        "stdenv_nocc_shadowed_by_dotted_let_must_skip",
			fixKind:     FixStdenvNoCC,
			ruleID:      "BLD006",
			src:         "{ stdenv }:\nlet\n  stdenvNoCC.foo = 1;\nin\nstdenv.mkDerivation {\n  pname = \"dotted-shadow-nocc\";\n  dontBuild = true;\n}\n",
			wantPlanned: false,
		},
		{
			name:        "stdenv_nocc_shadowed_stdenv_must_skip",
			fixKind:     FixStdenvNoCC,
			ruleID:      "BLD006",
			src:         "{ stdenv, customStdenv }:\nlet\n  stdenv = customStdenv;\nin\nstdenv.mkDerivation {\n  pname = \"custom-stdenv\";\n  dontBuild = true;\n}\n",
			wantPlanned: false,
		},
		{
			name:        "stdenv_nocc_llvmPackages_non_pkgs_prefix_must_skip",
			fixKind:     FixStdenvNoCC,
			ruleID:      "BLD006",
			src:         "{ pkgs }:\npkgs.llvmPackages.stdenv.mkDerivation {\n  pname = \"llvm-stdenv\";\n  dontBuild = true;\n}\n",
			wantPlanned: false,
		},
		{
			name:        "stdenv_nocc_multiline_default_formal",
			fixKind:     FixStdenvNoCC,
			ruleID:      "BLD006",
			src:         "{\n  stdenv ? (import <nixpkgs> {\n  }).stdenv,\n  lib\n}:\nstdenv.mkDerivation {\n  pname = \"default-ml\";\n  dontBuild = true;\n}\n",
			wantPlanned: true,
			wantContains: []string{
				"stdenvNoCC,",
				"stdenvNoCC.mkDerivation {",
			},
		},

		// 4. clean_source
		{
			name:        "clean_source_finalAttrs_and_comment",
			fixKind:     FixCleanSource,
			ruleID:      "BLD001",
			src:         "{ stdenv, lib }:\nstdenv.mkDerivation (finalAttrs: {\n  pname = \"cs\";\n  src = ./.; /* root */\n})\n",
			wantPlanned: true,
			wantContains: []string{
				"src = lib.cleanSource ./.; /* root */",
			},
		},
		{
			name:        "clean_source_shadowed_lib_in_let_must_skip",
			fixKind:     FixCleanSource,
			ruleID:      "BLD001",
			src:         "{ stdenv, lib }:\nlet\n  lib = \"not-lib\";\nin\nstdenv.mkDerivation {\n  pname = \"cs-shadow\";\n  src = ./.;\n}\n",
			wantPlanned: false,
		},
		{
			name:        "clean_source_shadowed_lib_in_rec_must_skip",
			fixKind:     FixCleanSource,
			ruleID:      "BLD001",
			src:         "{ stdenv, lib }:\nstdenv.mkDerivation rec {\n  pname = \"cs-rec-shadow\";\n  lib = \"not-lib\";\n  src = ./.;\n}\n",
			wantPlanned: false,
		},
		{
			name:        "clean_source_shadowed_lib_by_dotted_let_must_skip",
			fixKind:     FixCleanSource,
			ruleID:      "BLD001",
			src:         "{ stdenv }:\nlet\n  lib.foo = 1;\nin\nstdenv.mkDerivation {\n  pname = \"cs-dotted-shadow\";\n  src = ./.;\n}\n",
			wantPlanned: false,
		},

		// 5. prefer_local_build
		{
			name:        "prefer_local_build_single_line",
			fixKind:     FixPreferLocalBuild,
			ruleID:      "BLD003",
			src:         `{ stdenv }: stdenv.mkDerivation { pname = "glue"; }`,
			wantPlanned: true,
			wantContains: []string{
				"preferLocalBuild = true;",
				"allowSubstitutes = false;",
			},
		},

		// 6. allow_substitutes
		{
			name:           "allow_substitutes_removes_false_cleanly",
			fixKind:        FixAllowSubstitutes,
			ruleID:         "BLD003",
			src:            "{ stdenv }:\nstdenv.mkDerivation {\n  pname = \"heavy\";\n  allowSubstitutes = false;\n}\n",
			wantPlanned:    true,
			wantNotContain: []string{"allowSubstitutes"},
		},
		{
			name:        "allow_substitutes_with_comment_must_skip",
			fixKind:     FixAllowSubstitutes,
			ruleID:      "BLD003",
			src:         "{ stdenv }:\nstdenv.mkDerivation {\n  pname = \"heavy\";\n  allowSubstitutes = false; # intentional secret\n}\n",
			wantPlanned: false,
		},

		// 7. dont_configure
		{
			name:        "dont_configure_rec",
			fixKind:     FixDontConfigure,
			ruleID:      "BLD007",
			src:         "{ stdenvNoCC }:\nstdenvNoCC.mkDerivation rec {\n  pname = \"pre\";\n  installPhase = \"cp a $out\";\n}\n",
			wantPlanned: true,
			wantContains: []string{
				"dontConfigure = true;",
			},
		},

		// 8. dont_build
		{
			name:        "dont_build_single_line",
			fixKind:     FixDontBuild,
			ruleID:      "BLD007",
			src:         `{ stdenvNoCC }: stdenvNoCC.mkDerivation { pname = "pre"; dontConfigure = true; }`,
			wantPlanned: true,
			wantContains: []string{
				"dontBuild = true;",
			},
		},

		// 9. add_ninja
		{
			name:        "add_ninja_tight_list_and_with_pkgs",
			fixKind:     FixAddNinja,
			ruleID:      "BLD011",
			src:         "{ stdenv, pkgs }:\nstdenv.mkDerivation {\n  pname = \"cm\";\n  nativeBuildInputs = with pkgs; [cmake];\n}\n",
			wantPlanned: true,
			wantContains: []string{
				"[cmake ninja]",
			},
		},
		{
			name:        "add_ninja_shadowed_by_let_must_skip",
			fixKind:     FixAddNinja,
			ruleID:      "BLD011",
			src:         "{ stdenv, pkgs }:\nlet\n  ninja = \"shadow\";\nin\nstdenv.mkDerivation {\n  pname = \"cm-shadow\";\n  nativeBuildInputs = with pkgs; [ cmake ];\n}\n",
			wantPlanned: false,
		},
		{
			name:        "add_ninja_shadowed_by_dotted_let_must_skip",
			fixKind:     FixAddNinja,
			ruleID:      "BLD011",
			src:         "{ stdenv, cmake }:\nlet\n  ninja.foo = 1;\nin\nstdenv.mkDerivation {\n  pname = \"cm-dotted-shadow\";\n  nativeBuildInputs = [ cmake ];\n}\n",
			wantPlanned: false,
		},
	}

	// Verify all 9 FixKinds are covered by this table.
	covered := make(map[string]bool)
	for _, tc := range cases {
		covered[tc.fixKind] = true
	}
	for _, k := range SupportedFixKinds() {
		if !covered[k] {
			t.Fatalf("adversarial suite missing FixKind %q", k)
		}
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fp := filepath.Join(dir, "pkg.nix")
			if err := os.WriteFile(fp, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			sites, errs := IndexFile(fp, []byte(tc.src))
			if len(errs) != 0 || len(sites) == 0 {
				t.Fatalf("IndexFile failed: errs=%v sites=%d", errs, len(sites))
			}
			scope := ScopeUser
			if sites[0].IsOverlay {
				scope = ScopeOverlay
			}
			traced := []TracedFinding{{
				Finding: closure.BuildFinding{
					RuleID:      tc.ruleID,
					DrvName:     sites[0].Name,
					Pname:       sites[0].Pname,
					AutoFixable: true,
					FixKind:     tc.fixKind,
				},
				Scope:       scope,
				File:        fp,
				Line:        sites[0].Line,
				Col:         sites[0].Col,
				MatchMethod: MatchASTIndex,
				Site:        sites[0],
			}}

			plan, err := PlanFixes(traced)
			if err != nil {
				t.Fatalf("PlanFixes: %v", err)
			}

			if !tc.wantPlanned {
				if plan.PlannedCount != 0 || len(plan.Patches) != 0 {
					after := ""
					if len(plan.Patches) > 0 {
						after = string(plan.Patches[0].AfterBytes)
					}
					t.Fatalf("expected fix %q to be SKIPPED, but got planned=%d patches=%d\nafter:\n%s",
						tc.fixKind, plan.PlannedCount, len(plan.Patches), after)
				}
				return
			}

			if plan.PlannedCount != 1 || len(plan.Patches) != 1 {
				t.Fatalf("expected 1 planned fix & patch, got planned=%d patches=%d fixes=%+v",
					plan.PlannedCount, len(plan.Patches), plan.Fixes)
			}
			patch := plan.Patches[0]
			if !patch.ParseOK || !patch.Idempotent {
				t.Fatalf("expected ParseOK & Idempotent true, got parse=%v idemp=%v", patch.ParseOK, patch.Idempotent)
			}

			after := string(patch.AfterBytes)
			for _, w := range tc.wantContains {
				if !strings.Contains(after, w) {
					t.Errorf("rewritten file missing %q:\n%s", w, after)
				}
			}
			for _, f := range tc.wantNotContain {
				if strings.Contains(after, f) {
					t.Errorf("rewritten file should not contain %q:\n%s", f, after)
				}
			}

			// Live nix-instantiate --parse - check (guarded on PATH).
			verifyNixParseLive(t, patch.AfterBytes, tc.name)

			// Strict pass-2 idempotence check!
			sites2, errs2 := IndexFile(fp, patch.AfterBytes)
			if len(errs2) != 0 || len(sites2) == 0 {
				t.Fatalf("pass-2 IndexFile failed: errs=%v sites=%d", errs2, len(sites2))
			}
			traced2 := []TracedFinding{traced[0]}
			traced2[0].Site = sites2[0]
			plan2, err := PlanFixes(traced2)
			if err != nil {
				t.Fatalf("pass-2 PlanFixes: %v", err)
			}
			if plan2.PlannedCount != 0 || len(plan2.Patches) != 0 {
				t.Fatalf("pass-2 NOT idempotent: planned=%d patches=%d\npass1:\n%s",
					plan2.PlannedCount, len(plan2.Patches), after)
			}
		})
	}
}

func TestAdversarialMultiFixSingleFileAndUpstreamRefusal(t *testing.T) {
	t.Run("simultaneous_fixes_on_two_drvs_in_one_file", func(t *testing.T) {
		dir := t.TempDir()
		src := `{ stdenv, lib, cmake, ninja }:
{
  appA = stdenv.mkDerivation {
    pname = "app-a";
    version = "1.0";
    src = ./a;
    nativeBuildInputs = [ cmake ];
    doCheck = true;
    allowSubstitutes = false;
  };
  appB = stdenv.mkDerivation (finalAttrs: {
    pname = "app-b";
    version = "2.0";
    dontBuild = true;
    installPhase = "cp x $out";
  });
}
`
		fp := filepath.Join(dir, "multi.nix")
		if err := os.WriteFile(fp, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		sites, errs := IndexFile(fp, []byte(src))
		if len(errs) != 0 || len(sites) != 2 {
			t.Fatalf("expected 2 sites, got %d (errs=%v)", len(sites), errs)
		}

		var siteA, siteB *IndexedDrvSite
		for _, s := range sites {
			if s.Pname == "app-a" {
				siteA = s
			} else if s.Pname == "app-b" {
				siteB = s
			}
		}
		if siteA == nil || siteB == nil {
			t.Fatalf("missing siteA or siteB: %+v", sites)
		}

		mk := func(s *IndexedDrvSite, ruleID, kind string) TracedFinding {
			return TracedFinding{
				Finding: closure.BuildFinding{
					RuleID:      ruleID,
					DrvName:     s.Name,
					Pname:       s.Pname,
					AutoFixable: true,
					FixKind:     kind,
				},
				Scope:       ScopeUser,
				File:        fp,
				Line:        s.Line,
				Col:         s.Col,
				MatchMethod: MatchASTIndex,
				Site:        s,
			}
		}

		traced := []TracedFinding{
			mk(siteA, "BLD001", FixCleanSource),
			mk(siteA, "BLD005", FixEnableParallelBuilding),
			mk(siteA, "BLD008", FixEnableParallelChecking),
			mk(siteA, "BLD011", FixAddNinja),
			mk(siteA, "BLD003", FixAllowSubstitutes),
			mk(siteB, "BLD006", FixStdenvNoCC),
			mk(siteB, "BLD007", FixDontConfigure),
		}

		plan, err := PlanFixes(traced)
		if err != nil {
			t.Fatalf("PlanFixes: %v", err)
		}
		if plan.PlannedCount != 7 || len(plan.Patches) != 1 {
			t.Fatalf("expected 7 planned fixes in 1 patch, got planned=%d patches=%d fixes=%+v",
				plan.PlannedCount, len(plan.Patches), plan.Fixes)
		}
		verifyNixParseLive(t, plan.Patches[0].AfterBytes, "multi-drv-simultaneous")
	})

	t.Run("nix_store_and_outside_workspace_refusal", func(t *testing.T) {
		ws := t.TempDir()
		outside := t.TempDir()

		outsideFile := filepath.Join(outside, "ext.nix")
		extSrc := "{ stdenv }:\nstdenv.mkDerivation { pname = \"ext\"; version = \"1.0\"; }\n"
		if err := os.WriteFile(outsideFile, []byte(extSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		outsideSites, _ := IndexFile(outsideFile, []byte(extSrc))

		finding := closure.BuildFinding{
			RuleID:      "BLD005",
			DrvPath:     "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-ext-1.0.drv",
			DrvName:     "ext-1.0",
			Pname:       "ext",
			AutoFixable: true,
			FixKind:     FixEnableParallelBuilding,
		}

		// 1. Outside workspace via Channel 1 positions must be classified upstream and refused.
		rep, err := TraceFindings(context.Background(), TraceOptions{
			WorkspaceRoot: ws,
			Positions: map[string]SourceLocation{
				finding.DrvPath: {DrvPath: finding.DrvPath, File: outsideFile, Line: 2, Method: MatchMetaPosition},
			},
		}, nil, []closure.BuildFinding{finding})
		if err != nil {
			t.Fatalf("TraceFindings: %v", err)
		}
		if rep.UpstreamCount != 1 || rep.UserCount != 0 || rep.Traced[0].Scope != ScopeUpstream {
			t.Fatalf("expected outside-workspace file to be ScopeUpstream, got %+v", rep.Traced[0])
		}
		plan, err := PlanFixes(rep.Traced)
		if err != nil {
			t.Fatalf("PlanFixes: %v", err)
		}
		if plan.PlannedCount != 0 || len(plan.Patches) != 0 {
			t.Fatalf("refusal failed for outside-workspace file: %+v", plan)
		}

		// 2. /nix/store path must be refused even if forged as ScopeUser.
		forgedStore := []TracedFinding{{
			Finding: finding,
			Scope:   ScopeUser,
			File:    "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-source/pkg.nix",
			Line:    2,
			Site:    outsideSites[0],
		}}
		planStore, err := PlanFixes(forgedStore)
		if err != nil {
			t.Fatalf("PlanFixes forged store: %v", err)
		}
		if planStore.PlannedCount != 0 || len(planStore.Patches) != 0 {
			t.Fatalf("PlanFixes failed to refuse /nix/store path: %+v", planStore)
		}

		// 3. Path traversal into /nix/store/../nix/store/... must also be refused.
		forgedTraversal := &FixPlan{
			Patches: []FilePatch{{
				File:       "/tmp/../nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-source/pkg.nix",
				Scope:      ScopeUser,
				AfterBytes: []byte("{}"),
				ParseOK:    true,
				Idempotent: true,
			}},
		}
		if _, err := ApplyFixes(forgedTraversal, true); err == nil {
			t.Fatalf("ApplyFixes failed to refuse cleaned /nix/store traversal path")
		}
	})
}

func TestAdversarialLiveDifferentialDrvParity(t *testing.T) {
	instBin, err := exec.LookPath("nix-instantiate")
	if err != nil {
		t.Skip("nix-instantiate not found in PATH")
	}

	// Verify <nixpkgs> is resolvable before running live stdenv.mkDerivation differential tests.
	probeCmd := exec.Command(instBin, "--eval", "-E", "(import <nixpkgs> {}).stdenv.name")
	if out, err := probeCmd.CombinedOutput(); err != nil {
		t.Skipf("<nixpkgs> unavailable for live stdenv parity tests: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	ctx := context.Background()

	// Create a real local source dir with a cache-busting .git dir and a real source file.
	ws := t.TempDir()
	srcDir := filepath.Join(ws, "mysrc")
	if err := os.MkdirAll(filepath.Join(srcDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "hello.sh"), []byte("#!/bin/sh\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	diffCases := []struct {
		name        string
		fixKind     string
		ruleID      string
		beforeNix   string
		checkParity func(t *testing.T, p *DrvParitySummary)
	}{
		{
			name:    "enableParallelBuilding_live_stdenv",
			fixKind: FixEnableParallelBuilding,
			ruleID:  "BLD005",
			beforeNix: `{ stdenv, lib }:
stdenv.mkDerivation {
  pname = "diff-par";
  version = "1.0";
  src = ./mysrc;
}
`,
			checkParity: func(t *testing.T, p *DrvParitySummary) {
				found := false
				for _, e := range p.EnvAdded {
					if e.Key == "enableParallelBuilding" && e.After == "1" {
						found = true
					}
				}
				if !found {
					t.Errorf("expected enableParallelBuilding=1 in EnvAdded, got %+v", p.EnvAdded)
				}
			},
		},
		{
			name:    "cleanSource_live_stdenv",
			fixKind: FixCleanSource,
			ruleID:  "BLD001",
			beforeNix: `{ stdenv, lib }:
stdenv.mkDerivation {
  pname = "diff-clean";
  version = "1.0";
  src = ./mysrc;
}
`,
			checkParity: func(t *testing.T, p *DrvParitySummary) {
				if p.BeforeDrvPath == p.AfterDrvPath {
					t.Errorf("expected cleanSource rewrite to produce a different (filtered) .drv path")
				}
				foundSrc := false
				for _, e := range p.EnvChanged {
					if e.Key == "src" && e.Before != e.After {
						foundSrc = true
					}
				}
				if !foundSrc {
					t.Errorf("expected src env change after cleanSource, got %+v", p.EnvChanged)
				}
			},
		},
		{
			name:    "stdenvNoCC_live_stdenv",
			fixKind: FixStdenvNoCC,
			ruleID:  "BLD006",
			beforeNix: `{ stdenv, lib }:
stdenv.mkDerivation {
  pname = "diff-nocc";
  version = "1.0";
  src = ./mysrc;
  dontBuild = true;
}
`,
			checkParity: func(t *testing.T, p *DrvParitySummary) {
				foundStdenv := false
				for _, e := range p.EnvChanged {
					if e.Key == "stdenv" && strings.Contains(strings.ToLower(e.After), "no-cc") {
						foundStdenv = true
					}
				}
				if !foundStdenv {
					t.Errorf("expected stdenv to switch to no-cc, got EnvChanged=%+v", p.EnvChanged)
				}
			},
		},
		{
			name:    "addNinja_live_stdenv",
			fixKind: FixAddNinja,
			ruleID:  "BLD011",
			beforeNix: `{ stdenv, cmake, ninja }:
stdenv.mkDerivation {
  pname = "diff-ninja";
  version = "1.0";
  src = ./mysrc;
  nativeBuildInputs = [ cmake ];
}
`,
			checkParity: func(t *testing.T, p *DrvParitySummary) {
				foundNinja := false
				for _, dep := range p.InputDrvsAdded {
					if strings.Contains(strings.ToLower(dep), "ninja") {
						foundNinja = true
					}
				}
				if !foundNinja {
					t.Errorf("expected ninja in InputDrvsAdded, got %+v", p.InputDrvsAdded)
				}
			},
		},
	}

	for _, dc := range diffCases {
		t.Run(dc.name, func(t *testing.T) {
			beforePath := filepath.Join(ws, dc.name+"-before.nix")
			afterPath := filepath.Join(ws, dc.name+"-after.nix")
			if err := os.WriteFile(beforePath, []byte(dc.beforeNix), 0o644); err != nil {
				t.Fatal(err)
			}

			sites, errs := IndexFile(beforePath, []byte(dc.beforeNix))
			if len(errs) != 0 || len(sites) != 1 {
				t.Fatalf("IndexFile failed: errs=%v sites=%d", errs, len(sites))
			}
			plan, err := PlanFixes([]TracedFinding{{
				Finding: closure.BuildFinding{
					RuleID:      dc.ruleID,
					DrvName:     sites[0].Name,
					Pname:       sites[0].Pname,
					AutoFixable: true,
					FixKind:     dc.fixKind,
				},
				Scope:       ScopeUser,
				File:        beforePath,
				Line:        sites[0].Line,
				Col:         sites[0].Col,
				MatchMethod: MatchASTIndex,
				Site:        sites[0],
			}})
			if err != nil {
				t.Fatalf("PlanFixes: %v", err)
			}
			if len(plan.Patches) != 1 {
				t.Fatalf("expected 1 patch, got %d (fixes=%+v)", len(plan.Patches), plan.Fixes)
			}
			if err := os.WriteFile(afterPath, plan.Patches[0].AfterBytes, 0o644); err != nil {
				t.Fatal(err)
			}

			beforeExpr := `let pkgs = import <nixpkgs> {}; in pkgs.callPackage ` + beforePath + ` {}`
			afterExpr := `let pkgs = import <nixpkgs> {}; in pkgs.callPackage ` + afterPath + ` {}`

			res, err := VerifyDrvParity(ctx, beforeExpr, afterExpr)
			if err != nil {
				t.Fatalf("VerifyDrvParity failed: %v (res=%+v)\nafter:\n%s", err, res, string(plan.Patches[0].AfterBytes))
			}
			if !res.Passed || res.Parity == nil {
				t.Fatalf("VerifyDrvParity did not pass: %+v", res)
			}
			if !res.Parity.NameMatch || !res.Parity.OutputsMatch || !res.Parity.SystemMatch {
				t.Errorf("structural parity broken: %+v", res.Parity)
			}
			dc.checkParity(t, res.Parity)
		})
	}
}
