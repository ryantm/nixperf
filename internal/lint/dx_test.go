package lint

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ryantm/nixperf/internal/config"
	"github.com/ryantm/nixperf/internal/profile"
)

func TestPresets(t *testing.T) {
	names := PresetNames()
	wantNames := []string{"strict", "recommended", "minimal", "iets", "nixos"}
	if !reflect.DeepEqual(names, wantNames) {
		t.Fatalf("PresetNames() = %v, want %v", names, wantNames)
	}

	cat := Catalog()
	if len(cat) != 242 {
		t.Logf("note: catalog has %d rules", len(cat))
	}

	// 1. strict & "" enable all rules
	for _, p := range []string{"", "strict", "STRICT"} {
		var opts Options
		if err := ApplyPreset(p, &opts); err != nil {
			t.Fatalf("ApplyPreset(%q) error: %v", p, err)
		}
		enabled := countEnabledRules(opts)
		if enabled != len(cat) {
			t.Errorf("preset %q enabled %d rules, want all %d", p, enabled, len(cat))
		}
	}

	// 2. minimal (~25 high-signal rules, all SeverityError + IFD + unfiltered ./. + PERF078)
	var minOpts Options
	if err := ApplyPreset("minimal", &minOpts); err != nil {
		t.Fatalf("ApplyPreset(minimal) error: %v", err)
	}
	minCount := countEnabledRules(minOpts)
	if minCount < 20 || minCount > 35 {
		t.Errorf("minimal preset enabled %d rules, want ~25", minCount)
	}
	for _, r := range cat {
		if r.Severity == SeverityError && !minOpts.ruleEnabled(r.ID, r.Severity) {
			t.Errorf("minimal preset missing SeverityError rule %s", r.ID)
		}
	}
	for _, mustHave := range []string{"PERF001", "PERF002", "PERF016", "PERF017", "PERF078", "PERF236", "PERF240"} {
		r, _ := LookupRule(mustHave)
		if !minOpts.ruleEnabled(r.ID, r.Severity) {
			t.Errorf("minimal preset missing %s", mustHave)
		}
	}
	if r, _ := LookupRule("PERF019"); minOpts.ruleEnabled(r.ID, r.Severity) {
		t.Errorf("minimal preset should not include info nit PERF019")
	}

	// 3. recommended (all Error + all Warning + key high-ROI Info auto-fixers, silences low-signal Info)
	var recOpts Options
	if err := ApplyPreset("recommended", &recOpts); err != nil {
		t.Fatalf("ApplyPreset(recommended) error: %v", err)
	}
	for _, r := range cat {
		if (r.Severity == SeverityError || r.Severity == SeverityWarning) && !recOpts.ruleEnabled(r.ID, r.Severity) {
			t.Errorf("recommended preset missing %s (%s)", r.ID, r.Severity)
		}
	}
	if r, _ := LookupRule("PERF040"); !recOpts.ruleEnabled(r.ID, r.Severity) {
		t.Errorf("recommended preset should include high-ROI Info auto-fixer PERF040")
	}
	if r, _ := LookupRule("PERF019"); recOpts.ruleEnabled(r.ID, r.Severity) {
		t.Errorf("recommended preset should silence low-signal Info nit PERF019")
	}
	if recCount := countEnabledRules(recOpts); recCount >= len(cat) {
		t.Errorf("recommended preset enabled %d rules, expected fewer than strict %d", recCount, len(cat))
	}

	// 4. iets (all except PERF235 nix-boehm-gc and PERF111 legacy-nix-only; notes iets-amplified)
	var ietsOpts Options
	if err := ApplyPreset("iets", &ietsOpts); err != nil {
		t.Fatalf("ApplyPreset(iets) error: %v", err)
	}
	for _, disabledID := range []string{"PERF235", "PERF111"} {
		r, _ := LookupRule(disabledID)
		if ietsOpts.ruleEnabled(r.ID, r.Severity) {
			t.Errorf("iets preset should disable %s (%s)", disabledID, r.EvaluatorImpact)
		}
	}
	if r, _ := LookupRule("PERF001"); !ietsOpts.ruleEnabled(r.ID, r.Severity) {
		t.Errorf("iets preset should keep PERF001 enabled")
	}
	if !IsIetsAmplified("PERF001") {
		t.Errorf("expected PERF001 to be iets-amplified")
	}
	info, ok := DescribePreset("iets")
	if !ok || !strings.Contains(info.Description, "iets-amplified") {
		t.Errorf("DescribePreset(iets) = %+v, ok=%v (expected iets-amplified note)", info, ok)
	}
	annotated := AnnotateIetsPriority([]Diagnostic{
		{RuleID: "PERF001", Message: "quadratic concat"},
		{RuleID: "PERF016", Message: "unfiltered root"},
	})
	if !strings.HasPrefix(annotated[0].Message, "[iets-amplified] ") {
		t.Errorf("expected [iets-amplified] prefix on PERF001, got %q", annotated[0].Message)
	}
	if strings.HasPrefix(annotated[1].Message, "[iets-amplified]") {
		t.Errorf("unexpected [iets-amplified] prefix on PERF016: %q", annotated[1].Message)
	}

	// 5. nixos (NixOS module system, flake/import/data graphs, store I/O, lazy-spine leaks)
	var nixosOpts Options
	if err := ApplyPreset("nixos", &nixosOpts); err != nil {
		t.Fatalf("ApplyPreset(nixos) error: %v", err)
	}
	for _, mustHave := range []string{
		"PERF014", "PERF029", "PERF030", "PERF036",
		"PERF078", "PERF079", "PERF230", "PERF236",
		"PERF240", "PERF241", "PERF242",
	} {
		r, ok := LookupRule(mustHave)
		if !ok {
			t.Fatalf("rule %s missing from catalog", mustHave)
		}
		if !nixosOpts.ruleEnabled(r.ID, r.Severity) {
			t.Errorf("nixos preset missing %s (%s)", r.ID, r.Name)
		}
	}

	// Unknown preset returns error.
	if err := ApplyPreset("nonexistent", &Options{}); err == nil {
		t.Errorf("expected error for unknown preset")
	}
}

