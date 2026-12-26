package closure

import (
	"fmt"
	"strings"
	"testing"
)

// Regression tests for false positives surfaced by auditing the nixfiles fleet.

func fleetStore(name string) string {
	return "/nix/store/" + strings.Repeat("f", 32) + "-" + name
}

// fanIn returns a graph where `target` has n distinct dependents (impact = n).
func fanIn(target *Derivation, n int) *DrvGraph {
	drvs := []*Derivation{target}
	for i := 0; i < n; i++ {
		drvs = append(drvs, &Derivation{
			Path:      fmt.Sprintf("/nix/store/%032d-consumer%02d.drv", i, i),
			Env:       map[string]string{"name": fmt.Sprintf("consumer%02d", i), "builder": "builtin:buildenv"},
			Builder:   "builtin:buildenv",
			InputDrvs: map[string][]string{target.Path: {"out"}},
		})
	}
	return makeGraph(drvs...)
}

func ruleCount(rep *PlanAuditReport, ruleID, drvName string) int {
	n := 0
	for _, f := range rep.Findings {
		if f.RuleID == ruleID && (drvName == "" || f.DrvName == drvName) {
			n++
		}
	}
	return n
}

func allFindingsOpts() PlanAuditOptions {
	return PlanAuditOptions{TopN: 1000, IncludeInfo: true, NoTruncate: true}
}

// 1. buildRustPackage with cargoDeps: cmake only serves build.rs, cargo hooks are already parallel.
func TestRustCargoDepsSkipsParallelAndNinjaRules(t *testing.T) {
	rustEnv := func(extra map[string]string) map[string]string {
		env := map[string]string{
			"name":              "codex-0.171.0",
			"pname":             "codex",
			"version":           "0.171.0",
			"stdenv":            fleetStore("stdenv-linux"),
			"nativeBuildInputs": fleetStore("cmake-4.5.0") + " " + fleetStore("cargo-1.90.0") + " " + fleetStore("rustc-1.90.0"),
			"configurePhase":    "runHook preConfigure\nrunHook postConfigure\n",
			"doCheck":           "1",
		}
		for k, v := range extra {
			env[k] = v
		}
		return env
	}

	for _, key := range []string{"cargoDeps", "cargoVendorDir"} {
		t.Run(key, func(t *testing.T) {
			d := &Derivation{Path: fleetStore("codex-0.171.0.drv"), Env: rustEnv(map[string]string{key: fleetStore("codex-0.171.0-vendor")})}
			rep := AuditPlan(makeGraph(d), allFindingsOpts())
			for _, rule := range []string{"BLD005", "BLD008", "BLD011"} {
				if f, ok := hasRule(rep, rule); ok {
					t.Errorf("%s must not fire on buildRustPackage with %s: %s", rule, key, f.Message)
				}
			}
		})
	}

	// Explicit cmake invocation in a phase still warrants ninja even with cargoDeps.
	d := &Derivation{Path: fleetStore("mixed-1.0.drv"), Env: rustEnv(map[string]string{
		"name":           "mixed-1.0",
		"cargoDeps":      fleetStore("mixed-1.0-vendor"),
		"configurePhase": "cmake -S native -B build",
	})}
	if _, ok := hasRule(AuditPlan(makeGraph(d), allFindingsOpts()), "BLD011"); !ok {
		t.Errorf("BLD011 must still fire when a phase explicitly runs cmake despite cargoDeps")
	}

	// Without cargoDeps, a plain cmake build keeps BLD005/BLD011.
	plain := &Derivation{Path: fleetStore("cpp-1.0.drv"), Env: map[string]string{
		"name":              "cpp-1.0",
		"stdenv":            fleetStore("stdenv-linux"),
		"nativeBuildInputs": fleetStore("cmake-4.5.0"),
		"doCheck":           "1",
	}}
	rep := AuditPlan(makeGraph(plain), allFindingsOpts())
	for _, rule := range []string{"BLD005", "BLD008", "BLD011"} {
		if _, ok := hasRule(rep, rule); !ok {
			t.Errorf("%s must still fire on plain cmake derivation", rule)
		}
	}
}

