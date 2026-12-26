package closure

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeGraph(drvs ...*Derivation) *DrvGraph {
	g := &DrvGraph{
		Nodes: make(map[string]*Derivation, len(drvs)),
	}
	for _, d := range drvs {
		if d.Name == "" {
			if n, ok := d.Env["name"]; ok && n != "" {
				d.Name = n
			} else {
				d.Name = StoreBasename(d.Path)
			}
		}
		if len(d.Outputs) == 0 {
			d.Outputs = []DrvOutput{{Name: "out", Path: strings.TrimSuffix(d.Path, ".drv")}}
		}
		g.Nodes[d.Path] = d
		g.Roots = append(g.Roots, d.Path)
	}
	g.TotalDrvs = len(g.Nodes)
	return g
}

func hasRule(rep *PlanAuditReport, ruleID string) (BuildFinding, bool) {
	for _, f := range rep.Findings {
		if f.RuleID == ruleID {
			return f, true
		}
	}
	return BuildFinding{}, false
}

func TestCatalogBuildRules(t *testing.T) {
	rules := CatalogBuildRules()
	if len(rules) != 14 {
		t.Fatalf("expected 14 build rules, got %d", len(rules))
	}
	seenID := make(map[string]bool)
	seenSlug := make(map[string]bool)
	validSev := map[string]bool{"error": true, "warning": true, "info": true}
	validCat := map[string]bool{"caching": true, "parallelism": true, "toolchain": true, "phases": true, "ecosystem": true}

	for i, r := range rules {
		wantID := fmt.Sprintf("BLD%03d", i+1)
		if r.ID != wantID {
			t.Errorf("rule[%d]: want ID %s, got %s", i, wantID, r.ID)
		}
		if seenID[r.ID] {
			t.Errorf("duplicate rule ID %s", r.ID)
		}
		seenID[r.ID] = true
		if r.Slug == "" || seenSlug[r.Slug] {
			t.Errorf("invalid/duplicate slug for %s: %q", r.ID, r.Slug)
		}
		seenSlug[r.Slug] = true
		if !validSev[r.Severity] {
			t.Errorf("invalid severity for %s: %q", r.ID, r.Severity)
		}
		if !validCat[r.Category] {
			t.Errorf("invalid category for %s: %q", r.ID, r.Category)
		}
		if r.Title == "" || r.Description == "" {
			t.Errorf("empty title/description for %s", r.ID)
		}
	}

	// Ensure returned slice is a copy (mutating it does not mutate catalog).
	rules[0].Title = "mutated"
	if CatalogBuildRules()[0].Title == "mutated" {
		t.Fatalf("CatalogBuildRules returned alias to internal slice")
	}
}

