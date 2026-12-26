package closure

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestAuditPlanAdversarialGraphsAndStructuredAttrs(t *testing.T) {
	t.Run("nil_and_empty_graphs", func(t *testing.T) {
		for _, g := range []*DrvGraph{
			nil,
			{},
			{Nodes: map[string]*Derivation{}},
			{Nodes: map[string]*Derivation{"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nil.drv": nil}},
		} {
			rep := AuditPlan(g, PlanAuditOptions{})
			if rep == nil {
				t.Fatal("AuditPlan returned nil report")
			}
			if rep.TotalFindings != 0 || len(rep.Findings) != 0 {
				t.Errorf("expected 0 findings, got %+v", rep)
			}
		}
		if FormatPlanAuditLLM(nil) == "" {
			t.Errorf("FormatPlanAuditLLM(nil) returned empty")
		}
		if js, err := FormatPlanAuditJSON(nil); err != nil || !json.Valid([]byte(js)) {
			t.Errorf("FormatPlanAuditJSON(nil) invalid: err=%v js=%q", err, js)
		}
	})

	t.Run("cyclic_drv_graph_terminates_quickly", func(t *testing.T) {
		a := "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cyc-a-1.0.drv"
		b := "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-cyc-b-1.0.drv"
		c := "/nix/store/cccccccccccccccccccccccccccccccc-cyc-c-1.0.drv"
		g := makeGraph(
			&Derivation{Path: a, InputDrvs: map[string][]string{b: {"out"}, a: {"out"}}, Env: map[string]string{"name": "cyc-a-1.0"}},
			&Derivation{Path: b, InputDrvs: map[string][]string{c: {"out"}}, Env: map[string]string{"name": "cyc-b-1.0"}},
			&Derivation{Path: c, InputDrvs: map[string][]string{a: {"out"}}, Env: map[string]string{"name": "cyc-c-1.0"}},
		)

		done := make(chan *PlanAuditReport, 1)
		go func() {
			done <- AuditPlan(g, DefaultPlanAuditOptions())
		}()

		select {
		case rep := <-done:
			if rep == nil || rep.AuditedDrvs != 3 {
				t.Fatalf("unexpected report on cyclic graph: %+v", rep)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("AuditPlan hung on cyclic DrvGraph")
		}
	})

	t.Run("malformed_truncated_and_hostile_structured_attrs_json", func(t *testing.T) {
		payloads := []string{
			"",
			"{",
			"{invalid json",
			`{"pname": "truncated`,
			`{"enableParallelBuilding": null, "doCheck": [1,2,3], "env": "not-a-map", "nativeBuildInputs": [null, 42, {"k":"v"}]}`,
			`{"__json": "nested", "pname": {"not":"a string"}, "subPackages": 123, "outputs": true}`,
			`{"env": {"CGO_ENABLED": 0, "enableParallelBuilding": false, "enableParallelChecking": ""}}`,
			`[]`,
			`null`,
		}
		var drvs []*Derivation
		for i, raw := range payloads {
			drvs = append(drvs, &Derivation{
				Path: fmt.Sprintf("/nix/store/%032d-struct-%d.drv", i+1, i),
				Env: map[string]string{
					"name":   fmt.Sprintf("struct-%d", i),
					"__json": raw,
				},
			})
		}
		// Also include a derivation with nil Env map.
		drvs = append(drvs, &Derivation{
			Path: "/nix/store/99999999999999999999999999999999-nilenv-1.0.drv",
			Name: "nilenv-1.0",
			Env:  nil,
		})

		rep := AuditPlan(makeGraph(drvs...), DefaultPlanAuditOptions())
		if rep == nil || rep.AuditedDrvs != len(drvs) {
			t.Fatalf("unexpected audit result on hostile __json: %+v", rep)
		}
	})

	t.Run("bld001_missing_unreadable_symlink_and_circular_symlink_dirs", func(t *testing.T) {
		tmp := t.TempDir()

		missingDir := filepath.Join(tmp, "does-not-exist")

		// Circular symlinks: loopA -> loopB -> loopA
		loopA := filepath.Join(tmp, "loopA")
		loopB := filepath.Join(tmp, "loopB")
		if err := os.Symlink(loopB, loopA); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(loopA, loopB); err != nil {
			t.Fatal(err)
		}

		// Directory containing a self-referential circular symlink subdir + broken symlink
		selfLoopDir := filepath.Join(tmp, "self-loop-dir")
		if err := os.MkdirAll(selfLoopDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(selfLoopDir, filepath.Join(selfLoopDir, "again")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(tmp, "dangling-target"), filepath.Join(selfLoopDir, "broken")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(selfLoopDir, "main.c"), []byte("int main(){return 0;}\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Symlink pointing to a clean directory
		cleanTarget := filepath.Join(tmp, "clean-target")
		if err := os.MkdirAll(cleanTarget, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cleanTarget, "main.go"), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		symToClean := filepath.Join(tmp, "sym-clean")
		if err := os.Symlink(cleanTarget, symToClean); err != nil {
			t.Fatal(err)
		}

		// Unreadable directory (when non-root on Unix)
		unreadableDir := filepath.Join(tmp, "unreadable")
		if err := os.MkdirAll(unreadableDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			if err := os.Chmod(unreadableDir, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(unreadableDir, 0o755) })
		}

		g := makeGraph(
			&Derivation{
				Path:      "/nix/store/11111111111111111111111111111111-missing-src.drv",
				InputSrcs: []string{missingDir},
				Env:       map[string]string{"name": "missing-src", "src": missingDir},
			},
			&Derivation{
				Path:      "/nix/store/22222222222222222222222222222222-loop-src.drv",
				InputSrcs: []string{loopA, selfLoopDir},
				Env:       map[string]string{"name": "loop-src", "src": selfLoopDir},
			},
			&Derivation{
				Path:      "/nix/store/33333333333333333333333333333333-sym-src.drv",
				InputSrcs: []string{symToClean},
				Env:       map[string]string{"name": "sym-src", "src": symToClean},
			},
			&Derivation{
				Path:      "/nix/store/44444444444444444444444444444444-unreadable-src.drv",
				InputSrcs: []string{unreadableDir},
				Env:       map[string]string{"name": "unreadable-src", "src": unreadableDir},
			},
		)

		done := make(chan *PlanAuditReport, 1)
		go func() {
			done <- AuditPlan(g, DefaultPlanAuditOptions())
		}()

		select {
		case rep := <-done:
			if _, fired := hasRule(rep, "BLD001"); fired {
				t.Errorf("unexpected BLD001 false positive on clean/missing/symlink/unreadable dirs: %+v", rep.Findings)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("AuditPlan hung on circular symlink in inputSrcs")
		}
	})
}

func TestAuditPlanFalsePositiveSafetyAll14Rules(t *testing.T) {
	// BLD001: clean small source dir with no cache-busting artifacts must NOT trigger.
	t.Run("BLD001_clean_dir_no_fp", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte("all:\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "main.c"), []byte("int main(){return 0;}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		drv := &Derivation{
			Path:      "/nix/store/11111111111111111111111111111111-clean-1.0.drv",
			InputSrcs: []string{dir},
			Env:       map[string]string{"name": "clean-1.0", "src": dir},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(drv), DefaultPlanAuditOptions()), "BLD001"); ok {
			t.Errorf("false positive BLD001: %+v", f)
		}
	})

	// BLD002: high fan-in WITH split outputs ["out", "dev"] must NOT trigger; fan-in < 20 must NOT trigger.
	t.Run("BLD002_split_outputs_and_low_fanin_no_fp", func(t *testing.T) {
		splitPath := "/nix/store/11111111111111111111111111111111-splitlib-1.0.drv"
		splitDrv := &Derivation{
			Path: splitPath,
			Outputs: []DrvOutput{
				{Name: "out", Path: "/nix/store/1111-splitlib"},
				{Name: "dev", Path: "/nix/store/1111-splitlib-dev"},
			},
			Env: map[string]string{"name": "splitlib-1.0"},
		}
		drvs := []*Derivation{splitDrv}
		for i := 0; i < 25; i++ {
			drvs = append(drvs, &Derivation{
				Path:      fmt.Sprintf("/nix/store/%032d-user-%d.drv", i+10, i),
				InputDrvs: map[string][]string{splitPath: {"out"}},
				Env:       map[string]string{"name": fmt.Sprintf("user-%d", i)},
			})
		}
		if f, ok := hasRule(AuditPlan(makeGraph(drvs...), DefaultPlanAuditOptions()), "BLD002"); ok {
			t.Errorf("false positive BLD002 on multi-output drv: %+v", f)
		}
	})

	// BLD003: heavy build with default substitutes & trivial glue with preferLocalBuild=1 must NOT trigger.
	t.Run("BLD003_proper_flags_no_fp", func(t *testing.T) {
		heavy := &Derivation{
			Path: "/nix/store/11111111111111111111111111111111-heavy-1.0.drv",
			Env: map[string]string{
				"name":              "heavy-1.0",
				"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-3.30.0 /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-ninja-1.12.1",
				"allowSubstitutes":  "1",
			},
		}
		trivial := &Derivation{
			Path: "/nix/store/22222222222222222222222222222222-tiny.txt.drv",
			Env: map[string]string{
				"name":             "tiny.txt",
				"text":             "hello",
				"passAsFile":       "text",
				"preferLocalBuild": "1",
				"allowSubstitutes": "",
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(heavy, trivial), DefaultPlanAuditOptions()), "BLD003"); ok {
			t.Errorf("false positive BLD003: %+v", f)
		}
	})

	// BLD004: env < 64 KiB & propagatedBuildInputs guarded by disallowedReferences must NOT trigger.
	t.Run("BLD004_guarded_and_small_env_no_fp", func(t *testing.T) {
		drv := &Derivation{
			Path: "/nix/store/11111111111111111111111111111111-guarded-1.0.drv",
			Env: map[string]string{
				"name":                  "guarded-1.0",
				"propagatedBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-gcc-14.2.0",
				"disallowedReferences":  "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-gcc-14.2.0",
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(drv), DefaultPlanAuditOptions()), "BLD004"); ok {
			t.Errorf("false positive BLD004 when disallowedReferences set: %+v", f)
		}
	})

	// BLD005: explicit enableParallelBuilding = "" (false), structuredAttrs false, dontBuild = "1",
	// and manual -j flag MUST NOT trigger BLD005.
	t.Run("BLD005_explicit_false_and_dontBuild_no_fp", func(t *testing.T) {
		cases := []*Derivation{
			{
				Path: "/nix/store/11111111111111111111111111111111-explicit-false-1.0.drv",
				Env: map[string]string{
					"name":                   "explicit-false-1.0",
					"nativeBuildInputs":      "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-3.30.0 /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-ninja-1.12.1",
					"enableParallelBuilding": "",
				},
			},
			{
				Path: "/nix/store/22222222222222222222222222222222-struct-false-1.0.drv",
				Env: map[string]string{
					"name":   "struct-false-1.0",
					"__json": `{"nativeBuildInputs":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-3.30.0"],"enableParallelBuilding":false}`,
				},
			},
			{
				Path: "/nix/store/33333333333333333333333333333333-dontbuild-1.0.drv",
				Env: map[string]string{
					"name":              "dontbuild-1.0",
					"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-gnumake-4.4.1",
					"dontBuild":         "1",
				},
			},
			{
				Path: "/nix/store/44444444444444444444444444444444-manual-j-1.0.drv",
				Env: map[string]string{
					"name":       "manual-j-1.0",
					"buildPhase": "make -j$NIX_BUILD_CORES all",
				},
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(cases...), DefaultPlanAuditOptions()), "BLD005"); ok {
			t.Errorf("false positive BLD005: %+v", f)
		}
	})

	// BLD006: stdenv-linux-no-cc, dontBuild unset, or compiler usage in installPhase MUST NOT trigger BLD006.
	t.Run("BLD006_stdenv_nocc_and_compiler_usage_no_fp", func(t *testing.T) {
		cases := []*Derivation{
			{
				Path: "/nix/store/11111111111111111111111111111111-nocc-1.0.drv",
				Env: map[string]string{
					"name":      "nocc-1.0",
					"stdenv":    "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-stdenv-linux-no-cc",
					"dontBuild": "1",
				},
			},
			{
				Path: "/nix/store/22222222222222222222222222222222-uses-cc-1.0.drv",
				Env: map[string]string{
					"name":         "uses-cc-1.0",
					"stdenv":       "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-stdenv-linux",
					"dontBuild":    "1",
					"installPhase": "$CC main.c -o $out/bin/app",
				},
			},
			{
				Path: "/nix/store/33333333333333333333333333333333-builds-1.0.drv",
				Env: map[string]string{
					"name":   "builds-1.0",
					"stdenv": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-stdenv-linux",
				},
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(cases...), DefaultPlanAuditOptions()), "BLD006"); ok {
			t.Errorf("false positive BLD006: %+v", f)
		}
	})

	// BLD007: dontConfigure=1 + dontBuild=1 OR derivation with buildPhase MUST NOT trigger BLD007.
	t.Run("BLD007_configured_phases_no_fp", func(t *testing.T) {
		cases := []*Derivation{
			{
				Path: "/nix/store/11111111111111111111111111111111-skip-both-1.0.drv",
				Env: map[string]string{
					"name":          "skip-both-1.0",
					"stdenv":        "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-stdenv-linux-no-cc",
					"dontConfigure": "1",
					"dontBuild":     "1",
					"installPhase":  "cp app $out/bin/",
				},
			},
			{
				Path: "/nix/store/22222222222222222222222222222222-has-build-1.0.drv",
				Env: map[string]string{
					"name":         "has-build-1.0",
					"stdenv":       "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-stdenv-linux",
					"buildPhase":   "echo building",
					"installPhase": "cp app $out/bin/",
				},
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(cases...), DefaultPlanAuditOptions()), "BLD007"); ok {
			t.Errorf("false positive BLD007: %+v", f)
		}
	})

	// BLD008: explicit enableParallelChecking = "" (false), structuredAttrs false, doCheck unset, or manual -j MUST NOT trigger BLD008.
	t.Run("BLD008_explicit_false_and_manual_parallel_no_fp", func(t *testing.T) {
		cases := []*Derivation{
			{
				Path: "/nix/store/11111111111111111111111111111111-check-false-1.0.drv",
				Env: map[string]string{
					"name":                   "check-false-1.0",
					"nativeBuildInputs":      "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-3.30.0",
					"doCheck":                "1",
					"enableParallelChecking": "",
				},
			},
			{
				Path: "/nix/store/22222222222222222222222222222222-check-struct-false-1.0.drv",
				Env: map[string]string{
					"name":   "check-struct-false-1.0",
					"__json": `{"nativeBuildInputs":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-3.30.0"],"doCheck":true,"enableParallelChecking":false}`,
				},
			},
			{
				Path: "/nix/store/33333333333333333333333333333333-check-pytest-n-auto-1.0.drv",
				Env: map[string]string{
					"name":       "check-pytest-n-auto-1.0",
					"doCheck":    "1",
					"checkPhase": "pytest -n auto",
				},
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(cases...), DefaultPlanAuditOptions()), "BLD008"); ok {
			t.Errorf("false positive BLD008: %+v", f)
		}
	})

	// BLD009: minimal tools in nativeBuildInputs and libraries in buildInputs MUST NOT trigger BLD009.
	t.Run("BLD009_clean_inputs_no_fp", func(t *testing.T) {
		drv := &Derivation{
			Path: "/nix/store/11111111111111111111111111111111-clean-inputs-1.0.drv",
			Env: map[string]string{
				"name":              "clean-inputs-1.0",
				"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-3.30.0 /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-ninja-1.12.1 /nix/store/cccccccccccccccccccccccccccccccc-python3-minimal-3.12.0",
				"buildInputs":       "/nix/store/dddddddddddddddddddddddddddddddd-openssl-3.3.0 /nix/store/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee-zlib-1.3.1",
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(drv), DefaultPlanAuditOptions()), "BLD009"); ok {
			t.Errorf("false positive BLD009: %+v", f)
		}
	})

	// BLD010: decompression (gzip -d / xz -d), parallel compression (pigz/zstd/xz -T0), and comments MUST NOT trigger BLD010.
	t.Run("BLD010_decompress_parallel_and_comments_no_fp", func(t *testing.T) {
		drv := &Derivation{
			Path: "/nix/store/11111111111111111111111111111111-comp-ok-1.0.drv",
			Env: map[string]string{
				"name":         "comp-ok-1.0",
				"unpackPhase":  "# gzip not really run\ngzip -d archive.tar.gz\nxz --decompress data.xz\n",
				"installPhase": "tar -I pigz -cf $out/a.tar.gz src/\nxz -T0 $out/data.bin\nzstd -T0 $out/other.bin\n",
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(drv), DefaultPlanAuditOptions()), "BLD010"); ok {
			t.Errorf("false positive BLD010: %+v", f)
		}
	})

	// BLD011: cmake + ninja (in nativeBuildInputs, InputDrvs, or -GNinja), or cmake itself MUST NOT trigger BLD011.
	t.Run("BLD011_cmake_with_ninja_no_fp", func(t *testing.T) {
		cases := []*Derivation{
			{
				Path: "/nix/store/11111111111111111111111111111111-cmake-ninja-1.0.drv",
				Env: map[string]string{
					"name":              "cmake-ninja-1.0",
					"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-3.30.0 /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-ninja-1.12.1",
				},
			},
			{
				Path: "/nix/store/22222222222222222222222222222222-cmake-in-inputdrvs-1.0.drv",
				InputDrvs: map[string][]string{
					"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-ninja-1.12.1.drv": {"out"},
				},
				Env: map[string]string{
					"name":              "cmake-in-inputdrvs-1.0",
					"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-3.30.0",
				},
			},
			{
				Path: "/nix/store/33333333333333333333333333333333-cmake-3.30.0.drv",
				Env: map[string]string{
					"name":              "cmake-3.30.0",
					"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cmake-minimal-3.30.0",
				},
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(cases...), DefaultPlanAuditOptions()), "BLD011"); ok {
			t.Errorf("false positive BLD011: %+v", f)
		}
	})

	// BLD012: Go module with subPackages + CGO_ENABLED=0 MUST NOT trigger BLD012.
	t.Run("BLD012_clean_go_module_no_fp", func(t *testing.T) {
		drv := &Derivation{
			Path: "/nix/store/11111111111111111111111111111111-mygo-1.0.drv",
			Env: map[string]string{
				"name":        "mygo-1.0",
				"vendorHash":  "sha256-aaaa",
				"subPackages": "cmd/mygo",
				"CGO_ENABLED": "0",
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(drv), DefaultPlanAuditOptions()), "BLD012"); ok {
			t.Errorf("false positive BLD012: %+v", f)
		}
	})

	// BLD013: Rust package with cargoDeps and thin LTO + no release debuginfo MUST NOT trigger BLD013.
	t.Run("BLD013_clean_rust_pkg_no_fp", func(t *testing.T) {
		drv := &Derivation{
			Path: "/nix/store/11111111111111111111111111111111-myrust-1.0.drv",
			Env: map[string]string{
				"name":                        "myrust-1.0",
				"cargoDeps":                   "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-myrust-vendor",
				"CARGO_PROFILE_RELEASE_LTO":   "thin",
				"CARGO_PROFILE_RELEASE_DEBUG": "false",
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(drv), DefaultPlanAuditOptions()), "BLD013"); ok {
			t.Errorf("false positive BLD013: %+v", f)
		}
	})

	// BLD014: 2 toolchains OR aggregate devshell with 4 toolchains MUST NOT trigger BLD014.
	t.Run("BLD014_two_toolchains_and_devshell_no_fp", func(t *testing.T) {
		twoTC := &Derivation{
			Path: "/nix/store/11111111111111111111111111111111-two-tc-1.0.drv",
			Env: map[string]string{
				"name":              "two-tc-1.0",
				"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nodejs-22.0.0 /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-python3-3.12.0",
			},
		}
		devShell := &Derivation{
			Path: "/nix/store/22222222222222222222222222222222-nix-shell-env.drv",
			Env: map[string]string{
				"name": "nix-shell-env",
				"nativeBuildInputs": "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nodejs-22.0.0 " +
					"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-python3-3.12.0 " +
					"/nix/store/cccccccccccccccccccccccccccccccc-go-1.23.0 " +
					"/nix/store/dddddddddddddddddddddddddddddddd-rustc-1.82.0",
			},
		}
		if f, ok := hasRule(AuditPlan(makeGraph(twoTC, devShell), DefaultPlanAuditOptions()), "BLD014"); ok {
			t.Errorf("false positive BLD014: %+v", f)
		}
	})
}
