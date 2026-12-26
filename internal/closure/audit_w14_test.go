package closure

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTree creates files (relative path -> content) under dir; paths ending in "/" are directories.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if strings.HasSuffix(rel, "/") {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func stdenvMakeDrv(name, src string, extra map[string]string) *Derivation {
	env := map[string]string{
		"name":         name,
		"src":          src,
		"stdenv":       "/nix/store/00000000000000000000000000000000-stdenv-linux",
		"installPhase": "mkdir -p $out/bin && cp app $out/bin/",
	}
	for k, v := range extra {
		env[k] = v
	}
	return &Derivation{
		Path: fmt.Sprintf("/nix/store/%032d-%s.drv", len(name), name),
		Env:  env,
	}
}

func TestAuditPlanNoTruncateReturnsAllFindings(t *testing.T) {
	var drvs []*Derivation
	for i := 0; i < 40; i++ {
		drvs = append(drvs, &Derivation{
			Path: fmt.Sprintf("/nix/store/%032d-cm%02d-1.0.drv", i, i),
			Env: map[string]string{
				"name":              fmt.Sprintf("cm%02d-1.0", i),
				"nativeBuildInputs": "/nix/store/" + strings.Repeat("c", 32) + "-cmake-3.30.0",
			},
		})
	}
	g := makeGraph(drvs...)

	def := AuditPlan(g, DefaultPlanAuditOptions())
	if def.TotalFindings < 40 {
		t.Fatalf("expected >= 40 total findings, got %d", def.TotalFindings)
	}
	if len(def.Findings) != 30 {
		t.Fatalf("default TopN must truncate to 30, got %d", len(def.Findings))
	}

	// TopN == 0 with other fields set keeps the historical default of 30.
	zero := AuditPlan(g, PlanAuditOptions{TopN: 0, InspectStore: true, IncludeInfo: true})
	if len(zero.Findings) != 30 {
		t.Errorf("TopN=0 must keep default truncation of 30, got %d", len(zero.Findings))
	}

	all := AuditPlan(g, PlanAuditOptions{TopN: 5, InspectStore: true, IncludeInfo: true, NoTruncate: true})
	if len(all.Findings) != all.TotalFindings || all.TotalFindings != def.TotalFindings {
		t.Errorf("NoTruncate must return all findings: got %d of %d (default total %d)", len(all.Findings), all.TotalFindings, def.TotalFindings)
	}

	neg := AuditPlan(g, PlanAuditOptions{TopN: -1, InspectStore: true, IncludeInfo: true})
	if len(neg.Findings) != neg.TotalFindings {
		t.Errorf("negative TopN must be unlimited: got %d of %d", len(neg.Findings), neg.TotalFindings)
	}

	if DefaultPlanAuditOptions().TopN != 30 || DefaultPlanAuditOptions().NoTruncate {
		t.Errorf("DefaultPlanAuditOptions changed: %+v", DefaultPlanAuditOptions())
	}
}

func TestBLD005ImplicitMakefileStdenv(t *testing.T) {
	for _, mk := range []string{"Makefile", "GNUmakefile", "makefile"} {
		t.Run(mk, func(t *testing.T) {
			src := t.TempDir()
			writeTree(t, src, map[string]string{mk: "all:\n\tcc -o app main.c\n", "main.c": "int main(){return 0;}\n"})
			drv := stdenvMakeDrv("cproj-1.0", src, nil)
			rep := AuditPlan(makeGraph(drv), DefaultPlanAuditOptions())
			f, ok := hasRule(rep, "BLD005")
			if !ok {
				t.Fatalf("expected BLD005 on implicit-%s stdenv build, got %+v", mk, rep.Findings)
			}
			if f.FixKind != "enable_parallel_building" || !strings.Contains(f.Evidence, "implicit") || !strings.Contains(f.Evidence, mk) {
				t.Errorf("unexpected BLD005 metadata: kind=%q evidence=%q", f.FixKind, f.Evidence)
			}
			if _, ok := hasRule(rep, "BLD007"); ok {
				t.Errorf("BLD007 must not fire on implicit-%s build (dontBuild would break it)", mk)
			}
		})
	}
}

func TestBLD005ImplicitMakefileNegatives(t *testing.T) {
	src := t.TempDir()
	writeTree(t, src, map[string]string{"Makefile": "all:\n", "main.c": "int main(){return 0;}\n"})

	cases := map[string]*Derivation{
		"explicit_enable":  stdenvMakeDrv("a-1.0", src, map[string]string{"enableParallelBuilding": "1"}),
		"explicit_disable": stdenvMakeDrv("b-1.0", src, map[string]string{"enableParallelBuilding": ""}),
		"custom_buildPhase": stdenvMakeDrv("c-1.0", src, map[string]string{
			"buildPhase": "./build.sh",
		}),
		"dontBuild":  stdenvMakeDrv("d-1.0", src, map[string]string{"dontBuild": "1"}),
		"go_module":  stdenvMakeDrv("e-1.0", src, map[string]string{"vendorHash": "sha256-xyz"}),
		"rust_crate": stdenvMakeDrv("f-1.0", src, map[string]string{"cargoDeps": "/nix/store/" + strings.Repeat("d", 32) + "-vendor"}),
		"python_hook": stdenvMakeDrv("g-1.0", src, map[string]string{
			"nativeBuildInputs": "/nix/store/" + strings.Repeat("e", 32) + "-pypa-build-hook.sh",
		}),
		"no_stdenv": func() *Derivation {
			d := stdenvMakeDrv("h-1.0", src, nil)
			delete(d.Env, "stdenv")
			return d
		}(),
	}
	for name, drv := range cases {
		t.Run(name, func(t *testing.T) {
			if f, ok := hasRule(AuditPlan(makeGraph(drv), DefaultPlanAuditOptions()), "BLD005"); ok {
				t.Errorf("unexpected BLD005: %+v", f)
			}
		})
	}

	// No Makefile in src: plain install-only stdenv derivation is not make-based.
	noMk := t.TempDir()
	writeTree(t, noMk, map[string]string{"bin/tool.sh": "#!/bin/sh\n"})
	if f, ok := hasRule(AuditPlan(makeGraph(stdenvMakeDrv("i-1.0", noMk, nil)), DefaultPlanAuditOptions()), "BLD005"); ok {
		t.Errorf("unexpected BLD005 without Makefile: %+v", f)
	}

	// InspectStore disabled: src is never read, so implicit Makefile detection is off.
	opts := PlanAuditOptions{TopN: 30, InspectStore: false, IncludeInfo: true}
	if f, ok := hasRule(AuditPlan(makeGraph(stdenvMakeDrv("j-1.0", src, nil)), opts), "BLD005"); ok {
		t.Errorf("unexpected BLD005 with InspectStore=false: %+v", f)
	}

	// Makefile in a subdirectory only (not src root) must not count.
	sub := t.TempDir()
	writeTree(t, sub, map[string]string{"vendor/lib/Makefile": "all:\n", "share/data.json": "{}"})
	if f, ok := hasRule(AuditPlan(makeGraph(stdenvMakeDrv("k-1.0", sub, nil)), DefaultPlanAuditOptions()), "BLD005"); ok {
		t.Errorf("unexpected BLD005 for nested-only Makefile: %+v", f)
	}
}

func TestBLD007ImplicitMakefileExclusion(t *testing.T) {
	// Script/asset package without Makefile: BLD007 still fires (true positive preserved).
	scripts := t.TempDir()
	writeTree(t, scripts, map[string]string{"bin/bundle-info.sh": "#!/bin/sh\n", "share/schema.json": "{}"})
	if _, ok := hasRule(AuditPlan(makeGraph(stdenvMakeDrv("scripts-1.0", scripts, nil)), DefaultPlanAuditOptions()), "BLD007"); !ok {
		t.Errorf("expected BLD007 on install-only script package without Makefile")
	}

	// With a root Makefile the default buildPhase runs make: no BLD007.
	mk := t.TempDir()
	writeTree(t, mk, map[string]string{"Makefile": "all:\n", "main.c": ""})
	if f, ok := hasRule(AuditPlan(makeGraph(stdenvMakeDrv("mk-1.0", mk, nil)), DefaultPlanAuditOptions()), "BLD007"); ok {
		t.Errorf("unexpected BLD007 on implicit-Makefile build: %+v", f)
	}

	// Makefile present but dontBuild already set: only dontConfigure is missing, which is safe to suggest.
	d := stdenvMakeDrv("mk2-1.0", mk, map[string]string{"dontBuild": "1"})
	f, ok := hasRule(AuditPlan(makeGraph(d), DefaultPlanAuditOptions()), "BLD007")
	if !ok || f.FixKind != "dont_configure" {
		t.Errorf("expected BLD007 dont_configure when dontBuild=1 already, got ok=%v %+v", ok, f)
	}

	// InspectStore disabled keeps legacy behavior (src is not read).
	opts := PlanAuditOptions{TopN: 30, InspectStore: false, IncludeInfo: true}
	if _, ok := hasRule(AuditPlan(makeGraph(stdenvMakeDrv("mk3-1.0", mk, nil)), opts), "BLD007"); !ok {
		t.Errorf("expected legacy BLD007 when InspectStore=false")
	}
}

func TestBLD001FilesetGuidanceForDocs(t *testing.T) {
	docsRepo := t.TempDir()
	writeTree(t, docsRepo, map[string]string{
		".git/HEAD":            "ref: refs/heads/main\n",
		"README.md":            "# demo\n",
		"docs/architecture.md": "arch\n",
		"Makefile":             "all:\n",
		"src/main.c":           "",
	})
	drv := &Derivation{
		Path: "/nix/store/" + strings.Repeat("1", 32) + "-docs-app-1.0.drv",
		Env:  map[string]string{"name": "docs-app-1.0", "src": docsRepo},
	}
	f, ok := hasRule(AuditPlan(makeGraph(drv), DefaultPlanAuditOptions()), "BLD001")
	if !ok {
		t.Fatalf("expected BLD001")
	}
	for _, want := range []string{"lib.fileset.toSource", "lib.cleanSource", "does NOT remove README.md", "docs/"} {
		if !strings.Contains(f.Suggestion, want) {
			t.Errorf("BLD001 suggestion missing %q: %q", want, f.Suggestion)
		}
	}
	if !strings.Contains(f.Message, "README.md") || !strings.Contains(f.Message, "docs/") {
		t.Errorf("BLD001 message should list documentation files: %q", f.Message)
	}
	if f.FixKind != "clean_source" || !f.AutoFixable {
		t.Errorf("BLD001 fix metadata changed: %+v", f)
	}

	// Without documentation files the generic suggestion is kept.
	gitOnly := t.TempDir()
	writeTree(t, gitOnly, map[string]string{".git/HEAD": "x", "Makefile": "all:\n"})
	drv2 := &Derivation{
		Path: "/nix/store/" + strings.Repeat("2", 32) + "-git-app-1.0.drv",
		Env:  map[string]string{"name": "git-app-1.0", "src": gitOnly},
	}
	f2, ok := hasRule(AuditPlan(makeGraph(drv2), DefaultPlanAuditOptions()), "BLD001")
	if !ok {
		t.Fatalf("expected BLD001 on .git-only src")
	}
	if strings.Contains(f2.Suggestion, "does NOT remove") {
		t.Errorf("docs-specific guidance must not appear without docs: %q", f2.Suggestion)
	}
}