func TestBLD001_UnfilteredRepoSrc(t *testing.T) {
	tmp := t.TempDir()

	// Positive 1: repo root with .git and README.md
	dirtyRepo := filepath.Join(tmp, "dirty-repo")
	if err := os.MkdirAll(filepath.Join(dirtyRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirtyRepo, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirtyRepo, "Makefile"), []byte("all:\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	drvDirty := &Derivation{
		Path:      "/nix/store/11111111111111111111111111111111-app-1.0.drv",
		InputSrcs: []string{dirtyRepo},
		Env:       map[string]string{"name": "app-1.0", "pname": "app", "src": dirtyRepo},
	}
	rep := AuditPlan(makeGraph(drvDirty), DefaultPlanAuditOptions())
	f, ok := hasRule(rep, "BLD001")
	if !ok {
		t.Fatalf("expected BLD001 on dirty repo src, got findings: %+v", rep.Findings)
	}
	if !f.AutoFixable || f.FixKind != "clean_source" {
		t.Errorf("unexpected fix metadata: auto=%v kind=%q", f.AutoFixable, f.FixKind)
	}
	if len(f.SrcPaths) != 1 || f.SrcPaths[0] != dirtyRepo {
		t.Errorf("unexpected SrcPaths: %v", f.SrcPaths)
	}
	if !strings.Contains(f.Evidence, ".git") || !strings.Contains(f.Evidence, "README.md") {
		t.Errorf("expected .git and README.md in evidence, got %q", f.Evidence)
	}

	// Positive 2: >500 files alongside Makefile (without .git/README.md)
	manyFiles := filepath.Join(tmp, "many-files")
	if err := os.MkdirAll(filepath.Join(manyFiles, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manyFiles, "Makefile"), []byte("all:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 505; i++ {
		if err := os.WriteFile(filepath.Join(manyFiles, "data", fmt.Sprintf("f%03d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	drvMany := &Derivation{
		Path:      "/nix/store/22222222222222222222222222222222-many-1.0.drv",
		InputSrcs: []string{manyFiles},
		Env:       map[string]string{"name": "many-1.0", "src": manyFiles},
	}
	repMany := AuditPlan(makeGraph(drvMany), DefaultPlanAuditOptions())
	if _, ok := hasRule(repMany, "BLD001"); !ok {
		t.Fatalf("expected BLD001 for >500 files alongside build file")
	}

	// Negative 1: clean filtered source directory
	cleanRepo := filepath.Join(tmp, "clean-src")
	if err := os.MkdirAll(filepath.Join(cleanRepo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cleanRepo, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cleanRepo, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	drvClean := &Derivation{
		Path:      "/nix/store/33333333333333333333333333333333-clean-1.0.drv",
		InputSrcs: []string{cleanRepo},
		Env:       map[string]string{"name": "clean-1.0", "src": cleanRepo},
	}
	repClean := AuditPlan(makeGraph(drvClean), DefaultPlanAuditOptions())
	if _, ok := hasRule(repClean, "BLD001"); ok {
		t.Fatalf("false positive BLD001 on clean source dir: %+v", repClean.Findings)
	}

	// Negative 2: InspectStore=false skips disk inspection
	repNoInspect := AuditPlan(makeGraph(drvDirty), PlanAuditOptions{TopN: 30, InspectStore: false, IncludeInfo: true})
	if _, ok := hasRule(repNoInspect, "BLD001"); ok {
		t.Fatalf("expected no BLD001 when InspectStore=false")
	}

	// Negative 3: FOD skipped
	drvFOD := &Derivation{
		Path:      "/nix/store/44444444444444444444444444444444-fod.drv",
		Outputs:   []DrvOutput{{Name: "out", Path: "/nix/store/4444-fod", HashAlgo: "r:sha256", Hash: "abc123"}},
		InputSrcs: []string{dirtyRepo},
		Env:       map[string]string{"name": "fod", "src": dirtyRepo},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(drvFOD), DefaultPlanAuditOptions()), "BLD001"); ok {
		t.Fatalf("expected no BLD001 on FOD")
	}
}

func TestBLD002_HighFanInSingleOutput(t *testing.T) {
	basePath := "/nix/store/11111111111111111111111111111111-libcore-1.0.drv"
	base := &Derivation{
		Path:    basePath,
		Outputs: []DrvOutput{{Name: "out", Path: "/nix/store/11111111111111111111111111111111-libcore-1.0"}},
		Env:     map[string]string{"name": "libcore-1.0", "pname": "libcore"},
	}

	// Positive: 20 downstream dependents
	drvs := []*Derivation{base}
	for i := 0; i < 20; i++ {
		p := fmt.Sprintf("/nix/store/%032d-dep-%d.drv", i+100, i)
		drvs = append(drvs, &Derivation{
			Path:      p,
			InputDrvs: map[string][]string{basePath: {"out"}},
			Env:       map[string]string{"name": fmt.Sprintf("dep-%d", i)},
		})
	}
	rep := AuditPlan(makeGraph(drvs...), DefaultPlanAuditOptions())
	f, ok := hasRule(rep, "BLD002")
	if !ok {
		t.Fatalf("expected BLD002 for fan-in 20 single-output drv")
	}
	if f.ImpactDrvs != 20 || f.DrvPath != basePath || f.AutoFixable {
		t.Errorf("unexpected BLD002 finding: %+v", f)
	}

	// Negative 1: multi-output derivation (out + dev)
	baseMulti := *base
	baseMulti.Outputs = []DrvOutput{
		{Name: "out", Path: "/nix/store/11111111111111111111111111111111-libcore-1.0"},
		{Name: "dev", Path: "/nix/store/11111111111111111111111111111111-libcore-1.0-dev"},
	}
	drvs[0] = &baseMulti
	if _, ok := hasRule(AuditPlan(makeGraph(drvs...), DefaultPlanAuditOptions()), "BLD002"); ok {
		t.Fatalf("false positive BLD002 on multi-output derivation")
	}

	// Negative 2: below fan-in threshold (19 dependents)
	drvs[0] = base
	if _, ok := hasRule(AuditPlan(makeGraph(drvs[:20]...), DefaultPlanAuditOptions()), "BLD002"); ok {
		t.Fatalf("false positive BLD002 with only 19 dependents")
	}
}

func TestBLD003_LocalBuildSubstitutesMismatch(t *testing.T) {
	// Positive 1: heavy cmake drv with allowSubstitutes=0
	heavyBad := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-heavy-1.0.drv",
		Env: map[string]string{
			"name":                   "heavy-1.0",
			"nativeBuildInputs":      "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-3.31.2 /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-ninja-1.12.1",
			"allowSubstitutes":       "0",
			"enableParallelBuilding": "1",
		},
	}
	rep1 := AuditPlan(makeGraph(heavyBad), DefaultPlanAuditOptions())
	f1, ok := hasRule(rep1, "BLD003")
	if !ok || f1.FixKind != "allow_substitutes" || !f1.AutoFixable {
		t.Fatalf("expected BLD003 allow_substitutes on heavy drv, got %+v", rep1.Findings)
	}

	// Positive 2: heavy cargo drv with preferLocalBuild=1
	heavyLocal := &Derivation{
		Path: "/nix/store/22222222222222222222222222222222-rustapp-1.0.drv",
		Env: map[string]string{
			"name":             "rustapp-1.0",
			"cargoDeps":        "/nix/store/cccccccccccccccccccccccccccccccc-vendor",
			"preferLocalBuild": "1",
		},
	}
	f2, ok := hasRule(AuditPlan(makeGraph(heavyLocal), DefaultPlanAuditOptions()), "BLD003")
	if !ok || f2.FixKind != "allow_substitutes" {
		t.Fatalf("expected BLD003 allow_substitutes on preferLocalBuild heavy drv, got %+v", f2)
	}

	// Positive 3: trivial runCommand / writeText missing preferLocalBuild & allowSubstitutes
	trivialBad := &Derivation{
		Path: "/nix/store/33333333333333333333333333333333-tiny-config.drv",
		Env: map[string]string{
			"name":         "tiny-config",
			"buildCommand": "mkdir -p $out; echo hello > $out/hi",
			"passAsFile":   "buildCommand",
		},
	}
	f3, ok := hasRule(AuditPlan(makeGraph(trivialBad), DefaultPlanAuditOptions()), "BLD003")
	if !ok || f3.FixKind != "prefer_local_build" || !f3.AutoFixable {
		t.Fatalf("expected BLD003 prefer_local_build on trivial glue drv, got %+v", f3)
	}

	// Negative 1: trivial drv with preferLocalBuild=1 and allowSubstitutes=""
	trivialGood := &Derivation{
		Path: "/nix/store/44444444444444444444444444444444-good-text.drv",
		Env: map[string]string{
			"name":             "good-text",
			"buildCommand":     "echo ok > $out",
			"passAsFile":       "buildCommand",
			"preferLocalBuild": "1",
			"allowSubstitutes": "",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(trivialGood), DefaultPlanAuditOptions()), "BLD003"); ok {
		t.Fatalf("false positive BLD003 on trivial drv with preferLocalBuild=1")
	}

	// Negative 2: heavy drv with normal substitutes
	heavyGood := &Derivation{
		Path: "/nix/store/55555555555555555555555555555555-heavy-ok.drv",
		Env: map[string]string{
			"name":                   "heavy-ok",
			"nativeBuildInputs":      "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-3.31.2 /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-ninja-1.12.1",
			"enableParallelBuilding": "1",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(heavyGood), DefaultPlanAuditOptions()), "BLD003"); ok {
		t.Fatalf("false positive BLD003 on normal heavy drv")
	}
}

func TestBLD004_RuntimeClosureEnvBloat(t *testing.T) {
	// Positive 1: >= 64 KiB drv.Env
	bigEnv := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-huge-env.drv",
		Env: map[string]string{
			"name":    "huge-env",
			"payload": strings.Repeat("a", 70*1024),
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(bigEnv), DefaultPlanAuditOptions()), "BLD004"); !ok {
		t.Fatalf("expected BLD004 for >= 64 KiB env")
	}

	// Positive 2: gcc in propagatedBuildInputs without disallowedReferences
	propCompiler := &Derivation{
		Path: "/nix/store/22222222222222222222222222222222-mylib-1.0.drv",
		Env: map[string]string{
			"name":                  "mylib-1.0",
			"propagatedBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-gcc-14.2.0",
		},
	}
	f, ok := hasRule(AuditPlan(makeGraph(propCompiler), DefaultPlanAuditOptions()), "BLD004")
	if !ok || !strings.Contains(f.Evidence, "gcc-14.2.0") {
		t.Fatalf("expected BLD004 for heavy propagatedBuildInputs, got %+v", f)
	}

	// Negative: propagatedBuildInputs guarded by disallowedReferences
	propGuarded := &Derivation{
		Path: "/nix/store/33333333333333333333333333333333-mylib-safe-1.0.drv",
		Env: map[string]string{
			"name":                  "mylib-safe-1.0",
			"propagatedBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-gcc-14.2.0",
			"disallowedReferences":  "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-gcc-14.2.0",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(propGuarded), DefaultPlanAuditOptions()), "BLD004"); ok {
		t.Fatalf("false positive BLD004 when disallowedReferences is set")
	}
}

func TestBLD005_MissingParallelBuilding(t *testing.T) {
	// Positive: cmake/make without enableParallelBuilding key
	missing := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-serial-c-1.0.drv",
		Env: map[string]string{
			"name":              "serial-c-1.0",
			"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-autoconf-2.72",
		},
	}
	f, ok := hasRule(AuditPlan(makeGraph(missing), DefaultPlanAuditOptions()), "BLD005")
	if !ok || !f.AutoFixable || f.FixKind != "enable_parallel_building" {
		t.Fatalf("expected BLD005 enable_parallel_building, got %+v", f)
	}

	// Negative 1: explicitly disabled in Nix (`enableParallelBuilding = false` -> env key present as "")
	explicitFalse := &Derivation{
		Path: "/nix/store/22222222222222222222222222222222-explicit-false-1.0.drv",
		Env: map[string]string{
			"name":                   "explicit-false-1.0",
			"nativeBuildInputs":      "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-autoconf-2.72",
			"enableParallelBuilding": "",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(explicitFalse), DefaultPlanAuditOptions()), "BLD005"); ok {
		t.Fatalf("false positive BLD005 when enableParallelBuilding is explicitly empty (false)")
	}

	// Negative 2: explicitly "0"
	explicitZero := &Derivation{
		Path: "/nix/store/33333333333333333333333333333333-explicit-zero-1.0.drv",
		Env: map[string]string{
			"name":                   "explicit-zero-1.0",
			"nativeBuildInputs":      "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-meson-1.5.0",
			"enableParallelBuilding": "0",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(explicitZero), DefaultPlanAuditOptions()), "BLD005"); ok {
		t.Fatalf("false positive BLD005 when enableParallelBuilding=\"0\"")
	}

	// Negative 3: dontBuild="1"
	dontBuild := &Derivation{
		Path: "/nix/store/44444444444444444444444444444444-nobuild-1.0.drv",
		Env: map[string]string{
			"name":              "nobuild-1.0",
			"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-autoconf-2.72",
			"dontBuild":         "1",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(dontBuild), DefaultPlanAuditOptions()), "BLD005"); ok {
		t.Fatalf("false positive BLD005 when dontBuild=1")
	}

	// Negative 4: manual make -j$NIX_BUILD_CORES in buildPhase
	manualJ := &Derivation{
		Path: "/nix/store/55555555555555555555555555555555-manual-j-1.0.drv",
		Env: map[string]string{
			"name":       "manual-j-1.0",
			"buildPhase": "make -j$NIX_BUILD_CORES all",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(manualJ), DefaultPlanAuditOptions()), "BLD005"); ok {
		t.Fatalf("false positive BLD005 when buildPhase already uses -j$NIX_BUILD_CORES")
	}
}

func TestBLD006_UnnecessaryCCStdenv(t *testing.T) {
	// Positive: full stdenv-linux with dontBuild=1 and pure copy installPhase (even with filename cc-license.txt!)
	bad := &Derivation{
		Path:      "/nix/store/11111111111111111111111111111111-assets-1.0.drv",
		InputDrvs: map[string][]string{"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-stdenv-linux.drv": {"out"}},
		Env: map[string]string{
			"name":          "assets-1.0",
			"stdenv":        "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-stdenv-linux",
			"dontBuild":     "1",
			"dontConfigure": "1",
			"installPhase":  "mkdir -p $out/share; cp cc-license.txt $out/share/",
		},
	}
	f, ok := hasRule(AuditPlan(makeGraph(bad), DefaultPlanAuditOptions()), "BLD006")
	if !ok || !f.AutoFixable || f.FixKind != "stdenv_nocc" {
		t.Fatalf("expected BLD006 stdenv_nocc, got %+v", f)
	}

	// Negative 1: already uses stdenv-linux-no-cc
	goodNoCC := &Derivation{
		Path:      "/nix/store/22222222222222222222222222222222-assets-nocc-1.0.drv",
		InputDrvs: map[string][]string{"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-stdenv-linux-no-cc.drv": {"out"}},
		Env: map[string]string{
			"name":          "assets-nocc-1.0",
			"stdenv":        "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-stdenv-linux-no-cc",
			"dontBuild":     "1",
			"dontConfigure": "1",
			"installPhase":  "mkdir -p $out/share; cp data $out/share/",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(goodNoCC), DefaultPlanAuditOptions()), "BLD006"); ok {
		t.Fatalf("false positive BLD006 on stdenvNoCC")
	}

	// Negative 2: installPhase actually invokes $CC
	usesCC := &Derivation{
		Path: "/nix/store/33333333333333333333333333333333-tiny-c-1.0.drv",
		Env: map[string]string{
			"name":         "tiny-c-1.0",
			"stdenv":       "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-stdenv-linux",
			"dontBuild":    "1",
			"installPhase": "mkdir -p $out/bin; $CC main.c -o $out/bin/tool",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(usesCC), DefaultPlanAuditOptions()), "BLD006"); ok {
		t.Fatalf("false positive BLD006 when installPhase invokes $CC")
	}
}

func TestBLD007_UnnecessaryStdenvPhases(t *testing.T) {
	// Positive 1: installPhase only, missing both dontConfigure and dontBuild
	missingBoth := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-script-pkg-1.0.drv",
		Env: map[string]string{
			"name":         "script-pkg-1.0",
			"stdenv":       "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-stdenv-linux-no-cc",
			"installPhase": "install -Dm755 foo.sh $out/bin/foo",
		},
	}
	f1, ok := hasRule(AuditPlan(makeGraph(missingBoth), DefaultPlanAuditOptions()), "BLD007")
	if !ok || !f1.AutoFixable || f1.FixKind != "dont_configure" {
		t.Fatalf("expected BLD007 dont_configure, got %+v", f1)
	}

	// Positive 2: has dontConfigure=1, still missing dontBuild
	missingBuild := &Derivation{
		Path: "/nix/store/22222222222222222222222222222222-script-pkg2-1.0.drv",
		Env: map[string]string{
			"name":          "script-pkg2-1.0",
			"stdenv":        "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-stdenv-linux-no-cc",
			"dontConfigure": "1",
			"installPhase":  "install -Dm755 foo.sh $out/bin/foo",
		},
	}
	f2, ok := hasRule(AuditPlan(makeGraph(missingBuild), DefaultPlanAuditOptions()), "BLD007")
	if !ok || f2.FixKind != "dont_build" {
		t.Fatalf("expected BLD007 dont_build, got %+v", f2)
	}

	// Negative 1: both dontConfigure and dontBuild set
	good := &Derivation{
		Path: "/nix/store/33333333333333333333333333333333-script-ok-1.0.drv",
		Env: map[string]string{
			"name":          "script-ok-1.0",
			"stdenv":        "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-stdenv-linux-no-cc",
			"dontConfigure": "1",
			"dontBuild":     "1",
			"installPhase":  "install -Dm755 foo.sh $out/bin/foo",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(good), DefaultPlanAuditOptions()), "BLD007"); ok {
		t.Fatalf("false positive BLD007 when both dontConfigure and dontBuild are set")
	}

	// Negative 2: has cmake build tool (real build, not install-only)
	realBuild := &Derivation{
		Path: "/nix/store/44444444444444444444444444444444-real-1.0.drv",
		Env: map[string]string{
			"name":              "real-1.0",
			"stdenv":            "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-stdenv-linux",
			"nativeBuildInputs": "/nix/store/cccccccccccccccccccccccccccccccc-cmake-3.31.2",
			"installPhase":      "make install",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(realBuild), DefaultPlanAuditOptions()), "BLD007"); ok {
		t.Fatalf("false positive BLD007 when build tool is in nativeBuildInputs")
	}
}

func TestBLD008_SerialCheckPhase(t *testing.T) {
	// Positive: doCheck=1 on pytest without enableParallelChecking
	bad := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-pylib-1.0.drv",
		Env: map[string]string{
			"name":              "pylib-1.0",
			"doCheck":           "1",
			"nativeCheckInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-pytest-check-hook",
		},
	}
	f, ok := hasRule(AuditPlan(makeGraph(bad), DefaultPlanAuditOptions()), "BLD008")
	if !ok || !f.AutoFixable || f.FixKind != "enable_parallel_checking" {
		t.Fatalf("expected BLD008 enable_parallel_checking, got %+v", f)
	}

	// Negative 1: enableParallelChecking explicitly false ("")
	explicitFalse := &Derivation{
		Path: "/nix/store/22222222222222222222222222222222-pylib-serial-1.0.drv",
		Env: map[string]string{
			"name":                   "pylib-serial-1.0",
			"doCheck":                "1",
			"enableParallelChecking": "",
			"nativeCheckInputs":      "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-pytest-check-hook",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(explicitFalse), DefaultPlanAuditOptions()), "BLD008"); ok {
		t.Fatalf("false positive BLD008 when enableParallelChecking is explicitly empty")
	}

	// Negative 2: pytest -n auto in checkPhase
	manualParallel := &Derivation{
		Path: "/nix/store/33333333333333333333333333333333-pylib-par-1.0.drv",
		Env: map[string]string{
			"name":       "pylib-par-1.0",
			"doCheck":    "1",
			"checkPhase": "pytest -n auto tests/",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(manualParallel), DefaultPlanAuditOptions()), "BLD008"); ok {
		t.Fatalf("false positive BLD008 when checkPhase runs pytest -n auto")
	}
}

func TestBLD009_HeavyNativeBuildInputs(t *testing.T) {
	// Positive 1: bloated metapackages in nativeBuildInputs (including real Nixpkgs git-with-svn & pandoc-cli)
	bloated := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-docs-1.0.drv",
		Env: map[string]string{
			"name":              "docs-1.0",
			"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-git-with-svn-2.56.1 /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-pandoc-cli-3.11 /nix/store/cccccccccccccccccccccccccccccccc-texlive-combined-full-2025",
		},
	}
	f1, ok := hasRule(AuditPlan(makeGraph(bloated), DefaultPlanAuditOptions()), "BLD009")
	if !ok || !strings.Contains(f1.Evidence, "pandoc-cli-3.11") || !strings.Contains(f1.Evidence, "git-with-svn-2.56.1") {
		t.Fatalf("expected BLD009 for bloated nativeBuildInputs, got %+v", f1)
	}

	// Positive 2: build-only tools mistakenly placed in buildInputs
	misplaced := &Derivation{
		Path: "/nix/store/22222222222222222222222222222222-app-1.0.drv",
		Env: map[string]string{
			"name":        "app-1.0",
			"buildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-4.5.0 /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-pkg-config-wrapper-0.29.2",
		},
	}
	f2, ok := hasRule(AuditPlan(makeGraph(misplaced), DefaultPlanAuditOptions()), "BLD009")
	if !ok || !strings.Contains(f2.Evidence, "cmake-4.5.0") || !strings.Contains(f2.Evidence, "pkg-config-wrapper-0.29.2") {
		t.Fatalf("expected BLD009 for misplaced buildInputs, got %+v", f2)
	}

	// Negative: proper placement (pkg-config in nativeBuildInputs, openssl in buildInputs)
	clean := &Derivation{
		Path: "/nix/store/33333333333333333333333333333333-clean-1.0.drv",
		Env: map[string]string{
			"name":                   "clean-1.0",
			"nativeBuildInputs":      "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-pkg-config-wrapper-0.29.2",
			"buildInputs":            "/nix/store/cccccccccccccccccccccccccccccccc-openssl-3.3.2",
			"enableParallelBuilding": "1",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(clean), DefaultPlanAuditOptions()), "BLD009"); ok {
		t.Fatalf("false positive BLD009 on clean inputs")
	}
}