// 2. writeShellApplication runs ShellCheck: not trivial glue under BLD003.
func TestWriteShellApplicationNotTrivialGlue(t *testing.T) {
	text := "#!/bin/bash\nset -o errexit\necho hi\n"
	base := func(name string, extra map[string]string, inputs map[string][]string) *Derivation {
		env := map[string]string{
			"name":         name,
			"text":         text,
			"destination":  "/bin/" + name,
			"executable":   "1",
			"buildCommand": "target=$out$destination\nmkdir -p \"$(dirname \"$target\")\"\nmv \"$textPath\" \"$target\"\neval \"$checkPhase\"\n",
			"passAsFile":   "text",
			"stdenv":       fleetStore("stdenv-linux-no-cc"),
		}
		for k, v := range extra {
			env[k] = v
		}
		return &Derivation{Path: fleetStore(name + ".drv"), Env: env, InputDrvs: inputs}
	}

	withCheck := base("setup-orca-snapmaker", map[string]string{
		"checkPhase": "runHook preCheck\n" + fleetStore("bash-5.3p20") + "/bin/bash -n -O extglob \"$target\"\n" +
			fleetStore("ShellCheck-0.11.0") + "/bin/shellcheck  \"$target\"\nrunHook postCheck\n",
	}, nil)
	if f, ok := hasRule(AuditPlan(makeGraph(withCheck), allFindingsOpts()), "BLD003"); ok {
		t.Errorf("BLD003 must not flag writeShellApplication running shellcheck: %s", f.Message)
	}

	// ShellCheck only visible as an input derivation (e.g. checkPhase via structured attrs elsewhere).
	viaInput := base("nixarchy-apply", nil, map[string][]string{fleetStore("ShellCheck-0.11.0.drv"): {"out"}})
	if f, ok := hasRule(AuditPlan(makeGraph(viaInput), allFindingsOpts()), "BLD003"); ok {
		t.Errorf("BLD003 must not flag a derivation with a ShellCheck input: %s", f.Message)
	}

	// Plain writeText-style glue still gets BLD003.
	plain := base("motd.txt", nil, nil)
	if _, ok := hasRule(AuditPlan(makeGraph(plain), allFindingsOpts()), "BLD003"); !ok {
		t.Errorf("BLD003 must still flag a plain writeText glue derivation")
	}
	// A script that merely mentions "shellcheckrc" in its text is not linted.
	mention := base("dotfiles.sh", map[string]string{"text": "cp .shellcheckrc $HOME\n"}, nil)
	if _, ok := hasRule(AuditPlan(makeGraph(mention), allFindingsOpts()), "BLD003"); !ok {
		t.Errorf("BLD003 must still flag glue whose text merely mentions shellcheck files")
	}
}

// 3. dontBuild / stdenvNoCC wrappers have no dev/doc/man outputs to split.
func TestBLD002SkipsDontBuildAndNoCC(t *testing.T) {
	herdr := &Derivation{Path: fleetStore("herdr-theme-refresh-0.9.5.drv"), Env: map[string]string{
		"name":              "herdr-theme-refresh-0.9.5",
		"pname":             "herdr-theme-refresh",
		"version":           "0.9.5",
		"stdenv":            fleetStore("stdenv-linux-no-cc"),
		"dontBuild":         "1",
		"dontConfigure":     "1",
		"dontUnpack":        "1",
		"nativeBuildInputs": fleetStore("python3-3.14.10"),
		"installPhase":      "install -m755 $src $out/libexec/herdr-original",
	}}
	if f, ok := hasRule(AuditPlan(fanIn(herdr, 25), allFindingsOpts()), "BLD002"); ok {
		t.Errorf("BLD002 must not flag prebuilt stdenvNoCC/dontBuild wrapper: %s", f.Message)
	}

	// dontBuild alone (full stdenv) is also skipped.
	dontBuild := &Derivation{Path: fleetStore("prebuilt-1.0.drv"), Env: map[string]string{
		"name": "prebuilt-1.0", "stdenv": fleetStore("stdenv-linux"), "dontBuild": "1", "installPhase": "cp -r . $out",
	}}
	if _, ok := hasRule(AuditPlan(fanIn(dontBuild, 25), allFindingsOpts()), "BLD002"); ok {
		t.Errorf("BLD002 must not flag dontBuild = true derivation")
	}

	// stdenvNoCC alone (no dontBuild) is also skipped.
	nocc := &Derivation{Path: fleetStore("fonts-1.0.drv"), Env: map[string]string{
		"name": "fonts-1.0", "stdenv": fleetStore("stdenv-darwin-nocc"), "installPhase": "cp -r . $out",
	}}
	if _, ok := hasRule(AuditPlan(fanIn(nocc, 25), allFindingsOpts()), "BLD002"); ok {
		t.Errorf("BLD002 must not flag stdenvNoCC derivation")
	}

	// A compiled full-stdenv library with high fan-in still gets BLD002.
	lib := &Derivation{Path: fleetStore("libfoo-1.0.drv"), Env: map[string]string{
		"name": "libfoo-1.0", "stdenv": fleetStore("stdenv-linux"), "nativeBuildInputs": fleetStore("cmake-4.5.0"),
	}}
	if _, ok := hasRule(AuditPlan(fanIn(lib, 25), allFindingsOpts()), "BLD002"); !ok {
		t.Errorf("BLD002 must still flag a compiled high-fan-in single-output library")
	}
}
