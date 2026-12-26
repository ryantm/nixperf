package buildfix

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/closure"
)

const w14FlakeNix = `{
  outputs = { self, nixpkgs }: let pkgs = nixpkgs.legacyPackages.x86_64-linux; in {
    packages.x86_64-linux.default = pkgs.buildGoModule {
      pname = "nixperf";
      version = "0.1.0";
      src = ./.;
      vendorHash = null;
    };
  };
}
`

func TestRemapFlakeSourcePath(t *testing.T) {
	root := normalizeWorkspaceRoot(t.TempDir())
	flake := writeTempFile(t, root, "flake.nix", w14FlakeNix)
	sub := writeTempFile(t, root, "nix/pkg.nix", "{ }\n")
	hash := strings.Repeat("0", 31) + "z" // valid 32-char nixbase32
	store := "/nix/store/" + hash + "-source/"

	unreadable := func(string) ([]byte, error) { return nil, errors.New("not in store") }

	// Exact relpath, store copy unreadable: accept by existence.
	if got, ok := remapFlakeSourcePathRead(store+"flake.nix", root, unreadable); !ok || got != flake {
		t.Errorf("flake.nix remap = %q,%v want %q", got, ok, flake)
	}
	if got, ok := remapFlakeSourcePathRead(store+"nix/pkg.nix", root, unreadable); !ok || got != sub {
		t.Errorf("nested remap = %q,%v want %q", got, ok, sub)
	}

	// Missing in workspace -> no remap.
	if _, ok := remapFlakeSourcePathRead(store+"pkgs/tools/curl/default.nix", root, unreadable); ok {
		t.Errorf("must not remap a relpath absent from the workspace")
	}

	// Readable store copy that differs (e.g. nixpkgs' own flake.nix) -> no remap.
	differs := func(string) ([]byte, error) { return []byte("{ description = \"nixpkgs\"; }\n"), nil }
	if _, ok := remapFlakeSourcePathRead(store+"flake.nix", root, differs); ok {
		t.Errorf("must not remap when the readable store copy differs from the workspace file")
	}

	// Readable identical store copy -> remap.
	same := func(string) ([]byte, error) { return []byte(w14FlakeNix), nil }
	if got, ok := remapFlakeSourcePathRead(store+"flake.nix", root, same); !ok || got != flake {
		t.Errorf("identical remap = %q,%v", got, ok)
	}

	// Subdirectory flake: store relpath has an extra leading component. Only accepted with
	// verified identical content, never by existence alone.
	if got, ok := remapFlakeSourcePathRead(store+"nixperf/flake.nix", root, same); !ok || got != flake {
		t.Errorf("subdir remap with identical content = %q,%v", got, ok)
	}
	if _, ok := remapFlakeSourcePathRead(store+"nixperf/flake.nix", root, unreadable); ok {
		t.Errorf("subdir remap must require content verification")
	}

	// Non-source store paths and malformed hashes are ignored.
	for _, p := range []string{
		"/nix/store/" + hash + "-nixpkgs/flake.nix",
		"/nix/store/" + strings.Repeat("e", 32) + "-source/flake.nix", // 'e' is not nixbase32
		"/nix/store/short-source/flake.nix",
		"/home/user/flake.nix",
	} {
		if _, ok := remapFlakeSourcePathRead(p, root, unreadable); ok {
			t.Errorf("unexpected remap of %q", p)
		}
	}
	if _, ok := remapFlakeSourcePathRead(store+"flake.nix", "", unreadable); ok {
		t.Errorf("empty workspace root must never remap")
	}
}

func TestTraceFindingsFlakeStoreSourceIsUser(t *testing.T) {
	root := normalizeWorkspaceRoot(t.TempDir())
	flake := writeTempFile(t, root, "flake.nix", w14FlakeNix)
	drvPath := "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixperf-0.1.0.drv"
	graph := &closure.DrvGraph{Nodes: map[string]*closure.Derivation{
		drvPath: {Path: drvPath, Name: "nixperf-0.1.0", Env: map[string]string{"pname": "nixperf", "version": "0.1.0"}},
	}}
	findings := []closure.BuildFinding{{RuleID: "BLD012", Severity: "info", DrvPath: drvPath, DrvName: "nixperf-0.1.0", Pname: "nixperf"}}
	positions := map[string]SourceLocation{
		drvPath: {DrvPath: drvPath, File: "/nix/store/" + strings.Repeat("1", 32) + "-source/flake.nix", Line: 3, Method: MatchMetaPosition},
	}
	rep, err := TraceFindings(context.Background(), TraceOptions{WorkspaceRoot: root, Positions: positions}, graph, findings)
	if err != nil {
		t.Fatalf("TraceFindings: %v", err)
	}
	if rep.UserCount != 1 || rep.UpstreamCount != 0 {
		t.Fatalf("counts user=%d upstream=%d, want 1/0", rep.UserCount, rep.UpstreamCount)
	}
	tf := rep.Traced[0]
	if tf.Scope != ScopeUser || tf.File != flake || tf.Line != 3 || tf.MatchMethod != MatchMetaPosition {
		t.Errorf("unexpected traced finding: scope=%s file=%s line=%d method=%s", tf.Scope, tf.File, tf.Line, tf.MatchMethod)
	}
	if tf.Site == nil || tf.Site.Pname != "nixperf" {
		t.Errorf("expected AST site for nixperf in flake.nix, got %+v", tf.Site)
	}

	// Same store path without a workspace copy stays upstream.
	rep2, err := TraceFindings(context.Background(), TraceOptions{WorkspaceRoot: normalizeWorkspaceRoot(t.TempDir()), Positions: positions}, graph, findings)
	if err != nil {
		t.Fatalf("TraceFindings: %v", err)
	}
	if rep2.Traced[0].Scope != ScopeUpstream {
		t.Errorf("store position without workspace copy must stay upstream, got %s", rep2.Traced[0].Scope)
	}
}