func countEnabledRules(opts Options) int {
	n := 0
	for _, r := range Catalog() {
		if opts.ruleEnabled(r.ID, r.Severity) {
			n++
		}
	}
	return n
}

func TestApplyPathOverrides(t *testing.T) {
	cfg, err := config.Parse([]byte(`
[[overrides]]
paths = ["tests/**", "*.test.nix"]
disable = ["PERF016", "unnecessary-rec"]
min_severity = "warning"

[[overrides]]
paths = ["tests/strict/**"]
enable = ["PERF016"]
min_severity = "info"
`))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	ovs, err := PathOverridesFromConfig(cfg)
	if err != nil {
		t.Fatalf("PathOverridesFromConfig: %v", err)
	}

	diags := []Diagnostic{
		{File: "src/app.nix", RuleID: "PERF016", Severity: SeverityWarning},
		{File: "tests/unit.nix", RuleID: "PERF016", Severity: SeverityWarning},        // disabled by ov0
		{File: "tests/unit.nix", RuleID: "PERF019", Severity: SeverityInfo},           // disabled by slug & min_severity
		{File: "tests/unit.nix", RuleID: "PERF001", Severity: SeverityError},          // kept
		{File: "pkgs/foo.test.nix", RuleID: "PERF040", Severity: SeverityInfo},        // dropped by min_severity=warning
		{File: "tests/strict/a.nix", RuleID: "PERF016", Severity: SeverityWarning},    // re-enabled by ov1
		{File: "tests/strict/a.nix", RuleID: "PERF040", Severity: SeverityInfo},       // kept by ov1 min_severity=info
	}

	got := ApplyPathOverrides(diags, ovs)
	if len(got) != 4 {
		t.Fatalf("ApplyPathOverrides returned %d diags, want 4: %+v", len(got), got)
	}
	wantPairs := [][2]string{
		{"src/app.nix", "PERF016"},
		{"tests/unit.nix", "PERF001"},
		{"tests/strict/a.nix", "PERF016"},
		{"tests/strict/a.nix", "PERF040"},
	}
	for i, w := range wantPairs {
		if got[i].File != w[0] || got[i].RuleID != w[1] {
			t.Errorf("got[%d] = (%s, %s), want (%s, %s)", i, got[i].File, got[i].RuleID, w[0], w[1])
		}
	}
}

