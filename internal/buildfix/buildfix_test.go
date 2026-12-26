package buildfix

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/closure"
	"github.com/ryantm/nixperf/internal/nixparse"
)

func writeTempFile(t *testing.T, dir, rel, content string) string {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	return full
}

func TestParseMetaPosition(t *testing.T) {
	cases := []struct {
		in   string
		file string
		line int
		ok   bool
	}{
		{"/home/user/repo/pkg.nix:42", "/home/user/repo/pkg.nix", 42, true},
		{"/nix/store/abcd-source/pkgs/foo/default.nix:12", "/nix/store/abcd-source/pkgs/foo/default.nix", 12, true},
		{"/weird:dir/file.nix:7", "/weird:dir/file.nix", 7, true},
		{"/no/line", "", 0, false},
		{"/zero/line:0", "", 0, false},
		{"/bad/line:abc", "", 0, false},
		{"", "", 0, false},
	}
	for _, tc := range cases {
		f, ln, ok := ParseMetaPosition(tc.in)
		if ok != tc.ok || f != tc.file || ln != tc.line {
			t.Errorf("ParseMetaPosition(%q) = (%q, %d, %v), want (%q, %d, %v)",
				tc.in, f, ln, ok, tc.file, tc.line, tc.ok)
		}
	}
}

func TestIndexWorkspaceBuildersAndOverlays(t *testing.T) {
	root := t.TempDir()

	writeTempFile(t, root, "pkgs/classic.nix", `{ stdenv, lib, cmake }:
stdenv.mkDerivation {
  pname = "classic-app";
  version = "1.2.3";
  src = ./classic;
  nativeBuildInputs = [ cmake ];
}
`)

	writeTempFile(t, root, "pkgs/finalattrs.nix", `{ stdenv, lib }:
stdenv.mkDerivation (finalAttrs: {
  pname = "modern-app";
  version = "2.0.0";
  src = ./modern;
  meta.mainProgram = finalAttrs.pname;
})
`)

	writeTempFile(t, root, "pkgs/builders.nix", `{ pkgs, stdenvNoCC, buildGoModule, buildRustPackage, buildPythonPackage, runCommand, runCommandCC, writeShellApplication, writeText }:
let
  pname = "let-go-app";
  version = "0.5.0";
in {
  goApp = buildGoModule {
    inherit pname version;
    src = ./go;
    vendorHash = null;
  };
  rustApp = buildRustPackage {
    pname = "rust-tool";
    version = "0.1.0";
    src = ./rust;
  };
  pyApp = buildPythonPackage {
    pname = "py-tool";
    version = "0.2.0";
    src = ./py;
  };
  rc = runCommand "gen-cfg" { preferLocalBuild = false; } ''
    echo hi > $out
  '';
  rcCC = runCommandCC "cc-helper" {} ''
    cc --version > $out
  '';
  shApp = writeShellApplication {
    name = "my-cli";
    text = "echo ok";
  };
  txt = writeText "hello.txt" "hello world";
  nocc = stdenvNoCC.mkDerivation {
    name = "assets-1.0";
    src = ./assets;
  };
  raw = derivation {
    name = "raw-drv";
    system = "x86_64-linux";
    builder = "/bin/sh";
  };
}
`)

	writeTempFile(t, root, "overlays/default.nix", `final: prev: {
  upstreamPkg = prev.upstreamPkg.overrideAttrs (old: {
    nativeBuildInputs = (old.nativeBuildInputs or []) ++ [ final.cmake ];
  });
  overridden = prev.otherPkg.override {
    enableFoo = true;
  };
}
`)

	// Ignored directory (default skip & custom exclude).
	writeTempFile(t, root, "node_modules/ignored.nix", `{ stdenv }: stdenv.mkDerivation { pname = "ignored-nm"; }`)
	writeTempFile(t, root, "generated/skipme.nix", `{ stdenv }: stdenv.mkDerivation { pname = "ignored-ex"; }`)

	idx, err := IndexWorkspace(root, []string{"generated"})
	if err != nil {
		t.Fatalf("IndexWorkspace: %v", err)
	}
	if idx.Files != 4 {
		t.Fatalf("indexed %d files, want 4", idx.Files)
	}
	if len(idx.ParseErrors) != 0 {
		t.Fatalf("unexpected parse errors: %v", idx.ParseErrors)
	}

	// Verify classic mkDerivation.
	classic := idx.ByPname["classic-app"]
	if len(classic) != 1 {
		t.Fatalf("classic-app sites = %d, want 1", len(classic))
	}
	if classic[0].UsesFinalAttrs || classic[0].IsOverlay || classic[0].Name != "classic-app-1.2.3" || classic[0].SrcPath != "./classic" {
		t.Errorf("unexpected classic site: %+v", classic[0])
	}
	if len(classic[0].FormalArgs) != 3 {
		t.Errorf("classic formal args = %v, want 3", classic[0].FormalArgs)
	}

	// Verify finalAttrs mkDerivation.
	modern := idx.ByPname["modern-app"]
	if len(modern) != 1 {
		t.Fatalf("modern-app sites = %d, want 1", len(modern))
	}
	if !modern[0].UsesFinalAttrs || modern[0].FinalAttrsParam != "finalAttrs" {
		t.Errorf("expected UsesFinalAttrs=true, FinalAttrsParam=finalAttrs; got %+v", modern[0])
	}

	// Verify let-inherited pname/version in buildGoModule.
	if len(idx.ByPname["let-go-app"]) != 1 || idx.ByPname["let-go-app"][0].Name != "let-go-app-0.5.0" {
		t.Errorf("let-go-app not resolved cleanly: %+v", idx.ByPname["let-go-app"])
	}

	// Verify all other builders indexed.
	for _, wantName := range []string{"rust-tool-0.1.0", "py-tool-0.2.0", "gen-cfg", "cc-helper", "my-cli", "hello.txt", "assets-1.0", "raw-drv"} {
		if len(idx.ByName[wantName]) == 0 {
			t.Errorf("missing indexed derivation by name %q", wantName)
		}
	}

	// Verify overlay sites marked IsOverlay == true.
	ov := idx.ByPname["upstreamPkg"]
	if len(ov) != 1 || !ov[0].IsOverlay {
		t.Errorf("expected upstreamPkg overlay site with IsOverlay=true, got %+v", ov)
	}
	ov2 := idx.ByPname["otherPkg"]
	if len(ov2) != 1 || !ov2[0].IsOverlay {
		t.Errorf("expected otherPkg override site with IsOverlay=true, got %+v", ov2)
	}

	// Verify excludes worked.
	if len(idx.ByPname["ignored-nm"]) != 0 || len(idx.ByPname["ignored-ex"]) != 0 {
		t.Errorf("excluded directories should not be indexed")
	}
}