func TestBLD010_SlowSingleThreadedCompression(t *testing.T) {
	// Positive 1: gzip in installPhase
	slowGzip := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-bundle-1.0.drv",
		Env: map[string]string{
			"name":         "bundle-1.0",
			"installPhase": "mkdir -p $out; gzip -9 data.tar > $out/data.tar.gz",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(slowGzip), DefaultPlanAuditOptions()), "BLD010"); !ok {
		t.Fatalf("expected BLD010 for gzip compression")
	}

	// Positive 2: tar -cJf
	slowTar := &Derivation{
		Path: "/nix/store/22222222222222222222222222222222-tarball-1.0.drv",
		Env: map[string]string{
			"name":         "tarball-1.0",
			"buildCommand": "tar -cJf $out/archive.tar.xz ./src",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(slowTar), DefaultPlanAuditOptions()), "BLD010"); !ok {
		t.Fatalf("expected BLD010 for tar -cJf")
	}

	// Negative 1: parallel compression (xz -T0, pigz, zstd)
	fastXZ := &Derivation{
		Path: "/nix/store/33333333333333333333333333333333-fast-xz-1.0.drv",
		Env: map[string]string{
			"name":         "fast-xz-1.0",
			"installPhase": "xz -T0 -9 data.tar",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(fastXZ), DefaultPlanAuditOptions()), "BLD010"); ok {
		t.Fatalf("false positive BLD010 on xz -T0")
	}

	// Negative 2: decompression (gzip -d / tar -xzf)
	decomp := &Derivation{
		Path: "/nix/store/44444444444444444444444444444444-unpack-1.0.drv",
		Env: map[string]string{
			"name":        "unpack-1.0",
			"unpackPhase": "tar -xzf $src; gzip -d extra.gz",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(decomp), DefaultPlanAuditOptions()), "BLD010"); ok {
		t.Fatalf("false positive BLD010 on decompression")
	}
}