func TestOverlayPrefixMatchRequiresVersion(t *testing.T) {
	root := normalizeWorkspaceRoot(t.TempDir())
	writeTempFile(t, root, "systems/replit1.nix", `{ pkgs, ... }: {
  hardware.bluetooth.package = pkgs.bluez.overrideAttrs (old: {
    patches = [ ];
  });
}
`)
	idx, err := IndexWorkspace(root, nil)
	if err != nil {
		t.Fatalf("IndexWorkspace: %v", err)
	}
	mk := func(name string) (closure.BuildFinding, *closure.Derivation) {
		p := "/nix/store/" + strings.Repeat("b", 32) + "-" + name + ".drv"
		d := &closure.Derivation{Path: p, Name: name, Env: map[string]string{}}
		return closure.BuildFinding{RuleID: "BLD005", DrvPath: p, DrvName: name}, d
	}

	f, d := mk("bluez-headers-5.87")
	if s := matchBestSite(idx, root, f, d, true); s != nil {
		t.Errorf("bluez-headers-5.87 must NOT match pkgs.bluez.overrideAttrs (site %s:%d)", s.File, s.Line)
	}
	f, d = mk("bluez-5.87")
	if s := matchBestSite(idx, root, f, d, true); s == nil {
		t.Errorf("bluez-5.87 must match pkgs.bluez.overrideAttrs")
	}

	for _, tc := range []struct {
		name, pname string
		want        bool
	}{
		{"bluez-5.87", "bluez", true},
		{"bluez-headers-5.87", "bluez", false},
		{"bluez-", "bluez", false},
		{"bluez", "bluez", false},
		{"python3-3.12.1", "python3", true},
		{"python3-wrapper-3.12", "python3", false},
	} {
		if got := hasVersionedPrefix(tc.name, tc.pname); got != tc.want {
			t.Errorf("hasVersionedPrefix(%q,%q) = %v, want %v", tc.name, tc.pname, got, tc.want)
		}
	}
}

func TestPrioritizeTracedScopeFirstThenTruncate(t *testing.T) {
	mkTF := func(scope, rule, sev string, impact int, name string) TracedFinding {
		return TracedFinding{Scope: scope, Finding: closure.BuildFinding{
			RuleID: rule, Severity: sev, ImpactDrvs: impact, DrvName: name, DrvPath: "/nix/store/x-" + name + ".drv",
		}}
	}
	rep := &TraceReport{
		TotalFindings: 6, UserCount: 1, OverlayCount: 1, UpstreamCount: 4,
		Traced: []TracedFinding{
			mkTF(ScopeUpstream, "BLD003", "warning", 600, "gnu-config"),
			mkTF(ScopeUpstream, "BLD002", "info", 500, "bash"),
			mkTF(ScopeOverlay, "BLD008", "info", 0, "bluez-5.87"),
			mkTF(ScopeUpstream, "BLD005", "warning", 300, "zlib"),
			mkTF(ScopeUser, "BLD012", "info", 0, "nixperf-0.1.0"),
			mkTF(ScopeUpstream, "BLD003", "warning", 200, "perl"),
		},
	}
	kept := PrioritizeTraced(rep, 3)
	gotNames := []string{}
	for _, tf := range rep.Traced {
		gotNames = append(gotNames, tf.Finding.DrvName)
	}
	want := []string{"nixperf-0.1.0", "bluez-5.87", "gnu-config"}
	if strings.Join(gotNames, ",") != strings.Join(want, ",") {
		t.Errorf("prioritized order = %v, want %v", gotNames, want)
	}
	if len(kept) != 3 || kept[0].DrvName != "nixperf-0.1.0" || kept[2].DrvName != "gnu-config" {
		t.Errorf("kept findings mismatch: %+v", kept)
	}
	if rep.TotalFindings != 6 || rep.UserCount != 1 || rep.OverlayCount != 1 || rep.UpstreamCount != 4 {
		t.Errorf("summary counts must describe the full set, got %+v", rep)
	}

	// topN <= 0 keeps everything; upstream order follows severity then impact.
	rep2 := &TraceReport{Traced: []TracedFinding{
		mkTF(ScopeUpstream, "BLD002", "info", 900, "a"),
		mkTF(ScopeUpstream, "BLD003", "warning", 10, "b"),
		mkTF(ScopeUpstream, "BLD003", "warning", 50, "c"),
	}}
	kept2 := PrioritizeTraced(rep2, 0)
	if len(kept2) != 3 || kept2[0].DrvName != "c" || kept2[1].DrvName != "b" || kept2[2].DrvName != "a" {
		t.Errorf("unexpected unlimited order: %+v", kept2)
	}
	if PrioritizeTraced(nil, 5) != nil {
		t.Errorf("nil report must return nil")
	}
}

