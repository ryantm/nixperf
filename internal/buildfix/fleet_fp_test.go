package buildfix

import (
	"context"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/closure"
)

// Regression tests for false positives surfaced by auditing the nixfiles fleet.

func TestCompareNixVersions(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"0.3.2", "0.3.2", 0},
		{"0.3.1", "0.3.2", -1},
		{"0.3.10", "0.3.2", 1},
		{"0.3", "0.3.2", -1},
		{"0.3.2", "0.3", 1},
		{"1.0", "1.0.0", -1}, // "" < number
		{"2.3a", "2.3.1", -1},
		{"2.3.1", "2.3a", 1},
		{"1.0pre1", "1.0", -1}, // pre sorts first
		{"1.0", "1.0pre1", 1},
		{"1.0-rc1", "1.0-rc2", -1},
		{"1.0a", "1.0b", -1},
		{"2024-01-02", "2024-01-10", -1},
		{"01", "1", 0},
		{"1..2", "1.2", 0},
		{"", "", 0},
		{"", "1", -1},
		{"0.3.2-unstable-2025-01-01", "0.3.2", 1},
	} {
		if got := compareNixVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("compareNixVersions(%q,%q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
		if got := compareNixVersions(tc.b, tc.a); got != -tc.want {
			t.Errorf("compareNixVersions(%q,%q) = %d, want %d (antisymmetry)", tc.b, tc.a, got, -tc.want)
		}
	}
}

const quickshellOverlay = `{ lib }:
quickshell:
# Fixed upstream in 0.3.2.
if lib.versionOlder quickshell.version "0.3.2" then
  quickshell.overrideAttrs (old: {
    patches = lib.unique ((old.patches or [ ]) ++ [ ./quickshell-pam-response.patch ]);
  })
else
  quickshell
`

func TestIndexRecordsVersionGuard(t *testing.T) {
	sites, errs := IndexFile("/ws/packages/quickshell-pam-response.nix", []byte(quickshellOverlay))
	if len(errs) != 0 {
		t.Fatalf("parse errors: %v", errs)
	}
	if len(sites) != 1 {
		t.Fatalf("expected 1 site, got %d", len(sites))
	}
	s := sites[0]
	if s.Pname != "quickshell" || s.VersionGuardOp != "versionOlder" || s.VersionGuardBound != "0.3.2" || s.InElseBranch {
		t.Errorf("unexpected guard metadata: pname=%q op=%q bound=%q else=%v", s.Pname, s.VersionGuardOp, s.VersionGuardBound, s.InElseBranch)
	}

	// Negated versionAtLeast in else branch: !versionAtLeast == versionOlder, site in else.
	src := `{ lib, pkgs }:
if !(lib.versionAtLeast pkgs.foo.version "2.0") then pkgs.foo else pkgs.foo.overrideAttrs (o: { doCheck = false; })
`
	sites, _ = IndexFile("/ws/foo.nix", []byte(src))
	if len(sites) != 1 {
		t.Fatalf("expected 1 site, got %d", len(sites))
	}
	if s := sites[0]; s.VersionGuardOp != "versionOlder" || s.VersionGuardBound != "2.0" || !s.InElseBranch {
		t.Errorf("negated guard: op=%q bound=%q else=%v", s.VersionGuardOp, s.VersionGuardBound, s.InElseBranch)
	}

	// Guard about a different package is not attached; non-version conditions are ignored.
	src = `{ lib, pkgs, enable }:
{
  a = if lib.versionOlder pkgs.bar.version "1.0" then pkgs.foo.overrideAttrs (o: { }) else pkgs.foo;
  b = if enable then pkgs.baz.overrideAttrs (o: { }) else pkgs.baz;
}
`
	sites, _ = IndexFile("/ws/other.nix", []byte(src))
	if len(sites) != 2 {
		t.Fatalf("expected 2 sites, got %d", len(sites))
	}
	for _, s := range sites {
		if s.VersionGuardOp != "" {
			t.Errorf("site %s must not carry a version guard, got %q %q", s.Pname, s.VersionGuardOp, s.VersionGuardBound)
		}
	}
}

func TestVersionGuardSatisfied(t *testing.T) {
	older := &IndexedDrvSite{VersionGuardOp: "versionOlder", VersionGuardBound: "0.3.2"}
	olderElse := &IndexedDrvSite{VersionGuardOp: "versionOlder", VersionGuardBound: "0.3.2", InElseBranch: true}
	atLeast := &IndexedDrvSite{VersionGuardOp: "versionAtLeast", VersionGuardBound: "0.3.2"}
	for _, tc := range []struct {
		site    *IndexedDrvSite
		version string
		want    bool
	}{
		{older, "0.3.1", true},
		{older, "0.3.2", false},
		{older, "0.4", false},
		{olderElse, "0.3.2", true},
		{olderElse, "0.3.1", false},
		{atLeast, "0.3.2", true},
		{atLeast, "0.3.1", false},
		{older, "", true},              // unknown version: keep matching
		{&IndexedDrvSite{}, "9", true}, // no guard
	} {
		if got := versionGuardSatisfied(tc.site, tc.version); got != tc.want {
			t.Errorf("versionGuardSatisfied(%+v, %q) = %v, want %v", *tc.site, tc.version, got, tc.want)
		}
	}
}