func TestBLD011_CmakeWithoutNinja(t *testing.T) {
	// Positive: cmake in nativeBuildInputs without ninja
	noNinja := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-cppapp-1.0.drv",
		Env: map[string]string{
			"name":                   "cppapp-1.0",
			"nativeBuildInputs":      "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-4.5.0",
			"enableParallelBuilding": "1",
		},
	}
	f, ok := hasRule(AuditPlan(makeGraph(noNinja), DefaultPlanAuditOptions()), "BLD011")
	if !ok || !f.AutoFixable || f.FixKind != "add_ninja" {
		t.Fatalf("expected BLD011 add_ninja, got %+v", f)
	}

	// Negative 1: cmake WITH ninja
	withNinja := &Derivation{
		Path: "/nix/store/22222222222222222222222222222222-cppapp-fast-1.0.drv",
		Env: map[string]string{
			"name":                   "cppapp-fast-1.0",
			"nativeBuildInputs":      "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-4.5.0 /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-ninja-1.13.2",
			"enableParallelBuilding": "1",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(withNinja), DefaultPlanAuditOptions()), "BLD011"); ok {
		t.Fatalf("false positive BLD011 when ninja is present")
	}

	// Negative 2: extra-cmake-modules alone is not cmake
	ecmOnly := &Derivation{
		Path: "/nix/store/33333333333333333333333333333333-kde-thing-1.0.drv",
		Env: map[string]string{
			"name":              "kde-thing-1.0",
			"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-extra-cmake-modules-6.5.0",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(ecmOnly), DefaultPlanAuditOptions()), "BLD011"); ok {
		t.Fatalf("false positive BLD011 on extra-cmake-modules")
	}
}