func TestTraceFindingsThreeChannelsAndScopeSafety(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	userPkg := writeTempFile(t, root, "pkgs/app.nix", `{ stdenv, lib }:
stdenv.mkDerivation {
  pname = "demo-app";
  version = "1.0.0";
  src = ./.;
}
`)
	_ = writeTempFile(t, root, "pkgs/astonly.nix", `{ stdenv, lib }:
stdenv.mkDerivation {
  pname = "ast-matched";
  version = "3.0.0";
  src = ./astonly;
}
`)
	_ = writeTempFile(t, root, "overlays/ov.nix", `final: prev: {
  curl = prev.curl.overrideAttrs (old: {
    doCheck = true;
  });
}
`)
	outsideFile := writeTempFile(t, outside, "ext.nix", `{ stdenv }:
stdenv.mkDerivation {
  pname = "external-pkg";
  version = "1.0";
}
`)

	graph := &closure.DrvGraph{
		Nodes: map[string]*closure.Derivation{
			"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-demo-app-1.0.0.drv": {
				Path: "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-demo-app-1.0.0.drv",
				Name: "demo-app-1.0.0",
				Env:  map[string]string{"pname": "demo-app", "version": "1.0.0"},
			},
			"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-ast-matched-3.0.0.drv": {
				Path: "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-ast-matched-3.0.0.drv",
				Name: "ast-matched-3.0.0",
				Env:  map[string]string{"pname": "ast-matched", "src": "/nix/store/zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz-astonly"},
			},
			"/nix/store/cccccccccccccccccccccccccccccccc-curl-8.0.0.drv": {
				Path: "/nix/store/cccccccccccccccccccccccccccccccc-curl-8.0.0.drv",
				Name: "curl-8.0.0",
				Env:  map[string]string{"pname": "curl", "version": "8.0.0"},
			},
			"/nix/store/dddddddddddddddddddddddddddddddd-glibc-2.39.drv": {
				Path: "/nix/store/dddddddddddddddddddddddddddddddd-glibc-2.39.drv",
				Name: "glibc-2.39",
				Env:  map[string]string{"pname": "glibc", "version": "2.39"},
			},
			"/nix/store/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee-external-pkg-1.0.drv": {
				Path: "/nix/store/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee-external-pkg-1.0.drv",
				Name: "external-pkg-1.0",
				Env:  map[string]string{"pname": "external-pkg"},
			},
			"/nix/store/ffffffffffffffffffffffffffffffff-unknown-9.9.drv": {
				Path: "/nix/store/ffffffffffffffffffffffffffffffff-unknown-9.9.drv",
				Name: "unknown-9.9",
			},
		},
	}

	findings := []closure.BuildFinding{
		{RuleID: "BLD005", DrvPath: "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-demo-app-1.0.0.drv", DrvName: "demo-app-1.0.0", Pname: "demo-app", AutoFixable: true, FixKind: FixEnableParallelBuilding},
		{RuleID: "BLD001", DrvPath: "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-ast-matched-3.0.0.drv", DrvName: "ast-matched-3.0.0", Pname: "ast-matched", AutoFixable: true, FixKind: FixCleanSource},
		{RuleID: "BLD008", DrvPath: "/nix/store/cccccccccccccccccccccccccccccccc-curl-8.0.0.drv", DrvName: "curl-8.0.0", Pname: "curl", AutoFixable: true, FixKind: FixEnableParallelChecking},
		{RuleID: "BLD005", DrvPath: "/nix/store/dddddddddddddddddddddddddddddddd-glibc-2.39.drv", DrvName: "glibc-2.39", Pname: "glibc", AutoFixable: true, FixKind: FixEnableParallelBuilding},
		{RuleID: "BLD005", DrvPath: "/nix/store/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee-external-pkg-1.0.drv", DrvName: "external-pkg-1.0", Pname: "external-pkg", AutoFixable: true, FixKind: FixEnableParallelBuilding},
		{RuleID: "BLD005", DrvPath: "/nix/store/ffffffffffffffffffffffffffffffff-unknown-9.9.drv", DrvName: "unknown-9.9", AutoFixable: true, FixKind: FixEnableParallelBuilding},
	}

	positions := map[string]SourceLocation{
		// Channel 1 user hit
		"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-demo-app-1.0.0.drv": {
			DrvPath:  "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-demo-app-1.0.0.drv",
			File:     userPkg,
			Line:     2,
			AttrPath: "packages.x86_64-linux.demo-app",
			Method:   MatchMetaPosition,
		},
		// Channel 1 upstream hit that has a local overlay in overlays/ov.nix -> must resolve to overlay!
		"/nix/store/cccccccccccccccccccccccccccccccc-curl-8.0.0.drv": {
			DrvPath: "/nix/store/cccccccccccccccccccccccccccccccc-curl-8.0.0.drv",
			File:    "/nix/store/11111111111111111111111111111111-source/pkgs/tools/networking/curl/default.nix",
			Line:    50,
			Method:  MatchMetaPosition,
		},
		// Channel 1 upstream /nix/store hit with no local overlay -> upstream!
		"/nix/store/dddddddddddddddddddddddddddddddd-glibc-2.39.drv": {
			DrvPath: "/nix/store/dddddddddddddddddddddddddddddddd-glibc-2.39.drv",
			File:    "/nix/store/11111111111111111111111111111111-source/pkgs/development/libraries/glibc/default.nix",
			Line:    10,
			Method:  MatchMetaPosition,
		},
		// Channel 1 file outside workspaceRoot -> upstream!
		"/nix/store/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee-external-pkg-1.0.drv": {
			DrvPath: "/nix/store/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee-external-pkg-1.0.drv",
			File:    outsideFile,
			Line:    2,
			Method:  MatchMetaPosition,
		},
	}

	rep, err := TraceFindings(context.Background(), TraceOptions{
		WorkspaceRoot: root,
		Positions:     positions,
	}, graph, findings)
	if err != nil {
		t.Fatalf("TraceFindings: %v", err)
	}

	if rep.TotalFindings != 6 || rep.UserCount != 2 || rep.OverlayCount != 1 || rep.UpstreamCount != 3 {
		t.Fatalf("unexpected counts: total=%d user=%d overlay=%d upstream=%d",
			rep.TotalFindings, rep.UserCount, rep.OverlayCount, rep.UpstreamCount)
	}

	// 0: demo-app via meta.position -> user
	if rep.Traced[0].Scope != ScopeUser || rep.Traced[0].MatchMethod != MatchMetaPosition || rep.Traced[0].Site == nil {
		t.Errorf("traced[0] unexpected: %+v", rep.Traced[0])
	}
	// 1: ast-matched via ast-index -> user
	if rep.Traced[1].Scope != ScopeUser || rep.Traced[1].MatchMethod != MatchASTIndex || rep.Traced[1].Site == nil {
		t.Errorf("traced[1] unexpected: %+v", rep.Traced[1])
	}
	// 2: curl via overlay-ast -> overlay
	if rep.Traced[2].Scope != ScopeOverlay || rep.Traced[2].MatchMethod != MatchOverlayAST || rep.Traced[2].Site == nil {
		t.Errorf("traced[2] unexpected: %+v", rep.Traced[2])
	}
	// 3: glibc (/nix/store) -> upstream
	if rep.Traced[3].Scope != ScopeUpstream || rep.Traced[3].Site != nil {
		t.Errorf("traced[3] unexpected: %+v", rep.Traced[3])
	}
	// 4: external-pkg (outside workspace) -> upstream
	if rep.Traced[4].Scope != ScopeUpstream || rep.Traced[4].Site != nil {
		t.Errorf("traced[4] unexpected: %+v", rep.Traced[4])
	}
	// 5: unknown -> upstream fallback
	if rep.Traced[5].Scope != ScopeUpstream || rep.Traced[5].MatchMethod != MatchUpstream {
		t.Errorf("traced[5] unexpected: %+v", rep.Traced[5])
	}

	// Ensure PlanFixes NEVER emits edits for upstream findings.
	plan, err := PlanFixes(rep.Traced)
	if err != nil {
		t.Fatalf("PlanFixes: %v", err)
	}
	for _, p := range plan.Patches {
		if p.Scope == ScopeUpstream || strings.HasPrefix(p.File, "/nix/store/") || strings.HasPrefix(p.File, outside) {
			t.Fatalf("forbidden patch generated for upstream file: %s (scope=%s)", p.File, p.Scope)
		}
	}
	if plan.PlannedCount != 3 || plan.SkippedCount != 3 {
		t.Errorf("plan counts: planned=%d skipped=%d, want 3/3", plan.PlannedCount, plan.SkippedCount)
	}

	// Formatting smoke checks.
	if out := FormatTraceLLM(rep); !strings.Contains(out, "demo-app") || !strings.Contains(out, "upstream") {
		t.Errorf("unexpected FormatTraceLLM output: %s", out)
	}
	if js, err := FormatTraceJSON(rep); err != nil || !json.Valid([]byte(js)) {
		t.Errorf("FormatTraceJSON failed: err=%v", err)
	}
}