// End-to-end: AuditPlan(NoTruncate) -> TraceFindings -> PrioritizeTraced surfaces the user's
// root derivation even when upstream high-fan-in findings would fill the old TopN window.
func TestTraceBeforeTopNSurfacesUserFinding(t *testing.T) {
	root := normalizeWorkspaceRoot(t.TempDir())
	writeTempFile(t, root, "flake.nix", w14FlakeNix)

	nodes := map[string]*closure.Derivation{}
	userDrv := "/nix/store/" + strings.Repeat("a", 32) + "-nixperf-0.1.0.drv"
	nodes[userDrv] = &closure.Derivation{
		Path: userDrv, Name: "nixperf-0.1.0",
		Env: map[string]string{"name": "nixperf-0.1.0", "pname": "nixperf", "version": "0.1.0",
			"nativeBuildInputs": "/nix/store/" + strings.Repeat("c", 32) + "-cmake-3.30.0"},
		Outputs: []closure.DrvOutput{{Name: "out", Path: "/nix/store/x-nixperf"}},
	}
	for i := 0; i < 40; i++ {
		p := "/nix/store/" + strings.Repeat("d", 31) + string(rune('0'+i%10)) + "-up" + strings.Repeat("x", i) + "-1.0.drv"
		nodes[p] = &closure.Derivation{
			Path: p, Name: filepath.Base(p),
			Env: map[string]string{"name": "up-1.0",
				"nativeBuildInputs": "/nix/store/" + strings.Repeat("c", 32) + "-cmake-3.30.0"},
			Outputs: []closure.DrvOutput{{Name: "out", Path: "/nix/store/x-up"}},
		}
		// upstream drvs feed the user drv so they have higher impact
		if nodes[userDrv].InputDrvs == nil {
			nodes[userDrv].InputDrvs = map[string][]string{}
		}
		nodes[userDrv].InputDrvs[p] = []string{"out"}
	}
	g := &closure.DrvGraph{Nodes: nodes, Roots: []string{userDrv}, TotalDrvs: len(nodes)}

	legacy := closure.AuditPlan(g, closure.PlanAuditOptions{TopN: 5, InspectStore: true, IncludeInfo: true})
	for _, f := range legacy.Findings {
		if f.DrvPath == userDrv {
			t.Skip("fixture no longer reproduces the legacy truncation; adjust impacts")
		}
	}

	audit := closure.AuditPlan(g, closure.PlanAuditOptions{TopN: 5, InspectStore: true, IncludeInfo: true, NoTruncate: true})
	positions := map[string]SourceLocation{
		userDrv: {DrvPath: userDrv, File: "/nix/store/" + strings.Repeat("1", 32) + "-source/flake.nix", Line: 3, Method: MatchMetaPosition},
	}
	rep, err := TraceFindings(context.Background(), TraceOptions{WorkspaceRoot: root, Positions: positions}, g, audit.Findings)
	if err != nil {
		t.Fatalf("TraceFindings: %v", err)
	}
	total := rep.TotalFindings
	kept := PrioritizeTraced(rep, 5)
	if len(kept) != 5 || len(rep.Traced) != 5 {
		t.Fatalf("want 5 kept, got %d/%d", len(kept), len(rep.Traced))
	}
	if rep.Traced[0].Scope != ScopeUser || rep.Traced[0].Finding.DrvPath != userDrv {
		t.Errorf("user finding must be first, got %s %s", rep.Traced[0].Scope, rep.Traced[0].Finding.DrvName)
	}
	if rep.TotalFindings != total || rep.TotalFindings != audit.TotalFindings || rep.UserCount < 1 {
		t.Errorf("counts must stay full: total=%d audit=%d user=%d", rep.TotalFindings, audit.TotalFindings, rep.UserCount)
	}
}