func TestBLD012_GoBuildPlanInefficiency(t *testing.T) {
	// Positive: buildGoModule missing subPackages and CGO_ENABLED=0
	badGo := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-mycli-1.0.drv",
		Env: map[string]string{
			"name":              "mycli-1.0",
			"vendorHash":        "sha256-AAAA=",
			"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-go-1.23.4",
		},
	}
	f, ok := hasRule(AuditPlan(makeGraph(badGo), DefaultPlanAuditOptions()), "BLD012")
	if !ok || !strings.Contains(f.Evidence, "subPackages") || !strings.Contains(f.Evidence, "CGO_ENABLED") {
		t.Fatalf("expected BLD012 with subPackages + CGO_ENABLED, got %+v", f)
	}

	// Negative 1: well-configured buildGoModule with subPackages + CGO_ENABLED=0
	goodGo := &Derivation{
		Path: "/nix/store/22222222222222222222222222222222-mycli-good-1.0.drv",
		Env: map[string]string{
			"name":              "mycli-good-1.0",
			"vendorHash":        "sha256-AAAA=",
			"subPackages":       "cmd/mycli",
			"CGO_ENABLED":       "0",
			"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-go-1.23.4",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(goodGo), DefaultPlanAuditOptions()), "BLD012"); ok {
		t.Fatalf("false positive BLD012 on optimized buildGoModule")
	}

	// Negative 2: FOD go-modules vendor derivation skipped
	fodGo := &Derivation{
		Path:    "/nix/store/33333333333333333333333333333333-mycli-1.0-go-modules.drv",
		Outputs: []DrvOutput{{Name: "out", Path: "/nix/store/3333-go-modules", HashAlgo: "r:sha256", Hash: "deadbeef"}},
		Env: map[string]string{
			"name":       "mycli-1.0-go-modules",
			"vendorHash": "sha256-AAAA=",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(fodGo), DefaultPlanAuditOptions()), "BLD012"); ok {
		t.Fatalf("false positive BLD012 on go-modules FOD")
	}
}