func TestParseUnifiedDiffChangedLines(t *testing.T) {
	diff := `diff --git a/pkgs/a.nix b/pkgs/a.nix
index 1111111..2222222 100644
--- a/pkgs/a.nix
+++ b/pkgs/a.nix
@@ -5,0 +6,3 @@ let
+  x = 1;
+  y = 2;
+  z = 3;
@@ -20,2 +23,0 @@ in
-  old1 = 1;
-  old2 = 2;
@@ -30 +31 @@ in
-  a = 1;
+  a = 2;
diff --git a/deleted.nix b/deleted.nix
deleted file mode 100644
--- a/deleted.nix
+++ /dev/null
@@ -1,5 +0,0 @@
-{}
diff --git a/dir/new file.nix b/dir/new file.nix
new file mode 100644
--- /dev/null
+++ "b/dir/new file.nix"
@@ -0,0 +1,4 @@
+{
+  a = 1;
+  b = 2;
+}
`
	got := ParseUnifiedDiffChangedLines(diff)
	wantA := []LineRange{{Start: 6, End: 8}, {Start: 31, End: 31}}
	if !reflect.DeepEqual(got["pkgs/a.nix"], wantA) {
		t.Errorf("pkgs/a.nix ranges = %+v, want %+v", got["pkgs/a.nix"], wantA)
	}
	if _, exists := got["deleted.nix"]; exists {
		t.Errorf("deleted.nix should not appear in changed map")
	}
	wantNew := []LineRange{{Start: 1, End: 4}}
	if !reflect.DeepEqual(got["dir/new file.nix"], wantNew) {
		t.Errorf("dir/new file.nix ranges = %+v, want %+v", got["dir/new file.nix"], wantNew)
	}
}

func TestFilterByGitDiffTempRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available on PATH")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	run("init")

	// Commit 1: base.nix with an existing PERF001 on line 3.
	basePath := filepath.Join(repo, "base.nix")
	baseV1 := "{\n  a = 1;\n  old = builtins.foldl' (acc: x: acc ++ [ x ]) [] xs;\n  b = 2;\n  c = 3;\n}\n"
	if err := os.WriteFile(basePath, []byte(baseV1), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "base.nix")
	run("commit", "-m", "initial")

	// Modify base.nix on line 5 (working tree change), keep line 3 untouched!
	baseV2 := "{\n  a = 1;\n  old = builtins.foldl' (acc: x: acc ++ [ x ]) [] xs;\n  b = 2;\n  added = builtins.foldl' (acc: x: acc + x) \"\" ys;\n}\n"
	if err := os.WriteFile(basePath, []byte(baseV2), 0o644); err != nil {
		t.Fatal(err)
	}
	// Also create an untracked new .nix file.
	untrackedPath := filepath.Join(repo, "sub", "new.nix")
	if err := os.MkdirAll(filepath.Dir(untrackedPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(untrackedPath, []byte("rec { x = 1; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	diags := []Diagnostic{
		{File: basePath, RuleID: "PERF001", Line: 3, EndLine: 3},         // untouched old line -> dropped
		{File: basePath, RuleID: "PERF003", Line: 5, EndLine: 5},         // modified line -> kept
		{File: "sub/new.nix", RuleID: "PERF019", Line: 1, EndLine: 1},    // untracked new .nix -> kept
		{File: "unrelated.nix", RuleID: "PERF002", Line: 10, EndLine: 10}, // not in diff -> dropped
	}

	// Working-tree mode (baseRev == "")
	filtered, err := FilterByGitDiff(repo, "", diags)
	if err != nil {
		t.Fatalf("FilterByGitDiff(HEAD) failed: %v", err)
	}
	if len(filtered) != 2 {
		t.Fatalf("got %d filtered diags, want 2: %+v", len(filtered), filtered)
	}
	if filtered[0].RuleID != "PERF003" || filtered[1].RuleID != "PERF019" {
		t.Errorf("unexpected filtered diags: %+v", filtered)
	}

	// Commit base.nix change, then test explicit baseRev = "HEAD~1"
	run("add", "base.nix")
	run("commit", "-m", "second")

	filteredRev, err := FilterByGitDiff(repo, "HEAD~1", diags)
	if err != nil {
		t.Fatalf("FilterByGitDiff(HEAD~1) failed: %v", err)
	}
	if len(filteredRev) != 1 || filteredRev[0].RuleID != "PERF003" {
		t.Errorf("FilterByGitDiff(HEAD~1) = %+v, want only PERF003", filteredRev)
	}
}

func TestApplyProfileHeat(t *testing.T) {
	workDir := t.TempDir()
	hotFile := filepath.Join(workDir, "hot.nix")
	warmFile := filepath.Join(workDir, "warm.nix")
	coldFile := filepath.Join(workDir, "cold.nix")

	prof := &profile.ProfileResult{
		WorkDir: workDir,
		Flamegraph: &profile.FlamegraphSummary{
			TotalSamples: 1000,
			UserHotspots: []profile.HotspotEntry{
				{
					File:        hotFile,
					NormFile:    "hot.nix",
					Line:        12,
					BoundaryPct: 14.5,
					InclPct:     14.5,
					SelfPct:     3.2,
				},
			},
			TopInclusive: []profile.HotspotEntry{
				{
					File:     warmFile,
					NormFile: "warm.nix",
					Line:     5,
					InclPct:  1.1, // < 2% threshold, so not promoted, but file is warm!
				},
			},
			TopSelf: []profile.HotspotEntry{
				{
					File:     hotFile,
					NormFile: "hot.nix",
					Line:     20,
					SelfPct:  2.0, // exact 2.0% threshold -> promoted!
				},
			},
		},
	}

	input := []Diagnostic{
		// Hot line (14.5%) warning -> promoted to Error + [HOT 14.5%]
		{File: "hot.nix", RuleID: "PERF005", Severity: SeverityWarning, Line: 12, EndLine: 12, Message: "elem in loop"},
		// Hot line (2.0%) info -> promoted to Error + [HOT 2.0%]
		{File: hotFile, RuleID: "PERF019", Severity: SeverityInfo, Line: 19, EndLine: 21, Message: "unnecessary rec"},
		// Warm file (1.1% heat, below 2%) info -> NOT promoted, NOT suppressed even when suppressColdInfo=true
		{File: "warm.nix", RuleID: "PERF019", Severity: SeverityInfo, Line: 5, EndLine: 5, Message: "warm info"},
		// Cold file (0% heat) info -> suppressed when suppressColdInfo=true, kept when false
		{File: coldFile, RuleID: "PERF019", Severity: SeverityInfo, Line: 8, EndLine: 8, Message: "cold info"},
		// Cold file warning -> always kept (only SeverityInfo suppressed)
		{File: coldFile, RuleID: "PERF016", Severity: SeverityWarning, Line: 9, EndLine: 9, Message: "cold warning"},
	}

	// With suppressColdInfo = true
	gotSuppress := ApplyProfileHeat(input, prof, true)
	if len(gotSuppress) != 4 {
		t.Fatalf("suppressColdInfo=true returned %d diags, want 4: %+v", len(gotSuppress), gotSuppress)
	}
	if gotSuppress[0].Severity != SeverityError || !strings.HasPrefix(gotSuppress[0].Message, "[HOT 14.5%] ") {
		t.Errorf("gotSuppress[0] = sev=%v msg=%q", gotSuppress[0].Severity, gotSuppress[0].Message)
	}
	if gotSuppress[1].Severity != SeverityError || !strings.HasPrefix(gotSuppress[1].Message, "[HOT 2.0%] ") {
		t.Errorf("gotSuppress[1] = sev=%v msg=%q", gotSuppress[1].Severity, gotSuppress[1].Message)
	}
	if gotSuppress[2].Severity != SeverityInfo || gotSuppress[2].Message != "warm info" {
		t.Errorf("gotSuppress[2] = sev=%v msg=%q", gotSuppress[2].Severity, gotSuppress[2].Message)
	}
	if gotSuppress[3].Severity != SeverityWarning || gotSuppress[3].Message != "cold warning" {
		t.Errorf("gotSuppress[3] = sev=%v msg=%q", gotSuppress[3].Severity, gotSuppress[3].Message)
	}

	// With suppressColdInfo = false -> cold info kept
	gotKeep := ApplyProfileHeat(input, prof, false)
	if len(gotKeep) != 5 {
		t.Fatalf("suppressColdInfo=false returned %d diags, want 5", len(gotKeep))
	}

	// Nil profile -> safe no-op copy
	gotNil := ApplyProfileHeat(input, nil, true)
	if len(gotNil) != len(input) || gotNil[0].Severity != SeverityWarning {
		t.Errorf("nil profile should return unchanged copy")
	}
	// Verify input slice wasn't mutated in place
	if input[0].Severity != SeverityWarning || strings.HasPrefix(input[0].Message, "[HOT") {
		t.Errorf("ApplyProfileHeat mutated caller input slice")
	}
}

func TestFormatRichColorAndNoColor(t *testing.T) {
	dir := t.TempDir()
	srcFile := filepath.Join(dir, "sample.nix")
	src := strings.Join([]string{
		"let",
		"  xs = [ 1 2 3 ];",
		"  res = builtins.foldl' (acc: x: acc ++ [ x ]) [] xs;",
		"in",
		"res",
		"",
	}, "\n")
	if err := os.WriteFile(srcFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	res := &RunResult{
		FilesScanned: 1,
		BytesScanned: int64(len(src)),
		Duration:     2 * time.Millisecond,
		Diagnostics: []Diagnostic{
			{
				File:       srcFile,
				RuleID:     "PERF001",
				RuleName:   "quadratic-list-concat",
				Severity:   SeverityError,
				Line:       3,
				Col:        9,
				EndLine:    3,
				EndCol:     52,
				Message:    "Quadratic list concatenation inside fold",
				Suggestion: "Replace with builtins.map or builtins.concatMap",
				Fix: &Fix{
					Title: "Replace foldl' ++ with builtins.map",
					Safe:  true,
					Edits: []TextEdit{{Start: 0, End: 10, Replacement: "builtins.map (x: x) xs"}},
				},
			},
			{
				File:       "<stdin>",
				RuleID:     "PERF239",
				RuleName:   "egraph-multi-step-fusion",
				Severity:   SeverityWarning,
				Line:       1,
				Col:        1,
				EndLine:    1,
				EndCol:     24,
				Snippet:    "builtins.length (map f xs)",
				Message:    "E-Graph discovered fusion",
				Suggestion: "Use builtins.length xs",
			},
		},
	}

	// Ensure NO_COLOR is unset for color-on check.
	t.Setenv("NO_COLOR", "")

	plain := FormatRich(res, false)
	if strings.Contains(plain, "\x1b[") {
		t.Errorf("FormatRich(useColor=false) must not contain ANSI escapes:\n%s", plain)
	}
	for _, want := range []string{
		"error[PERF001] (quadratic-list-concat): Quadratic list concatenation inside fold",
		"--> " + srcFile + ":3:9",
		" 2 |   xs = [ 1 2 3 ];",
		" 3 |   res = builtins.foldl' (acc: x: acc ++ [ x ]) [] xs;",
		"   |         ^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^",
		" 4 | in",
		"= help: Replace with builtins.map or builtins.concatMap",
		"= fix: [autofix] Replace foldl' ++ with builtins.map -> `builtins.map (x: x) xs`",
		"= docs: https://ryantm.github.io/nixperf/rules/perf001/",
		"warning[PERF239] (egraph-multi-step-fusion): E-Graph discovered fusion",
		"Checked 1 files",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("FormatRich plain output missing %q\nFull output:\n%s", want, plain)
		}
	}

	colored := FormatRich(res, true)
	if !strings.Contains(colored, "\x1b[1;31merror[PERF001]\x1b[0m") {
		t.Errorf("FormatRich(useColor=true) missing bold red error badge:\n%s", colored)
	}
	if !strings.Contains(colored, "\x1b[1;33mwarning[PERF239]\x1b[0m") {
		t.Errorf("FormatRich(useColor=true) missing bold yellow warning badge:\n%s", colored)
	}

	// NO_COLOR overrides useColor=true.
	t.Setenv("NO_COLOR", "1")
	noColorOut := FormatRich(res, true)
	if strings.Contains(noColorOut, "\x1b[") {
		t.Errorf("FormatRich must disable ANSI escapes when NO_COLOR is set")
	}
	if ShouldUseColor("always", true) {
		t.Errorf("ShouldUseColor must return false when NO_COLOR is set")
	}
}

func TestParseUnifiedDiffNixPlusPlusLineSafety(t *testing.T) {
	// An unindented Nix `++ [ b ]` added line appears as `+++ [ b ]` in unified diff;
	// verify it is NOT misparsed as a new `+++ ` file header!
	diff := `diff --git a/concat.nix b/concat.nix
--- a/concat.nix
+++ b/concat.nix
@@ -2,0 +3,2 @@
+[ a ]
+++ [ b ]
@@ -10 +12 @@
-old
+new
`
	got := ParseUnifiedDiffChangedLines(diff)
	want := []LineRange{{Start: 3, End: 4}, {Start: 12, End: 12}}
	if !reflect.DeepEqual(got["concat.nix"], want) {
		t.Errorf("concat.nix ranges = %+v, want %+v (full map: %+v)", got["concat.nix"], want, got)
	}
	if len(got) != 1 {
		t.Errorf("expected only concat.nix in changed map, got %+v", got)
	}
}

func TestFormatRichMultiLineAndElision(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	dir := t.TempDir()
	srcFile := filepath.Join(dir, "multi.nix")
	lines := []string{
		"{",
		"  a = 1;",
		"  b = 2;",
		"  c = 3;",
		"  d = 4;",
		"  e = 5;",
		"  f = 6;",
		"  g = 7;",
		"  h = 8;",
		"  i = 9;",
		"}",
	}
	if err := os.WriteFile(srcFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := FormatRich(nil, false); got != "" {
		t.Errorf("FormatRich(nil) = %q, want empty", got)
	}
	if !ShouldUseColor("auto", true) || ShouldUseColor("auto", false) || !ShouldUseColor("always", false) || ShouldUseColor("never", true) {
		t.Errorf("ShouldUseColor behavior mismatch")
	}

	res := &RunResult{
		FilesScanned: 1,
		Diagnostics: []Diagnostic{
			{
				File:     srcFile,
				RuleID:   "PERF018",
				RuleName: "expensive-with-scope",
				Severity: SeverityWarning,
				Line:     2,
				Col:      3,
				EndLine:  10,
				EndCol:   8,
				Message:  "Wide scope spans 9 lines",
			},
		},
	}
	out := FormatRich(res, false)
	for _, want := range []string{
		" 2 |   a = 1;",
		" 4 |   c = 3;",
		"... | ... (4 lines omitted) ...",
		" 9 |   h = 8;",
		"10 |   i = 9;",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("multi-line FormatRich missing %q\nOutput:\n%s", want, out)
		}
	}
}