func TestAllFixKindsPositiveAndNegative(t *testing.T) {
	tests := []struct {
		name           string
		nixSrc         string
		ruleID         string
		fixKind        string
		wantPlanned    bool
		wantContains   []string
		wantNotContain []string
	}{
		// BLD005: enable_parallel_building
		{
			name: "enable_parallel_building positive classic",
			nixSrc: `{ stdenv }:
stdenv.mkDerivation {
  pname = "foo";
  version = "1.0";
  # keep comment
}
`,
			ruleID:       "BLD005",
			fixKind:      FixEnableParallelBuilding,
			wantPlanned:  true,
			wantContains: []string{"enableParallelBuilding = true;", "# keep comment"},
		},
		{
			name: "enable_parallel_building positive finalAttrs",
			nixSrc: `{ stdenv }:
stdenv.mkDerivation (finalAttrs: {
  pname = "foo";
  version = "1.0";
})
`,
			ruleID:       "BLD005",
			fixKind:      FixEnableParallelBuilding,
			wantPlanned:  true,
			wantContains: []string{"enableParallelBuilding = true;", "finalAttrs:"},
		},
		{
			name: "enable_parallel_building negative explicit false preserved",
			nixSrc: `{ stdenv }:
stdenv.mkDerivation {
  pname = "foo";
  enableParallelBuilding = false;
}
`,
			ruleID:      "BLD005",
			fixKind:     FixEnableParallelBuilding,
			wantPlanned: false,
		},

		// BLD008: enable_parallel_checking
		{
			name: "enable_parallel_checking positive",
			nixSrc: `{ stdenv }:
stdenv.mkDerivation {
  pname = "foo";
  doCheck = true;
}
`,
			ruleID:       "BLD008",
			fixKind:      FixEnableParallelChecking,
			wantPlanned:  true,
			wantContains: []string{"enableParallelChecking = true;"},
		},
		{
			name: "enable_parallel_checking negative explicit false preserved",
			nixSrc: `{ stdenv }:
stdenv.mkDerivation {
  pname = "foo";
  doCheck = true;
  enableParallelChecking = false;
}
`,
			ruleID:      "BLD008",
			fixKind:     FixEnableParallelChecking,
			wantPlanned: false,
		},

		// BLD006: stdenv_nocc
		{
			name: "stdenv_nocc positive already in formals",
			nixSrc: `{ stdenv, stdenvNoCC }:
stdenv.mkDerivation {
  pname = "foo";
  dontBuild = true;
}
`,
			ruleID:         "BLD006",
			fixKind:        FixStdenvNoCC,
			wantPlanned:    true,
			wantContains:   []string{"stdenvNoCC.mkDerivation"},
			wantNotContain: []string{"stdenv.mkDerivation"},
		},
		{
			name: "stdenv_nocc positive adds top-level formal single-line",
			nixSrc: `{ stdenv, lib }:
stdenv.mkDerivation {
  pname = "foo";
  dontBuild = true;
}
`,
			ruleID:         "BLD006",
			fixKind:        FixStdenvNoCC,
			wantPlanned:    true,
			wantContains:   []string{"{ stdenv, stdenvNoCC, lib }:", "stdenvNoCC.mkDerivation"},
			wantNotContain: []string{"stdenv.mkDerivation"},
		},
		{
			name: "stdenv_nocc positive adds top-level formal multi-line",
			nixSrc: `{
  stdenv,
  lib,
}:
stdenv.mkDerivation {
  pname = "foo";
  dontBuild = true;
}
`,
			ruleID:         "BLD006",
			fixKind:        FixStdenvNoCC,
			wantPlanned:    true,
			wantContains:   []string{"  stdenvNoCC,\n", "stdenvNoCC.mkDerivation"},
			wantNotContain: []string{"stdenv.mkDerivation"},
		},
		{
			name: "stdenv_nocc positive with pkgs",
			nixSrc: `{ pkgs }:
with pkgs;
stdenv.mkDerivation {
  pname = "foo";
}
`,
			ruleID:         "BLD006",
			fixKind:        FixStdenvNoCC,
			wantPlanned:    true,
			wantContains:   []string{"stdenvNoCC.mkDerivation"},
			wantNotContain: []string{"stdenv.mkDerivation"},
		},
		{
			name: "stdenv_nocc positive qualified pkgs.stdenv.mkDerivation",
			nixSrc: `{ pkgs }:
pkgs.stdenv.mkDerivation {
  pname = "foo";
}
`,
			ruleID:         "BLD006",
			fixKind:        FixStdenvNoCC,
			wantPlanned:    true,
			wantContains:   []string{"pkgs.stdenvNoCC.mkDerivation"},
			wantNotContain: []string{"pkgs.stdenv.mkDerivation"},
		},
		{
			name: "stdenv_nocc negative shadowed stdenvNoCC",
			nixSrc: `{ stdenv }:
let
  stdenvNoCC = "shadowed";
in
stdenv.mkDerivation {
  pname = "foo";
}
`,
			ruleID:      "BLD006",
			fixKind:     FixStdenvNoCC,
			wantPlanned: false,
		},
		{
			name: "stdenv_nocc negative already stdenvNoCC",
			nixSrc: `{ stdenvNoCC }:
stdenvNoCC.mkDerivation {
  pname = "foo";
}
`,
			ruleID:      "BLD006",
			fixKind:     FixStdenvNoCC,
			wantPlanned: false,
		},

		// BLD001: clean_source
		{
			name: "clean_source positive root path",
			nixSrc: `{ stdenv, lib }:
stdenv.mkDerivation {
  pname = "foo";
  src = ./.;
}
`,
			ruleID:       "BLD001",
			fixKind:      FixCleanSource,
			wantPlanned:  true,
			wantContains: []string{"src = lib.cleanSource ./.;"},
		},
		{
			name: "clean_source positive subdir with standard lib alias",
			nixSrc: `{ pkgs }:
let
  lib = pkgs.lib;
in
pkgs.stdenv.mkDerivation {
  pname = "foo";
  src = ./subdir;
}
`,
			ruleID:       "BLD001",
			fixKind:      FixCleanSource,
			wantPlanned:  true,
			wantContains: []string{"src = lib.cleanSource ./subdir;"},
		},
		{
			name: "clean_source negative shadowed lib",
			nixSrc: `{ stdenv, lib }:
let
  lib = { custom = true; };
in
stdenv.mkDerivation {
  pname = "foo";
  src = ./.;
}
`,
			ruleID:      "BLD001",
			fixKind:     FixCleanSource,
			wantPlanned: false,
		},
		{
			name: "clean_source negative lib not in scope",
			nixSrc: `{ stdenv }:
stdenv.mkDerivation {
  pname = "foo";
  src = ./.;
}
`,
			ruleID:      "BLD001",
			fixKind:     FixCleanSource,
			wantPlanned: false,
		},
		{
			name: "clean_source negative already wrapped in cleanSource",
			nixSrc: `{ stdenv, lib }:
stdenv.mkDerivation {
  pname = "foo";
  src = lib.cleanSource ./.;
}
`,
			ruleID:      "BLD001",
			fixKind:     FixCleanSource,
			wantPlanned: false,
		},
		{
			name: "clean_source negative already wrapped in fileset",
			nixSrc: `{ stdenv, lib }:
stdenv.mkDerivation {
  pname = "foo";
  src = lib.fileset.toSource { root = ./.; fileset = ./src; };
}
`,
			ruleID:      "BLD001",
			fixKind:     FixCleanSource,
			wantPlanned: false,
		},

		// BLD003: prefer_local_build & allow_substitutes
		{
			name: "prefer_local_build positive inserts both",
			nixSrc: `{ stdenvNoCC }:
stdenvNoCC.mkDerivation {
  pname = "glue";
  dontUnpack = true;
}
`,
			ruleID:       "BLD003",
			fixKind:      FixPreferLocalBuild,
			wantPlanned:  true,
			wantContains: []string{"preferLocalBuild = true;", "allowSubstitutes = false;"},
		},
		{
			name: "prefer_local_build negative already present",
			nixSrc: `{ stdenvNoCC }:
stdenvNoCC.mkDerivation {
  pname = "glue";
  preferLocalBuild = false;
}
`,
			ruleID:      "BLD003",
			fixKind:     FixPreferLocalBuild,
			wantPlanned: false,
		},
		{
			name: "allow_substitutes positive removes comment-free false",
			nixSrc: `{ stdenv }:
stdenv.mkDerivation {
  pname = "heavy";
  allowSubstitutes = false;
  enableParallelBuilding = true;
}
`,
			ruleID:         "BLD003",
			fixKind:        FixAllowSubstitutes,
			wantPlanned:    true,
			wantContains:   []string{"enableParallelBuilding = true;"},
			wantNotContain: []string{"allowSubstitutes"},
		},
		{
			name: "allow_substitutes negative skips when commented",
			nixSrc: `{ stdenv }:
stdenv.mkDerivation {
  pname = "heavy";
  allowSubstitutes = false; # intentionally local
}
`,
			ruleID:      "BLD003",
			fixKind:     FixAllowSubstitutes,
			wantPlanned: false,
		},

		// BLD007: dont_configure & dont_build
		{
			name: "dont_configure positive",
			nixSrc: `{ stdenv }:
stdenv.mkDerivation {
  pname = "script";
  installPhase = "cp foo $out";
}
`,
			ruleID:       "BLD007",
			fixKind:      FixDontConfigure,
			wantPlanned:  true,
			wantContains: []string{"dontConfigure = true;"},
		},
		{
			name: "dont_build negative explicit false preserved",
			nixSrc: `{ stdenv }:
stdenv.mkDerivation {
  pname = "script";
  dontBuild = false;
}
`,
			ruleID:      "BLD007",
			fixKind:     FixDontBuild,
			wantPlanned: false,
		},

		// BLD011: add_ninja
		{
			name: "add_ninja positive formal in scope single-line",
			nixSrc: `{ stdenv, cmake, pkg-config, ninja }:
stdenv.mkDerivation {
  pname = "cpp-app";
  nativeBuildInputs = [ cmake pkg-config ];
}
`,
			ruleID:       "BLD011",
			fixKind:      FixAddNinja,
			wantPlanned:  true,
			wantContains: []string{"nativeBuildInputs = [ cmake pkg-config ninja ];"},
		},
		{
			name: "add_ninja positive with pkgs multiline preserves comment",
			nixSrc: `{ pkgs }:
pkgs.stdenv.mkDerivation {
  pname = "cpp-app";
  nativeBuildInputs = with pkgs; [
    cmake # build system
    pkg-config
  ];
}
`,
			ruleID:       "BLD011",
			fixKind:      FixAddNinja,
			wantPlanned:  true,
			wantContains: []string{"cmake # build system", "    ninja\n  ];"},
		},
		{
			name: "add_ninja positive let inherit from pkgs",
			nixSrc: `{ pkgs }:
let
  inherit (pkgs) cmake ninja;
in
pkgs.stdenv.mkDerivation {
  pname = "cpp-app";
  nativeBuildInputs = [ cmake ];
}
`,
			ruleID:       "BLD011",
			fixKind:      FixAddNinja,
			wantPlanned:  true,
			wantContains: []string{"nativeBuildInputs = [ cmake ninja ];"},
		},
		{
			name: "add_ninja negative missing ninja in scope",
			nixSrc: `{ stdenv, cmake }:
stdenv.mkDerivation {
  pname = "cpp-app";
  nativeBuildInputs = [ cmake ];
}
`,
			ruleID:      "BLD011",
			fixKind:     FixAddNinja,
			wantPlanned: false,
		},
		{
			name: "add_ninja negative shadowed ninja",
			nixSrc: `{ stdenv, cmake, ninja }:
let
  ninja = "not-ninja";
in
stdenv.mkDerivation {
  pname = "cpp-app";
  nativeBuildInputs = [ cmake ];
}
`,
			ruleID:      "BLD011",
			fixKind:     FixAddNinja,
			wantPlanned: false,
		},
		{
			name: "add_ninja negative already listed",
			nixSrc: `{ stdenv, cmake, ninja }:
stdenv.mkDerivation {
  pname = "cpp-app";
  nativeBuildInputs = [ cmake ninja ];
}
`,
			ruleID:      "BLD011",
			fixKind:     FixAddNinja,
			wantPlanned: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fp := writeTempFile(t, dir, "default.nix", tc.nixSrc)
			sites, parseErrs := IndexFile(fp, []byte(tc.nixSrc))
			if len(parseErrs) != 0 {
				t.Fatalf("input failed to parse: %v", parseErrs)
			}
			if len(sites) == 0 {
				t.Fatalf("no derivation site indexed")
			}

			traced := []TracedFinding{{
				Finding: closure.BuildFinding{
					RuleID:      tc.ruleID,
					DrvName:     sites[0].Name,
					Pname:       sites[0].Pname,
					AutoFixable: true,
					FixKind:     tc.fixKind,
				},
				Scope:       ScopeUser,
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

			if tc.wantPlanned {
				if plan.PlannedCount != 1 || len(plan.Patches) != 1 {
					t.Fatalf("expected 1 planned fix and 1 patch; got planned=%d patches=%d fixes=%+v",
						plan.PlannedCount, len(plan.Patches), plan.Fixes)
				}
				patch := plan.Patches[0]
				if !patch.ParseOK || !patch.Idempotent {
					t.Fatalf("expected ParseOK & Idempotent true; got parse=%v idemp=%v", patch.ParseOK, patch.Idempotent)
				}
				after := string(patch.AfterBytes)
				for _, want := range tc.wantContains {
					if !strings.Contains(after, want) {
						t.Errorf("after source missing %q:\n%s", want, after)
					}
				}
				for _, forbid := range tc.wantNotContain {
					if strings.Contains(after, forbid) {
						t.Errorf("after source should not contain %q:\n%s", forbid, after)
					}
				}
				if patch.Diff == "" {
					t.Errorf("expected non-empty unified diff")
				}

				// Verify strict pass-2 idempotence via re-indexing and re-planning.
				sites2, errs2 := IndexFile(fp, patch.AfterBytes)
				if len(errs2) != 0 || len(sites2) == 0 {
					t.Fatalf("pass-2 re-index failed: errs=%v sites=%d", errs2, len(sites2))
				}
				traced2 := traced
				traced2[0].Site = sites2[0]
				plan2, err := PlanFixes(traced2)
				if err != nil {
					t.Fatalf("pass-2 PlanFixes: %v", err)
				}
				if plan2.PlannedCount != 0 || len(plan2.Patches) != 0 {
					t.Fatalf("pass-2 NOT idempotent: planned=%d patches=%d\npass1:\n%s",
						plan2.PlannedCount, len(plan2.Patches), after)
				}
			} else {
				if plan.PlannedCount != 0 || len(plan.Patches) != 0 {
					t.Fatalf("expected 0 planned fixes; got planned=%d patches=%d fixes=%+v",
						plan.PlannedCount, len(plan.Patches), plan.Fixes)
				}
			}
		})
	}
}

func TestMultiFixNonOverlappingMergeApplyAndIdempotence(t *testing.T) {
	dir := t.TempDir()
	initial := `{ stdenv, lib, cmake, ninja }:
# Top-level package comment
stdenv.mkDerivation {
  pname = "combo";
  version = "1.0.0";
  src = ./.; # local repo root
  nativeBuildInputs = [
    cmake # generator
  ];
  doCheck = true;
  allowSubstitutes = false;
  /* block comment preserved */
}
`
	fp := writeTempFile(t, dir, "combo.nix", initial)
	sites, errs := IndexFile(fp, []byte(initial))
	if len(errs) != 0 || len(sites) != 1 {
		t.Fatalf("IndexFile failed: errs=%v sites=%d", errs, len(sites))
	}

	makeTF := func(ruleID, kind string) TracedFinding {
		return TracedFinding{
			Finding: closure.BuildFinding{
				RuleID:      ruleID,
				DrvName:     "combo-1.0.0",
				Pname:       "combo",
				AutoFixable: true,
				FixKind:     kind,
			},
			Scope:       ScopeUser,
			File:        fp,
			Line:        sites[0].Line,
			Col:         sites[0].Col,
			MatchMethod: MatchASTIndex,
			Site:        sites[0],
		}
	}

	// Combine 7 distinct fixes on the exact same derivation!
	traced := []TracedFinding{
		makeTF("BLD006", FixStdenvNoCC),
		makeTF("BLD001", FixCleanSource),
		makeTF("BLD011", FixAddNinja),
		makeTF("BLD005", FixEnableParallelBuilding),
		makeTF("BLD008", FixEnableParallelChecking),
		makeTF("BLD007", FixDontConfigure),
		makeTF("BLD003", FixAllowSubstitutes),
		// Also throw in a duplicate BLD005 to verify dedup!
		makeTF("BLD005", FixEnableParallelBuilding),
	}

	plan, err := PlanFixes(traced)
	if err != nil {
		t.Fatalf("PlanFixes: %v", err)
	}
	if plan.PlannedCount != 7 || plan.SkippedCount != 1 || len(plan.Patches) != 1 {
		t.Fatalf("unexpected plan counts: planned=%d skipped=%d patches=%d",
			plan.PlannedCount, plan.SkippedCount, len(plan.Patches))
	}

	// Dry-run must NOT modify disk.
	dryRes, err := ApplyFixes(plan, false)
	if err != nil {
		t.Fatalf("ApplyFixes dry-run: %v", err)
	}
	if dryRes.Applied || dryRes.FilesModified != 0 || len(dryRes.Patches) != 1 {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}
	diskBefore, _ := os.ReadFile(fp)
	if string(diskBefore) != initial {
		t.Fatalf("dry-run unexpectedly modified file on disk")
	}

	// Apply writes to disk cleanly.
	applyRes, err := ApplyFixes(plan, true)
	if err != nil {
		t.Fatalf("ApplyFixes apply: %v", err)
	}
	if !applyRes.Applied || applyRes.FilesModified != 1 {
		t.Fatalf("unexpected apply result: %+v", applyRes)
	}
	diskAfter, _ := os.ReadFile(fp)
	afterStr := string(diskAfter)

	for _, want := range []string{
		"{ stdenv, stdenvNoCC, lib, cmake, ninja }:",
		"stdenvNoCC.mkDerivation {",
		"src = lib.cleanSource ./.; # local repo root",
		"cmake # generator",
		"    ninja\n  ];",
		"enableParallelBuilding = true;",
		"enableParallelChecking = true;",
		"dontConfigure = true;",
		"# Top-level package comment",
		"/* block comment preserved */",
	} {
		if !strings.Contains(afterStr, want) {
			t.Errorf("merged file missing %q:\n%s", want, afterStr)
		}
	}
	if strings.Contains(afterStr, "allowSubstitutes") {
		t.Errorf("allowSubstitutes = false should have been removed:\n%s", afterStr)
	}

	// Check syntax via nixparse AND live nix-instantiate --parse (when available).
	vRes, err := VerifyFileRewrite(context.Background(), fp, []byte(initial), diskAfter)
	if err != nil {
		t.Fatalf("VerifyFileRewrite: %v", err)
	}
	if !vRes.Passed || !vRes.ASTParseOK {
		t.Fatalf("VerifyFileRewrite failed: %+v\nsource:\n%s", vRes, afterStr)
	}

	// Pass 2 on disk file must yield 0 edits!
	sites2, errs2 := IndexFile(fp, diskAfter)
	if len(errs2) != 0 || len(sites2) != 1 {
		t.Fatalf("pass-2 IndexFile failed: errs=%v sites=%d", errs2, len(sites2))
	}
	for i := range traced {
		traced[i].Site = sites2[0]
	}
	plan2, err := PlanFixes(traced)
	if err != nil {
		t.Fatalf("pass-2 PlanFixes: %v", err)
	}
	if plan2.PlannedCount != 0 || len(plan2.Patches) != 0 {
		t.Fatalf("pass-2 produced unexpected edits: planned=%d patches=%d", plan2.PlannedCount, len(plan2.Patches))
	}

	// Formatters check.
	llm := FormatLLM(plan)
	if !strings.Contains(llm, "```diff") || !strings.Contains(llm, "stdenvNoCC") {
		t.Errorf("FormatLLM output missing diff:\n%s", llm)
	}
	js, err := FormatJSON(plan)
	if err != nil || !json.Valid([]byte(js)) {
		t.Errorf("FormatJSON invalid: err=%v", err)
	}
	resLLM := FormatResultLLM(applyRes)
	if !strings.Contains(resLLM, "applied") {
		t.Errorf("FormatResultLLM missing applied: %s", resLLM)
	}
	resJSON, err := FormatResultJSON(applyRes)
	if err != nil || !json.Valid([]byte(resJSON)) {
		t.Errorf("FormatResultJSON invalid: err=%v", err)
	}
}

func TestApplyFixesRefusesUpstreamAndStorePaths(t *testing.T) {
	badPlan := &FixPlan{
		Patches: []FilePatch{{
			File:       "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-source/default.nix",
			Scope:      ScopeUser, // even if forged as user, /nix/store path must be refused!
			AfterBytes: []byte("{}"),
			ParseOK:    true,
			Idempotent: true,
		}},
	}
	if _, err := ApplyFixes(badPlan, true); err == nil {
		t.Fatalf("expected ApplyFixes to refuse /nix/store path")
	}

	badScope := &FixPlan{
		Patches: []FilePatch{{
			File:       filepath.Join(t.TempDir(), "foo.nix"),
			Scope:      ScopeUpstream,
			AfterBytes: []byte("{}"),
			ParseOK:    true,
			Idempotent: true,
		}},
	}
	if _, err := ApplyFixes(badScope, true); err == nil {
		t.Fatalf("expected ApplyFixes to refuse upstream scope")
	}
}

func TestVerifyFileRewriteSyntaxErrorDetected(t *testing.T) {
	res, err := VerifyFileRewrite(context.Background(), "bad.nix", []byte("{ a = 1; }"), []byte("{ a = ; }"))
	if err != nil {
		t.Fatalf("VerifyFileRewrite returned error: %v", err)
	}
	if res.Passed || res.ASTParseOK || len(res.Errors) == 0 {
		t.Fatalf("expected syntax failure, got: %+v", res)
	}
}

func TestCompareDerivationsUnit(t *testing.T) {
	before := &closure.Derivation{
		Path:     "/nix/store/11111111111111111111111111111111-demo-1.0.drv",
		Name:     "demo-1.0",
		Platform: "x86_64-linux",
		Outputs:  []closure.DrvOutput{{Name: "out", Path: "/nix/store/aaa-demo-1.0"}},
		InputDrvs: map[string][]string{
			"/nix/store/22222222222222222222222222222222-gcc.drv": {"out"},
		},
		Env: map[string]string{
			"name": "demo-1.0",
			"src":  "/nix/store/old-src",
		},
	}
	after := &closure.Derivation{
		Path:     "/nix/store/33333333333333333333333333333333-demo-1.0.drv",
		Name:     "demo-1.0",
		Platform: "x86_64-linux",
		Outputs:  []closure.DrvOutput{{Name: "out", Path: "/nix/store/bbb-demo-1.0"}},
		InputDrvs: map[string][]string{
			"/nix/store/44444444444444444444444444444444-ninja.drv": {"out"},
		},
		Env: map[string]string{
			"name":                   "demo-1.0",
			"src":                    "/nix/store/clean-src",
			"enableParallelBuilding": "1",
		},
	}

	p := CompareDerivations(before, after)
	if !p.NameMatch || !p.OutputsMatch || !p.SystemMatch {
		t.Fatalf("expected structural parity match: %+v", p)
	}
	if len(p.InputDrvsAdded) != 1 || len(p.InputDrvsRemoved) != 1 {
		t.Errorf("unexpected inputDrvs delta: added=%v removed=%v", p.InputDrvsAdded, p.InputDrvsRemoved)
	}
	if len(p.EnvAdded) != 1 || p.EnvAdded[0].Key != "enableParallelBuilding" {
		t.Errorf("unexpected env added: %+v", p.EnvAdded)
	}
	if len(p.EnvChanged) != 1 || p.EnvChanged[0].Key != "src" {
		t.Errorf("unexpected env changed: %+v", p.EnvChanged)
	}
}

func TestLiveNixInstantiateVerifyAndProbe(t *testing.T) {
	if _, err := exec.LookPath("nix-instantiate"); err != nil {
		t.Skip("nix-instantiate not found in PATH")
	}

	ctx := context.Background()

	// 1. Live VerifyFileRewrite with nix-instantiate --parse
	validNix := []byte(`{ stdenvNoCC, lib }:
stdenvNoCC.mkDerivation {
  pname = "demo";
  version = "1.0";
  src = lib.cleanSource ./.;
  enableParallelBuilding = true;
}
`)
	synRes, err := VerifyFileRewrite(ctx, "demo.nix", validNix, validNix)
	if err != nil {
		t.Fatalf("VerifyFileRewrite: %v", err)
	}
	if !synRes.Passed || !synRes.ASTParseOK || !synRes.NixParseChecked || !synRes.NixParseOK {
		t.Fatalf("expected live nix-instantiate --parse pass, got: %+v", synRes)
	}

	// 2. Live VerifyDrvParity on two pure derivation expressions (zero nixpkgs needed!)
	beforeExpr := `derivation {
  name = "nixperf-parity-1.0";
  system = builtins.currentSystem;
  builder = "/bin/sh";
  args = [ "-c" "echo ok > $out" ];
}`
	afterExpr := `derivation {
  name = "nixperf-parity-1.0";
  system = builtins.currentSystem;
  builder = "/bin/sh";
  args = [ "-c" "echo ok > $out" ];
  enableParallelBuilding = true;
}`
	parityRes, err := VerifyDrvParity(ctx, beforeExpr, afterExpr)
	if err != nil {
		t.Fatalf("VerifyDrvParity: %v", err)
	}
	if !parityRes.Passed || parityRes.Parity == nil {
		t.Fatalf("expected VerifyDrvParity pass, got: %+v", parityRes)
	}
	if !parityRes.Parity.NameMatch || !parityRes.Parity.OutputsMatch || !parityRes.Parity.SystemMatch {
		t.Errorf("parity mismatch: %+v", parityRes.Parity)
	}
	foundPar := false
	for _, d := range parityRes.Parity.EnvAdded {
		if d.Key == "enableParallelBuilding" && d.After == "1" {
			foundPar = true
		}
	}
	if !foundPar {
		t.Errorf("expected enableParallelBuilding=1 in EnvAdded, got: %+v", parityRes.Parity.EnvAdded)
	}

	// 3. Live VerifyDrvParity detects name mismatch.
	mismatchExpr := `derivation {
  name = "nixperf-other-2.0";
  system = builtins.currentSystem;
  builder = "/bin/sh";
  args = [ "-c" "echo ok > $out" ];
}`
	mismatchRes, err := VerifyDrvParity(ctx, beforeExpr, mismatchExpr)
	if err != nil {
		t.Fatalf("VerifyDrvParity mismatch run: %v", err)
	}
	if mismatchRes.Passed || mismatchRes.Parity == nil || mismatchRes.Parity.NameMatch {
		t.Fatalf("expected VerifyDrvParity to detect name mismatch, got: %+v", mismatchRes)
	}

	// 4. Live Channel 1 ProbePositions on a local Nix file.
	dir := t.TempDir()
	probeFile := writeTempFile(t, dir, "pkg.nix", `derivation {
  name = "probed-drv-1.0";
  system = builtins.currentSystem;
  builder = "/bin/sh";
  args = [ "-c" "echo ok > $out" ];
}
`)
	locs, err := ProbePositions(ctx, ProbeOptions{File: probeFile})
	if err != nil {
		t.Fatalf("ProbePositions: %v", err)
	}
	if len(locs) != 1 {
		t.Fatalf("expected 1 probed location, got %d: %+v", len(locs), locs)
	}
	for drvPath, loc := range locs {
		if !strings.HasSuffix(drvPath, "-probed-drv-1.0.drv") {
			t.Errorf("unexpected drvPath: %s", drvPath)
		}
		if filepath.Base(loc.File) != "pkg.nix" || loc.Line <= 0 {
			t.Errorf("unexpected probed location: %+v", loc)
		}
	}
}

func TestSupportedFixKindsComplete(t *testing.T) {
	kinds := SupportedFixKinds()
	if len(kinds) != 9 {
		t.Fatalf("SupportedFixKinds() len = %d, want 9: %v", len(kinds), kinds)
	}
	// Verify nixparse round-trip helper stays clean on empty plan.
	if out := FormatLLM(nil); !strings.Contains(out, "No fix plan") {
		t.Errorf("unexpected FormatLLM(nil): %s", out)
	}
	if _, err := nixparse.ParseFile(filepath.Join(t.TempDir(), "nonexistent.nix")); err == nil {
		t.Errorf("sanity check failed")
	}
}

func TestMultiSiteSameFileFormalDedupAndEndToEndAuditPipeline(t *testing.T) {
	root := t.TempDir()

	// Two stdenv.mkDerivation calls in the same file both triggering stdenv_nocc
	// (formal `stdenvNoCC` must be inserted only ONCE), plus a third triggering BLD005/BLD008/BLD011.
	multiSrc := `{ stdenv, cmake, ninja }:
{
  a = stdenv.mkDerivation {
    pname = "tool-a";
    version = "1.0";
    dontBuild = true;
    installPhase = "mkdir -p $out";
  };
  c = stdenv.mkDerivation {
    pname = "tool-c";
    version = "1.0";
    dontBuild = true;
    installPhase = "mkdir -p $out";
  };
  b = stdenv.mkDerivation {
    pname = "tool-b";
    version = "2.0";
    nativeBuildInputs = [ cmake ];
    doCheck = true;
  };
}
`
	fp := writeTempFile(t, root, "default.nix", multiSrc)

	// Build a DrvGraph matching tool-a & tool-c (BLD006) and tool-b (BLD005 + BLD008 + BLD011),
	// plus an upstream drv that must remain untouched.
	gccDrv := "/nix/store/11111111111111111111111111111111-gcc-wrapper-13.2.0.drv"
	cmakeDrv := "/nix/store/22222222222222222222222222222222-cmake-3.29.0.drv"
	cmakeOut := "/nix/store/22222222222222222222222222222222-cmake-3.29.0"
	toolADrv := "/nix/store/33333333333333333333333333333333-tool-a-1.0.drv"
	toolBDrv := "/nix/store/44444444444444444444444444444444-tool-b-2.0.drv"
	toolCDrv := "/nix/store/66666666666666666666666666666666-tool-c-1.0.drv"
	upstreamDrv := "/nix/store/55555555555555555555555555555555-upstream-lib-5.0.drv"

	graph := &closure.DrvGraph{
		Roots: []string{toolADrv, toolBDrv, toolCDrv},
		Nodes: map[string]*closure.Derivation{
			gccDrv: {
				Path:     gccDrv,
				Name:     "gcc-wrapper-13.2.0",
				Platform: "x86_64-linux",
				Outputs:  []closure.DrvOutput{{Name: "out", Path: "/nix/store/11111111111111111111111111111111-gcc-wrapper-13.2.0"}},
				Env:      map[string]string{"name": "gcc-wrapper-13.2.0"},
			},
			cmakeDrv: {
				Path:     cmakeDrv,
				Name:     "cmake-3.29.0",
				Platform: "x86_64-linux",
				Outputs:  []closure.DrvOutput{{Name: "out", Path: cmakeOut}},
				Env:      map[string]string{"name": "cmake-3.29.0"},
			},
			toolADrv: {
				Path:     toolADrv,
				Name:     "tool-a-1.0",
				Platform: "x86_64-linux",
				Outputs:  []closure.DrvOutput{{Name: "out", Path: "/nix/store/33333333333333333333333333333333-tool-a-1.0"}},
				InputDrvs: map[string][]string{
					gccDrv: {"out"},
				},
				Env: map[string]string{
					"name":         "tool-a-1.0",
					"pname":        "tool-a",
					"version":      "1.0",
					"dontBuild":    "1",
					"installPhase": "mkdir -p $out",
				},
			},
			toolCDrv: {
				Path:     toolCDrv,
				Name:     "tool-c-1.0",
				Platform: "x86_64-linux",
				Outputs:  []closure.DrvOutput{{Name: "out", Path: "/nix/store/66666666666666666666666666666666-tool-c-1.0"}},
				InputDrvs: map[string][]string{
					gccDrv: {"out"},
				},
				Env: map[string]string{
					"name":         "tool-c-1.0",
					"pname":        "tool-c",
					"version":      "1.0",
					"dontBuild":    "1",
					"installPhase": "mkdir -p $out",
				},
			},
			toolBDrv: {
				Path:     toolBDrv,
				Name:     "tool-b-2.0",
				Platform: "x86_64-linux",
				Outputs:  []closure.DrvOutput{{Name: "out", Path: "/nix/store/44444444444444444444444444444444-tool-b-2.0"}},
				InputDrvs: map[string][]string{
					cmakeDrv:    {"out"},
					upstreamDrv: {"out"},
				},
				Env: map[string]string{
					"name":              "tool-b-2.0",
					"pname":             "tool-b",
					"version":           "2.0",
					"nativeBuildInputs": cmakeOut,
					"doCheck":           "1",
				},
			},
			upstreamDrv: {
				Path:     upstreamDrv,
				Name:     "upstream-lib-5.0",
				Platform: "x86_64-linux",
				Outputs:  []closure.DrvOutput{{Name: "out", Path: "/nix/store/55555555555555555555555555555555-upstream-lib-5.0"}},
				InputDrvs: map[string][]string{
					cmakeDrv: {"out"},
				},
				Env: map[string]string{
					"name":              "upstream-lib-5.0",
					"pname":             "upstream-lib",
					"version":           "5.0",
					"nativeBuildInputs": cmakeOut,
				},
			},
		},
		TotalDrvs: 6,
	}

	// End-to-end: closure.AuditPlan -> buildfix.TraceFindings -> PlanFixes -> ApplyFixes -> VerifyFileRewrite!
	auditRep := closure.AuditPlan(graph, closure.PlanAuditOptions{
		TopN:         50,
		InspectStore: false,
		IncludeInfo:  true,
	})
	if auditRep.TotalFindings == 0 {
		t.Fatalf("expected AuditPlan to produce findings")
	}

	traceRep, err := TraceFindings(context.Background(), TraceOptions{
		WorkspaceRoot: root,
	}, graph, auditRep.Findings)
	if err != nil {
		t.Fatalf("TraceFindings: %v", err)
	}
	if traceRep.UserCount == 0 || traceRep.UpstreamCount == 0 {
		t.Fatalf("expected both user and upstream findings, got user=%d upstream=%d",
			traceRep.UserCount, traceRep.UpstreamCount)
	}

	plan, err := PlanFixes(traceRep.Traced)
	if err != nil {
		t.Fatalf("PlanFixes: %v", err)
	}
	if plan.PlannedCount == 0 || len(plan.Patches) != 1 {
		t.Fatalf("expected planned fixes on 1 file, got planned=%d patches=%d", plan.PlannedCount, len(plan.Patches))
	}

	// Verify only 1 occurrence of `stdenvNoCC` in formals (deduped).
	after := string(plan.Patches[0].AfterBytes)
	if strings.Count(after, "stdenvNoCC,") > 1 {
		t.Errorf("duplicate stdenvNoCC formal inserted:\n%s", after)
	}
	if !strings.Contains(after, "stdenvNoCC.mkDerivation") ||
		!strings.Contains(after, "enableParallelBuilding = true;") ||
		!strings.Contains(after, "nativeBuildInputs = [ cmake ninja ];") {
		t.Errorf("expected key fixes in patched output:\n%s", after)
	}

	res, err := ApplyFixes(plan, true)
	if err != nil {
		t.Fatalf("ApplyFixes: %v", err)
	}
	if res.FilesModified != 1 {
		t.Fatalf("expected FilesModified=1, got %d", res.FilesModified)
	}

	diskAfter, err := os.ReadFile(fp)
	if err != nil {
		t.Fatalf("read patched file: %v", err)
	}
	vRes, err := VerifyFileRewrite(context.Background(), fp, []byte(multiSrc), diskAfter)
	if err != nil {
		t.Fatalf("VerifyFileRewrite: %v", err)
	}
	if !vRes.Passed || !vRes.ASTParseOK {
		t.Fatalf("VerifyFileRewrite failed: %+v", vRes)
	}

	// Pass-2 full trace + plan after apply must yield 0 edits!
	traceRep2, err := TraceFindings(context.Background(), TraceOptions{
		WorkspaceRoot: root,
	}, graph, auditRep.Findings)
	if err != nil {
		t.Fatalf("pass-2 TraceFindings: %v", err)
	}
	plan2, err := PlanFixes(traceRep2.Traced)
	if err != nil {
		t.Fatalf("pass-2 PlanFixes: %v", err)
	}
	if plan2.PlannedCount != 0 || len(plan2.Patches) != 0 {
		t.Fatalf("pass-2 NOT idempotent: planned=%d patches=%d", plan2.PlannedCount, len(plan2.Patches))
	}
}