func TestBLD013_RustBuildPlanInefficiency(t *testing.T) {
	// Positive 1: buildRustPackage with full LTO & debug info
	badRust := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-myrust-1.0.drv",
		Env: map[string]string{
			"name":                        "myrust-1.0",
			"cargoDeps":                   "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-myrust-vendor",
			"CARGO_PROFILE_RELEASE_LTO":   "fat",
			"CARGO_PROFILE_RELEASE_DEBUG": "true",
		},
	}
	f1, ok := hasRule(AuditPlan(makeGraph(badRust), DefaultPlanAuditOptions()), "BLD013")
	if !ok || !strings.Contains(f1.Evidence, "LTO") || !strings.Contains(f1.Evidence, "DEBUG") {
		t.Fatalf("expected BLD013 for fat LTO + debug, got %+v", f1)
	}

	// Positive 2: cargo build without cargoDeps separation
	noDeps := &Derivation{
		Path: "/nix/store/22222222222222222222222222222222-rawrust-1.0.drv",
		Env: map[string]string{
			"name":              "rawrust-1.0",
			"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cargo-1.82.0",
			"buildPhase":        "cargo build --release",
		},
	}
	f2, ok := hasRule(AuditPlan(makeGraph(noDeps), DefaultPlanAuditOptions()), "BLD013")
	if !ok || !strings.Contains(f2.Evidence, "cargoDeps") {
		t.Fatalf("expected BLD013 for missing cargoDeps, got %+v", f2)
	}

	// Negative: clean buildRustPackage with cargoDeps and no slow LTO/debug
	goodRust := &Derivation{
		Path: "/nix/store/33333333333333333333333333333333-goodrust-1.0.drv",
		Env: map[string]string{
			"name":                      "goodrust-1.0",
			"cargoDeps":                 "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-goodrust-vendor",
			"CARGO_PROFILE_RELEASE_LTO": "thin",
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(goodRust), DefaultPlanAuditOptions()), "BLD013"); ok {
		t.Fatalf("false positive BLD013 on clean buildRustPackage")
	}
}

func TestBLD014_MonolithicMultiToolchain(t *testing.T) {
	// Positive: 4 toolchains (nodejs, rust, go, python) in one build drv
	mono := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-megamonolith-1.0.drv",
		Env: map[string]string{
			"name": "megamonolith-1.0",
			"nativeBuildInputs": strings.Join([]string{
				"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nodejs-22.11.0",
				"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-rustc-1.82.0",
				"/nix/store/cccccccccccccccccccccccccccccccc-go-1.23.4",
				"/nix/store/dddddddddddddddddddddddddddddddd-python3-3.12.7",
			}, " "),
		},
	}
	f, ok := hasRule(AuditPlan(makeGraph(mono), DefaultPlanAuditOptions()), "BLD014")
	if !ok || !strings.Contains(f.Evidence, "4 families") {
		t.Fatalf("expected BLD014 for 4 toolchains, got %+v", f)
	}

	// Negative 1: only 2 toolchains + gobject-introspection (must NOT match "go"!)
	twoOnly := &Derivation{
		Path: "/nix/store/22222222222222222222222222222222-normal-app-1.0.drv",
		Env: map[string]string{
			"name": "normal-app-1.0",
			"nativeBuildInputs": strings.Join([]string{
				"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nodejs-22.11.0",
				"/nix/store/dddddddddddddddddddddddddddddddd-python3-3.12.7",
				"/nix/store/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee-gobject-introspection-1.80.1",
			}, " "),
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(twoOnly), DefaultPlanAuditOptions()), "BLD014"); ok {
		t.Fatalf("false positive BLD014 on 2 toolchains + gobject-introspection")
	}

	// Negative 2: devShell / nix-shell intentionally bundles multiple toolchains
	shell := &Derivation{
		Path: "/nix/store/33333333333333333333333333333333-nix-shell.drv",
		Env: map[string]string{
			"name": "nix-shell",
			"nativeBuildInputs": strings.Join([]string{
				"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nodejs-22.11.0",
				"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-rustc-1.82.0",
				"/nix/store/cccccccccccccccccccccccccccccccc-go-1.23.4",
			}, " "),
		},
	}
	if _, ok := hasRule(AuditPlan(makeGraph(shell), DefaultPlanAuditOptions()), "BLD014"); ok {
		t.Fatalf("false positive BLD014 on nix-shell aggregate")
	}
}