func TestTraceSkipsUntakenVersionGuardBranch(t *testing.T) {
	root := normalizeWorkspaceRoot(t.TempDir())
	writeTempFile(t, root, "packages/quickshell-pam-response.nix", quickshellOverlay)

	mk := func(version string) (*closure.DrvGraph, []closure.BuildFinding) {
		name := "quickshell-" + version
		p := "/nix/store/" + strings.Repeat("q", 32) + "-" + name + ".drv"
		g := &closure.DrvGraph{Nodes: map[string]*closure.Derivation{
			p: {Path: p, Name: name, Env: map[string]string{"pname": "quickshell", "version": version}},
		}}
		return g, []closure.BuildFinding{{RuleID: "BLD005", Severity: "warning", DrvPath: p, DrvName: name, Pname: "quickshell", FixKind: "enable_parallel_building"}}
	}

	// 0.3.2 does NOT take the `versionOlder ... "0.3.2"` branch: stays upstream.
	g, fs := mk("0.3.2")
	rep, err := TraceFindings(context.Background(), TraceOptions{WorkspaceRoot: root}, g, fs)
	if err != nil {
		t.Fatalf("TraceFindings: %v", err)
	}
	if rep.Traced[0].Scope != ScopeUpstream || rep.OverlayCount != 0 {
		t.Errorf("quickshell-0.3.2 must not match the untaken overlay branch, got scope=%s site=%v", rep.Traced[0].Scope, rep.Traced[0].Site)
	}

	// Name-only version (no Env["version"]) is parsed from the derivation name.
	g, fs = mk("0.3.2")
	for _, d := range g.Nodes {
		d.Env = map[string]string{}
	}
	fs[0].Pname = ""
	rep, _ = TraceFindings(context.Background(), TraceOptions{WorkspaceRoot: root}, g, fs)
	if rep.Traced[0].Scope != ScopeUpstream {
		t.Errorf("quickshell-0.3.2 (name-only version) must not match the untaken branch, got %s", rep.Traced[0].Scope)
	}

	// 0.3.1 takes the branch: overlay match.
	g, fs = mk("0.3.1")
	rep, _ = TraceFindings(context.Background(), TraceOptions{WorkspaceRoot: root}, g, fs)
	if rep.Traced[0].Scope != ScopeOverlay || rep.Traced[0].Site == nil {
		t.Errorf("quickshell-0.3.1 must match the taken overlay branch, got scope=%s", rep.Traced[0].Scope)
	}
}

func TestPreferLocalBuildNeverPatchesShellWriters(t *testing.T) {
	root := normalizeWorkspaceRoot(t.TempDir())
	file := writeTempFile(t, root, "modules/scripts.nix", `{ pkgs, ... }:
{
  a = pkgs.writeShellApplication {
    name = "setup-orca-snapmaker";
    runtimeInputs = [ pkgs.jq ];
    text = "echo hi";
  };
  b = pkgs.writeShellScriptBin "nixarchy-apply" "exit 1";
  c = pkgs.runCommand "glue" { } "touch $out";
}
`)
	idx, err := IndexWorkspace(root, nil)
	if err != nil {
		t.Fatalf("IndexWorkspace: %v", err)
	}
	var traced []TracedFinding
	for _, s := range idx.ByFile[file] {
		traced = append(traced, TracedFinding{
			Finding: closure.BuildFinding{RuleID: "BLD003", FixKind: FixPreferLocalBuild, DrvName: s.Name},
			Scope:   ScopeUser, File: file, Line: s.Line, Site: s,
		})
	}
	if len(traced) != 3 {
		t.Fatalf("expected 3 indexed sites, got %d", len(traced))
	}
	plan, err := PlanFixes(traced)
	if err != nil {
		t.Fatalf("PlanFixes: %v", err)
	}
	for _, pf := range plan.Fixes {
		switch pf.DrvName {
		case "setup-orca-snapmaker", "nixarchy-apply":
			if !pf.Skipped || len(pf.Edits) != 0 {
				t.Errorf("%s must never be auto-patched for prefer_local_build, got %+v", pf.DrvName, pf)
			}
			if !strings.Contains(pf.SkipReason, "never auto-patched") {
				t.Errorf("%s skip reason = %q", pf.DrvName, pf.SkipReason)
			}
		case "glue":
			if pf.Skipped {
				t.Errorf("runCommand glue should still be patchable, skipped: %s", pf.SkipReason)
			}
		}
	}
	for _, p := range plan.Patches {
		after := string(p.AfterBytes)
		start := strings.Index(after, "writeShellApplication {")
		end := strings.Index(after, "b = pkgs.writeShellScriptBin")
		if start < 0 || end < start {
			t.Fatalf("patched file lost its structure:\n%s", after)
		}
		if strings.Contains(after[start:end], "preferLocalBuild") || strings.Contains(after[start:end], "allowSubstitutes") {
			t.Errorf("writeShellApplication attrset was patched:\n%s", after)
		}
		if !strings.Contains(after, `b = pkgs.writeShellScriptBin "nixarchy-apply" "exit 1";`) {
			t.Errorf("writeShellScriptBin call was modified:\n%s", after)
		}
	}
}