func TestStructuredAttrsSupport(t *testing.T) {
	// Structured-attrs derivation with cmake without ninja, doCheck=true without enableParallelChecking,
	// and explicit enableParallelBuilding=false (should NOT fire BLD005!).
	payload := map[string]any{
		"name":                   "structured-1.0",
		"pname":                  "structured",
		"nativeBuildInputs":      []string{"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-4.5.0"},
		"doCheck":                true,
		"enableParallelBuilding": false,
		"env": map[string]any{
			"FOO": "bar",
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	drv := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-structured-1.0.drv",
		Env: map[string]string{
			"__json": string(raw),
			"out":    "/nix/store/11111111111111111111111111111111-structured-1.0",
		},
	}

	rep := AuditPlan(makeGraph(drv), DefaultPlanAuditOptions())
	if _, ok := hasRule(rep, "BLD005"); ok {
		t.Fatalf("false positive BLD005 on structuredAttrs with explicit enableParallelBuilding=false")
	}
	f11, ok := hasRule(rep, "BLD011")
	if !ok || f11.Pname != "structured" {
		t.Fatalf("expected BLD011 with pname=structured, got %+v", rep.Findings)
	}
	if _, ok := hasRule(rep, "BLD008"); !ok {
		t.Fatalf("expected BLD008 on structuredAttrs doCheck=true without enableParallelChecking")
	}
}

func TestOptionsSortingAndFormatters(t *testing.T) {
	// Nil & empty graphs
	emptyRep := AuditPlan(nil, PlanAuditOptions{})
	if emptyRep.TotalDrvs != 0 || emptyRep.TotalFindings != 0 || len(emptyRep.Findings) != 0 {
		t.Fatalf("unexpected empty report: %+v", emptyRep)
	}
	if s, err := FormatPlanAuditJSON(nil); err != nil || s != "{}\n" {
		t.Fatalf("FormatPlanAuditJSON(nil) = %q, %v", s, err)
	}
	if !strings.Contains(FormatPlanAuditLLM(nil), "No audit data") {
		t.Fatalf("unexpected FormatPlanAuditLLM(nil)")
	}

	// Graph with both warning (BLD011) and info (BLD008, BLD010) findings
	drv := &Derivation{
		Path: "/nix/store/11111111111111111111111111111111-multi-1.0.drv",
		Env: map[string]string{
			"name":                   "multi-1.0",
			"pname":                  "multi",
			"nativeBuildInputs":      "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-4.5.0",
			"enableParallelBuilding": "1",
			"doCheck":                "1",
			"installPhase":           "gzip -9 out.tar",
		},
	}
	g := makeGraph(drv)

	// Zero-value opts applies defaults (IncludeInfo=true, TopN=30)
	repAll := AuditPlan(g, PlanAuditOptions{})
	if repAll.TotalFindings < 3 {
		t.Fatalf("expected >= 3 findings (BLD011, BLD008, BLD010), got %d: %+v", repAll.TotalFindings, repAll.Findings)
	}
	// Warning must sort ahead of info
	if repAll.Findings[0].Severity != "warning" {
		t.Errorf("expected warning sorted first, got %s (%s)", repAll.Findings[0].Severity, repAll.Findings[0].RuleID)
	}

	// IncludeInfo=false filters out info findings
	repNoInfo := AuditPlan(g, PlanAuditOptions{TopN: 30, InspectStore: true, IncludeInfo: false})
	for _, f := range repNoInfo.Findings {
		if f.Severity == "info" {
			t.Errorf("IncludeInfo=false leaked info finding: %+v", f)
		}
	}
	if repNoInfo.BySeverity["info"] != 0 {
		t.Errorf("expected 0 info in BySeverity, got %d", repNoInfo.BySeverity["info"])
	}

	// TopN truncation keeps TotalFindings & ByRule intact
	repTop1 := AuditPlan(g, PlanAuditOptions{TopN: 1, InspectStore: true, IncludeInfo: true})
	if len(repTop1.Findings) != 1 || repTop1.TotalFindings != repAll.TotalFindings {
		t.Errorf("TopN=1 mismatch: len=%d total=%d wantTotal=%d", len(repTop1.Findings), repTop1.TotalFindings, repAll.TotalFindings)
	}

	// JSON round-trip
	js, err := FormatPlanAuditJSON(repAll)
	if err != nil {
		t.Fatalf("FormatPlanAuditJSON failed: %v", err)
	}
	var decoded PlanAuditReport
	if err := json.Unmarshal([]byte(js), &decoded); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, js)
	}
	if decoded.TotalFindings != repAll.TotalFindings || decoded.AutoFixable != repAll.AutoFixable {
		t.Errorf("JSON round-trip mismatch: %+v vs %+v", decoded, repAll)
	}

	// LLM Markdown output
	md := FormatPlanAuditLLM(repAll)
	for _, want := range []string{"# Nix Build-Plan Audit Report", "BLD011", "add_ninja", "## Recommendations"} {
		if !strings.Contains(md, want) {
			t.Errorf("FormatPlanAuditLLM missing %q:\n%s", want, md)
		}
	}
}

func TestRealNixStoreDrvScanning(t *testing.T) {
	entries, err := os.ReadDir("/nix/store")
	if err != nil {
		t.Skipf("/nix/store not readable: %v", err)
	}
	var drvPaths []string
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".drv") {
			drvPaths = append(drvPaths, filepath.Join("/nix/store", ent.Name()))
			if len(drvPaths) >= 35 {
				break
			}
		}
	}
	if len(drvPaths) == 0 {
		t.Skip("no .drv files found in /nix/store")
	}

	g := &DrvGraph{Nodes: make(map[string]*Derivation, len(drvPaths))}
	for _, p := range drvPaths {
		drv, err := ParseDrvFile(p, p)
		if err != nil {
			continue
		}
		g.Nodes[p] = drv
		g.Roots = append(g.Roots, p)
	}
	g.TotalDrvs = len(g.Nodes)
	if g.TotalDrvs == 0 {
		t.Skip("no parseable .drv files in /nix/store sample")
	}

	start := time.Now()
	rep := AuditPlan(g, DefaultPlanAuditOptions())
	elapsed := time.Since(start)
	if rep.AuditedDrvs != g.TotalDrvs {
		t.Fatalf("audited %d != total %d", rep.AuditedDrvs, g.TotalDrvs)
	}
	if elapsed > 2*time.Second {
		t.Errorf("auditing %d store .drv files took too long: %v", g.TotalDrvs, elapsed)
	}
	if _, err := FormatPlanAuditJSON(rep); err != nil {
		t.Fatalf("FormatPlanAuditJSON on real store drvs failed: %v", err)
	}
	if md := FormatPlanAuditLLM(rep); !strings.Contains(md, "# Nix Build-Plan Audit Report") {
		t.Fatalf("unexpected LLM output on real store drvs")
	}
	t.Logf("audited %d real /nix/store/*.drv files in %v -> %d findings (%d auto-fixable)",
		rep.AuditedDrvs, elapsed, rep.TotalFindings, rep.AutoFixable)
}

func TestLiveNixInstantiateAudit(t *testing.T) {
	if _, err := exec.LookPath("nix-instantiate"); err != nil {
		t.Skip("nix-instantiate not in PATH")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Build a minimal self-contained derivation expression using <nixpkgs> if available; skip cleanly if <nixpkgs> is missing.
	expr := `
let
  pkgs = import <nixpkgs> {};
in {
  badNoCC = pkgs.stdenv.mkDerivation {
    pname = "bad-nocc-demo";
    version = "1.0";
    dontUnpack = true;
    dontConfigure = true;
    dontBuild = true;
    installPhase = "mkdir -p $out/bin; echo hi > $out/bin/hi";
  };
  goodNoCC = pkgs.stdenvNoCC.mkDerivation {
    pname = "good-nocc-demo";
    version = "1.0";
    dontUnpack = true;
    dontConfigure = true;
    dontBuild = true;
    installPhase = "mkdir -p $out/bin; echo hi > $out/bin/hi";
  };
  tinyGlue = pkgs.runCommand "tiny-glue-demo" {} "mkdir -p $out; echo ok > $out/ok";
}`

	cmd := exec.CommandContext(ctx, "nix-instantiate", "--expr", expr)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("nix-instantiate <nixpkgs> unavailable in test env: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	var roots []string
	for _, line := range strings.Split(string(out), "\n") {
		clean := StripDrvOutputSuffix(line)
		if strings.HasSuffix(clean, ".drv") && strings.HasPrefix(clean, "/nix/store/") {
			roots = append(roots, clean)
		}
	}
	if len(roots) < 3 {
		t.Fatalf("expected 3 root drvs from nix-instantiate, got %v (raw: %s)", roots, string(out))
	}

	// Load only the 3 root drvs directly so we assert exact rules on them without noise from nixpkgs bootstrap closure.
	g := &DrvGraph{Nodes: make(map[string]*Derivation, len(roots)), Roots: roots}
	for _, r := range roots {
		drv, err := ParseDrvFile(r, r)
		if err != nil {
			t.Fatalf("ParseDrvFile(%s): %v", r, err)
		}
		g.Nodes[r] = drv
	}
	g.TotalDrvs = len(g.Nodes)

	rep := AuditPlan(g, DefaultPlanAuditOptions())

	var sawBadNoCC, sawGoodNoCC, sawTinyGlue bool
	for _, f := range rep.Findings {
		if f.RuleID == "BLD006" && f.Pname == "bad-nocc-demo" {
			sawBadNoCC = true
		}
		if f.RuleID == "BLD006" && f.Pname == "good-nocc-demo" {
			sawGoodNoCC = true
		}
		if f.RuleID == "BLD003" && f.DrvName == "tiny-glue-demo" && f.FixKind == "prefer_local_build" {
			sawTinyGlue = true
		}
	}
	if !sawBadNoCC {
		t.Errorf("expected BLD006 on bad-nocc-demo; findings=%+v", rep.Findings)
	}
	if sawGoodNoCC {
		t.Errorf("false positive BLD006 on good-nocc-demo; findings=%+v", rep.Findings)
	}
	if !sawTinyGlue {
		t.Errorf("expected BLD003 prefer_local_build on tiny-glue-demo; findings=%+v", rep.Findings)
	}
}

func TestLiveIetsDumpDrvsAudit(t *testing.T) {
	if _, err := exec.LookPath("iets"); err != nil {
		t.Skip("iets not in PATH")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	dumpDir := t.TempDir()
	expr := `derivation {
  name = "iets-audit-demo-1.0";
  pname = "iets-audit-demo";
  system = builtins.currentSystem;
  builder = "/bin/sh";
  args = [ "-c" "echo ok > $out" ];
  buildCommand = "tar -czf $out/out.tar.gz .";
  nativeBuildInputs = "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-4.5.0";
  doCheck = "1";
}`
	cmd := exec.CommandContext(ctx, "iets", "eval", "--impure", "--dump-drvs", dumpDir, "--strict", "-E", expr)
	cmd.Env = append(os.Environ(), "IETS_PROGRESS=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("iets eval --dump-drvs unavailable/failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	g, err := LoadDumpDir(dumpDir)
	if err != nil {
		t.Fatalf("LoadDumpDir failed: %v", err)
	}
	if g.TotalDrvs == 0 {
		t.Fatalf("expected at least 1 dumped drv from iets")
	}

	rep := AuditPlan(g, DefaultPlanAuditOptions())
	if _, ok := hasRule(rep, "BLD010"); !ok {
		t.Errorf("expected BLD010 on iets-dumped drv, got %+v", rep.Findings)
	}
	if _, ok := hasRule(rep, "BLD011"); !ok {
		t.Errorf("expected BLD011 on iets-dumped drv, got %+v", rep.Findings)
	}
	if _, ok := hasRule(rep, "BLD008"); !ok {
		t.Errorf("expected BLD008 on iets-dumped drv, got %+v", rep.Findings)
	}
}
