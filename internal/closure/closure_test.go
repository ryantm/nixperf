package closure

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseATermClassicAndEscaping(t *testing.T) {
	raw := `Derive([("dev","/nix/store/11111111111111111111111111111111-app-dev","",""),("out","/nix/store/22222222222222222222222222222222-app","","")],[("/nix/store/33333333333333333333333333333333-lib.drv",["out","dev"])],["/nix/store/44444444444444444444444444444444-src"],"x86_64-linux","/bin/sh",["-c","echo \"hi\"\\nline2"],"")`
	// Deliberately malformed env (string instead of list) should error.
	if _, err := ParseATerm([]byte(raw), "/nix/store/app.drv"); err == nil {
		t.Fatalf("expected error on malformed env list, got nil")
	}

	valid := `Derive([("dev","/nix/store/11111111111111111111111111111111-app-dev","",""),("out","/nix/store/22222222222222222222222222222222-app","","")],[("/nix/store/33333333333333333333333333333333-lib.drv",["dev","out"])],["/nix/store/44444444444444444444444444444444-src"],"x86_64-linux","/bin/sh",["-c","echo \"hi\"\n\t\r\\done"],[("backslashes","\\\\"),("builder","/bin/sh"),("empty",""),("name","app-1.0"),("quoted","a\"b\\c\nd\te\rf"),("slashQuote","\\\""),("utf8","λ-nixperf")])`

	drv, err := ParseATerm([]byte(valid), "/nix/store/00000000000000000000000000000000-app-1.0.drv!out")
	if err != nil {
		t.Fatalf("ParseATerm failed: %v", err)
	}
	if drv.Path != "/nix/store/00000000000000000000000000000000-app-1.0.drv" {
		t.Fatalf("expected stripped !out path, got %q", drv.Path)
	}
	if drv.Name != "app-1.0" {
		t.Fatalf("expected name app-1.0, got %q", drv.Name)
	}
	if len(drv.Outputs) != 2 || drv.Outputs[0].Name != "dev" || drv.Outputs[1].Name != "out" {
		t.Fatalf("unexpected outputs: %+v", drv.Outputs)
	}
	if drv.IsContentAddressed() || drv.IsFixedOutput() {
		t.Fatalf("classic drv should not be CA/FOD")
	}
	if got := drv.Env["quoted"]; got != "a\"b\\c\nd\te\rf" {
		t.Fatalf("quoted escape mismatch: got %q", got)
	}
	if got := drv.Env["backslashes"]; got != `\\` {
		t.Fatalf("consecutive backslash mismatch: got %q, want %q", got, `\\`)
	}
	if got := drv.Env["slashQuote"]; got != `\"` {
		t.Fatalf("slash+quote mismatch: got %q, want %q", got, `\"`)
	}
	if got := drv.Env["empty"]; got != "" {
		t.Fatalf("empty string mismatch: got %q", got)
	}
	if got := drv.Env["utf8"]; got != "λ-nixperf" {
		t.Fatalf("utf8 mismatch: got %q", got)
	}
	if got := drv.Args[1]; got != "echo \"hi\"\n\t\r\\done" {
		t.Fatalf("args escape mismatch: got %q", got)
	}

	// Round-trip through FormatATerm -> ParseATerm.
	formatted := FormatATerm(drv)
	drv2, err := ParseATerm([]byte(formatted), drv.Path)
	if err != nil {
		t.Fatalf("round-trip ParseATerm failed: %v\nformatted: %s", err, formatted)
	}
	drv.RawSize = drv2.RawSize // raw size may differ slightly if inputDrv output order was canonicalized
	if !reflect.DeepEqual(drv, drv2) {
		t.Fatalf("round-trip mismatch:\nwant: %+v\ngot:  %+v", drv, drv2)
	}
}

func TestParseATermContentAddressedOutputs(t *testing.T) {
	// Fixed-output derivation (recursive sha256)
	fodRaw := `Derive([("out","/nix/store/6svfmyyi0hgfq7q7wvw21pr6aax4gsgn-source","r:sha256","bcebd0950cbfd3f6ddbab6d05d89858c117ec5581234567890abcdef12345678")],[],[],"x86_64-linux","builtin:fetchurl",[],[("name","source")])`
	fod, err := ParseATerm([]byte(fodRaw), "/nix/store/67wj9xczrbgl9dkmhqfki6p7y9nk8l5d-source.drv")
	if err != nil {
		t.Fatalf("parse FOD failed: %v", err)
	}
	if !fod.IsContentAddressed() || !fod.IsFixedOutput() {
		t.Fatalf("expected FOD to report CA=true, FOD=true")
	}
	if fod.Outputs[0].IsFloatingCA() {
		t.Fatalf("FOD with hash should not be floating CA")
	}

	// Floating CA derivation (empty output path, non-empty hashAlgo, empty hash)
	caRaw := `Derive([("out","","r:sha256","")],[],[],"x86_64-linux","/bin/sh",["-c","echo hi"],[("name","floating-ca")])`
	ca, err := ParseATerm([]byte(caRaw), "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-floating-ca.drv")
	if err != nil {
		t.Fatalf("parse floating CA failed: %v", err)
	}
	if !ca.IsContentAddressed() || !ca.Outputs[0].IsFloatingCA() || ca.IsFixedOutput() {
		t.Fatalf("unexpected CA flags: CA=%v floating=%v FOD=%v", ca.IsContentAddressed(), ca.Outputs[0].IsFloatingCA(), ca.IsFixedOutput())
	}
}

func TestParseATermMalformedErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"wrong_head", `NotDerive([],[],[],"x","y",[],[])`},
		{"unterminated_string", `Derive([("out","/nix/store/a","","")],[],[],"x86_64-linux","/bin/sh",[],["unterminated`},
		{"trailing_backslash_eof", `Derive([("out","/nix/store/a","","")],[],[],"x86_64-linux","/bin/sh",["abc\`},
		{"missing_close_paren", `Derive([],[],[],"x","y",[],[]) ` + "extra"},
		{"truncated_output_tuple", `Derive([("out","/nix/store/a")],[],[],"x","y",[],[])`},
		{"unterminated_list", `Derive([],[],[`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseATerm([]byte(tc.raw), "/nix/store/bad.drv"); err == nil {
				t.Fatalf("expected parse error for %s, got nil", tc.name)
			}
		})
	}
}

func writeSyntheticDrv(t *testing.T, dir string, d *Derivation) string {
	t.Helper()
	base := filepath.Base(d.Path)
	full := filepath.Join(dir, base)
	if err := os.WriteFile(full, []byte(FormatATerm(d)), 0o644); err != nil {
		t.Fatalf("write synthetic drv %s: %v", full, err)
	}
	return full
}

func TestSyntheticDAGAnalysisAndBlastRadius(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "srcs")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create real local inputSrc files to test disk size measurement AND duplicate inputSrc content.
	sharedSrc := filepath.Join(srcDir, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-shared-lib.c")
	midASrc := filepath.Join(srcDir, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-feature-a.c")
	midBSrc := filepath.Join(srcDir, "cccccccccccccccccccccccccccccccc-feature-b.c")
	dupSrcCopy := filepath.Join(srcDir, "dddddddddddddddddddddddddddddddd-feature-b-copy.c")
	rootSrc := filepath.Join(srcDir, "ffffffffffffffffffffffffffffffff-main-tree")

	if err := os.WriteFile(sharedSrc, []byte(strings.Repeat("shared-code;\n", 200)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(midASrc, []byte("int feature_a() { return 1; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dupPayload := strings.Repeat("duplicate-source-payload-0123456789\n", 50)
	if err := os.WriteFile(midBSrc, []byte(dupPayload), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dupSrcCopy, []byte(dupPayload), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rootSrc, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootSrc, "sub", "asset.bin"), make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}

	// Build a 5-node diamond + deeper branch DAG:
	//   root -> midA -> base -> leaf
	//   root -> midB -> base -> leaf
	// Critical path depth = 4 (root -> midA/midB -> base -> leaf).
	// base has fan-in = 2 (midA, midB), transitive dependents = 3 (midA, midB, root).
	drvDir := filepath.Join(tmp, "drvs")
	if err := os.MkdirAll(drvDir, 0o755); err != nil {
		t.Fatal(err)
	}

	leafPath := "/nix/store/11111111111111111111111111111111-leaf.drv"
	basePath := "/nix/store/22222222222222222222222222222222-base.drv"
	midAPath := "/nix/store/33333333333333333333333333333333-mid-a.drv"
	midBPath := "/nix/store/44444444444444444444444444444444-mid-b.drv"
	rootPath := "/nix/store/55555555555555555555555555555555-root-app.drv"

	sharedScript := "set -euo pipefail\necho 'identical build script shared across derivations'\nmkdir -p $out/bin\n"
	bloatedJSON := `{"items":[` + strings.Repeat(`"payload-entry-0123456789abcdef",`, 1300) + `"end"]}` // > 40 KiB

	writeSyntheticDrv(t, drvDir, &Derivation{
		Path:      leafPath,
		Outputs:   []DrvOutput{{Name: "out", Path: "/nix/store/11111111111111111111111111111111-leaf"}},
		InputSrcs: []string{sharedSrc},
		Platform:  "x86_64-linux",
		Builder:   "/bin/sh",
		Env:       map[string]string{"name": "leaf", "builder": "/bin/sh"},
	})
	writeSyntheticDrv(t, drvDir, &Derivation{
		Path:      basePath,
		Outputs:   []DrvOutput{{Name: "out", Path: "/nix/store/22222222222222222222222222222222-base"}},
		InputDrvs: map[string][]string{leafPath: {"out"}},
		Platform:  "x86_64-linux",
		Builder:   "/bin/sh",
		Env:       map[string]string{"name": "base", "builder": "/bin/sh"},
	})
	writeSyntheticDrv(t, drvDir, &Derivation{
		Path:      midAPath,
		Outputs:   []DrvOutput{{Name: "out", Path: "/nix/store/33333333333333333333333333333333-mid-a"}},
		InputDrvs: map[string][]string{basePath: {"out"}},
		InputSrcs: []string{midASrc},
		Platform:  "x86_64-linux",
		Builder:   "/bin/sh",
		Env: map[string]string{
			"name":         "mid-a",
			"passAsFile":   "buildCommand",
			"buildCommand": sharedScript,
		},
	})
	writeSyntheticDrv(t, drvDir, &Derivation{
		Path:      midBPath,
		Outputs:   []DrvOutput{{Name: "out", Path: "/nix/store/44444444444444444444444444444444-mid-b"}},
		InputDrvs: map[string][]string{basePath: {"out"}},
		InputSrcs: []string{midBSrc, dupSrcCopy},
		Platform:  "x86_64-linux",
		Builder:   "/bin/sh",
		Env: map[string]string{
			"name":         "mid-b",
			"passAsFile":   "buildCommand",
			"buildCommand": sharedScript,
		},
	})
	writeSyntheticDrv(t, drvDir, &Derivation{
		Path:      rootPath,
		Outputs:   []DrvOutput{{Name: "out", Path: "/nix/store/55555555555555555555555555555555-root-app"}},
		InputDrvs: map[string][]string{midAPath: {"out"}, midBPath: {"out"}},
		InputSrcs: []string{rootSrc},
		Platform:  "x86_64-linux",
		Builder:   "/bin/sh",
		Env: map[string]string{
			"name":     "root-app",
			"__json":   bloatedJSON,
			"xssProbe": "<script>alert(1)</script>" + strings.Repeat("x", 35000),
		},
	})

	// Test LoadClosure with searchDir
	g, err := LoadClosure([]string{rootPath}, drvDir)
	if err != nil {
		t.Fatalf("LoadClosure failed: %v", err)
	}
	if g.TotalDrvs != 5 {
		t.Fatalf("expected 5 drvs, got %d", g.TotalDrvs)
	}
	if g.TotalInputSrcs != 5 {
		t.Fatalf("expected 5 distinct inputSrcs, got %d", g.TotalInputSrcs)
	}

	// Test LoadDumpDir parity
	gDump, err := LoadDumpDir(drvDir)
	if err != nil {
		t.Fatalf("LoadDumpDir failed: %v", err)
	}
	if gDump.TotalDrvs != 5 || len(gDump.Roots) != 1 || gDump.Roots[0] != rootPath {
		t.Fatalf("LoadDumpDir unexpected roots=%v total=%d", gDump.Roots, gDump.TotalDrvs)
	}

	// Full Analyze
	rep := Analyze(g, Options{
		ChangedSources: []string{"feature-a.c", "feature-b.c"},
	})

	// 1. Critical path depth == 4 (root -> mid-a -> base -> leaf)
	if rep.Summary.CriticalPathDepth != 4 {
		t.Fatalf("expected critical path depth 4, got %d (%v)", rep.Summary.CriticalPathDepth, rep.CriticalPathNames)
	}
	if rep.CriticalPathNames[0] != "root-app" || rep.CriticalPathNames[3] != "leaf" {
		t.Fatalf("unexpected critical path chain: %v", rep.CriticalPathNames)
	}

	// 2. High fan-in: base should have DirectDependents=2, TransitiveDependents=3
	if len(rep.HighFanIn) == 0 || rep.HighFanIn[0].DrvName != "base" {
		t.Fatalf("expected base as top fan-in node, got %+v", rep.HighFanIn)
	}
	if rep.HighFanIn[0].DirectDependents != 2 || rep.HighFanIn[0].TransitiveDependents != 3 {
		t.Fatalf("unexpected base fan-in metrics: %+v", rep.HighFanIn[0])
	}

	// 3. Oversized envs (>= 32 KiB): __json and xssProbe on root-app
	if len(rep.OversizedEnvs) != 2 {
		t.Fatalf("expected 2 oversized envs, got %d: %+v", len(rep.OversizedEnvs), rep.OversizedEnvs)
	}

	// 4. Duplicate contents: both passAsFile buildCommand AND duplicate inputSrc files
	foundPassDup, foundSrcDup := false, false
	for _, dc := range rep.DuplicateContents {
		if dc.Kind == "passAsFile" && dc.Occurrences == 2 {
			foundPassDup = true
		}
		if dc.Kind == "inputSrc" && dc.Occurrences == 2 {
			foundSrcDup = true
		}
	}
	if !foundPassDup || !foundSrcDup {
		t.Fatalf("expected both passAsFile and inputSrc duplicates, got %+v", rep.DuplicateContents)
	}

	// 5. Blast-radius ranking: shared-lib.c invalidates ALL 5/5 (100%) derivations without double-counting diamond!
	if len(rep.TopBlastRadius) != 5 {
		t.Fatalf("expected 5 blast radius entries, got %d", len(rep.TopBlastRadius))
	}
	topBR := rep.TopBlastRadius[0]
	if topBR.SourceName != "shared-lib.c" || topBR.AffectedCount != 5 || topBR.TotalDrvs != 5 || topBR.ImpactPct != 100.0 {
		t.Fatalf("unexpected top blast radius: %+v", topBR)
	}
	if !strings.Contains(topBR.Summary, "invalidates 5 / 5 derivations (100.0% of the entire closure!)") {
		t.Fatalf("unexpected blast summary: %q", topBR.Summary)
	}

	// Check targeted combined simulation: feature-a.c (mid-a + root) U feature-b.c (mid-b + root) = {mid-a, mid-b, root} = 3/5 = 60.0%!
	if rep.Simulation == nil {
		t.Fatalf("expected Simulation to be populated")
	}
	if rep.Simulation.CombinedAffectedCount != 3 {
		t.Fatalf("expected combined affected count 3 (deduped root), got %d (%v)", rep.Simulation.CombinedAffectedCount, rep.Simulation.CombinedAffectedDrvs)
	}
	if rep.Simulation.CombinedImpactPct != 60.0 {
		t.Fatalf("expected combined impact 60.0%%, got %.2f%%", rep.Simulation.CombinedImpactPct)
	}

	// Verify standalone SimulateBlastRadius with glob pattern
	globSim := SimulateBlastRadius(g, []string{"main-*"})
	if globSim.CombinedAffectedCount != 1 || len(globSim.MatchedSources) != 1 {
		t.Fatalf("expected glob main-* to match 1 source & 1 drv, got %+v", globSim)
	}

	// Verify disk size of root-src directory (8192 bytes)
	foundRootDirSize := false
	for _, hs := range rep.HeavyInputSrcs {
		if hs.Name == "main-tree" && hs.Readable && hs.IsDir && hs.SizeBytes == 8192 && hs.FileCount == 1 {
			foundRootDirSize = true
		}
	}
	if !foundRootDirSize {
		t.Fatalf("expected main-tree dir size 8192, got %+v", rep.HeavyInputSrcs)
	}

	// 6. Test all 4 Formatters!
	llm := FormatLLM(rep)
	if !strings.Contains(llm, "Touching `shared-lib.c` invalidates 5 / 5 derivations") {
		t.Fatalf("FormatLLM missing top blast-radius summary:\n%s", llm)
	}
	if !strings.Contains(llm, "root-app") || !strings.Contains(llm, "__json") {
		t.Fatalf("FormatLLM missing oversized env details")
	}

	js, err := FormatJSON(rep)
	if err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal([]byte(js), &decoded); err != nil {
		t.Fatalf("FormatJSON emitted invalid JSON: %v", err)
	}
	if decoded.Summary.TotalDrvs != 5 {
		t.Fatalf("JSON roundtrip TotalDrvs mismatch: %d", decoded.Summary.TotalDrvs)
	}

	mmd := FormatMermaid(rep, 3)
	if !strings.HasPrefix(mmd, "flowchart LR\n") {
		t.Fatalf("FormatMermaid missing flowchart LR header:\n%s", mmd)
	}
	if !strings.Contains(mmd, "+2 more derivation(s) omitted (maxNodes=3)") {
		t.Fatalf("FormatMermaid truncation marker missing:\n%s", mmd)
	}

	htmlOut := FormatHTML(rep)
	if !strings.HasPrefix(htmlOut, "<!DOCTYPE html>") {
		t.Fatalf("FormatHTML missing DOCTYPE")
	}
	if strings.Contains(htmlOut, "<script>alert(1)</script>") {
		t.Fatalf("FormatHTML did not escape XSS payload!")
	}
	if !strings.Contains(htmlOut, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("FormatHTML missing escaped preview text")
	}
}

func TestCycleAndMissingDrvResilience(t *testing.T) {
	drvDir := t.TempDir()
	aPath := "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cyc-a.drv"
	bPath := "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-cyc-b.drv"
	missingPath := "/nix/store/cccccccccccccccccccccccccccccccc-missing.drv"

	writeSyntheticDrv(t, drvDir, &Derivation{
		Path:      aPath,
		Outputs:   []DrvOutput{{Name: "out", Path: "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cyc-a"}},
		InputDrvs: map[string][]string{bPath: {"out"}, missingPath: {"out"}},
		Platform:  "x86_64-linux",
		Builder:   "/bin/sh",
		Env:       map[string]string{"name": "cyc-a"},
	})
	writeSyntheticDrv(t, drvDir, &Derivation{
		Path:      bPath,
		Outputs:   []DrvOutput{{Name: "out", Path: "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-cyc-b"}},
		InputDrvs: map[string][]string{aPath: {"out"}},
		Platform:  "x86_64-linux",
		Builder:   "/bin/sh",
		Env:       map[string]string{"name": "cyc-b"},
	})

	g, err := LoadClosure([]string{aPath}, drvDir)
	if err != nil {
		t.Fatalf("LoadClosure on cyclic graph with missing dep failed: %v", err)
	}
	if g.TotalDrvs != 2 || len(g.MissingDrvs) != 1 || g.MissingDrvs[0] != missingPath {
		t.Fatalf("unexpected graph state: total=%d missing=%v", g.TotalDrvs, g.MissingDrvs)
	}
	rep := Analyze(g, Options{})
	if rep.Summary.CriticalPathDepth < 1 || rep.Summary.CriticalPathDepth > 2 {
		t.Fatalf("unexpected cyclic critical path depth: %d", rep.Summary.CriticalPathDepth)
	}
}

func TestFormattersHandleNilSafely(t *testing.T) {
	if s := FormatLLM(nil); !strings.Contains(s, "No closure data") {
		t.Fatalf("unexpected nil LLM output: %q", s)
	}
	if js, err := FormatJSON(nil); err != nil || strings.TrimSpace(js) != "{}" {
		t.Fatalf("unexpected nil JSON output: %q, err=%v", js, err)
	}
	if mmd := FormatMermaid(nil, 10); !strings.Contains(mmd, "flowchart LR") {
		t.Fatalf("unexpected nil Mermaid output: %q", mmd)
	}
	if h := FormatHTML(nil); !strings.Contains(h, "<!DOCTYPE html>") {
		t.Fatalf("unexpected nil HTML output: %q", h)
	}
	if sim := SimulateBlastRadius(nil, []string{"foo"}); sim == nil || sim.TotalDrvs != 0 {
		t.Fatalf("unexpected nil SimulateBlastRadius output: %+v", sim)
	}
}

func TestInspectLiveMultiDerivationExpression(t *testing.T) {
	if _, err := exec.LookPath("nix-instantiate"); err != nil {
		t.Skip("nix-instantiate not on PATH")
	}

	tmp := t.TempDir()
	srcFile := filepath.Join(tmp, "hello-src.txt")
	if err := os.WriteFile(srcFile, []byte("hello from live nix-instantiate test\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Multi-derivation expression: top -> mid -> leaf, with local inputSrc on leaf
	// and a >32 KiB inline payload on top to verify end-to-end bloat + blast-radius detection.
	expr := `let
  src = ` + srcFile + `;
  leaf = derivation {
    name = "nixperf-test-leaf";
    system = builtins.currentSystem;
    builder = "/bin/sh";
    args = [ "-c" "cp ${src} $out" ];
  };
  mid = derivation {
    name = "nixperf-test-mid";
    system = builtins.currentSystem;
    builder = "/bin/sh";
    args = [ "-c" "cat ${leaf} > $out" ];
  };
  bigBlob = builtins.concatStringsSep "" (builtins.genList (i: "0123456789abcdef0123456789abcdef") 1100);
in derivation {
  name = "nixperf-test-top";
  system = builtins.currentSystem;
  builder = "/bin/sh";
  args = [ "-c" "cat ${mid} > $out" ];
  inlineBlob = bigBlob;
}`

	ctx := context.Background()
	rep, err := Inspect(ctx, Options{
		Evaluator: "nix",
		Expr:      expr,
	})
	if err != nil {
		t.Fatalf("Inspect(nix) failed: %v", err)
	}

	if rep.Summary.TotalDrvs != 3 {
		t.Fatalf("expected 3 drvs in live closure, got %d", rep.Summary.TotalDrvs)
	}
	if rep.Summary.CriticalPathDepth != 3 {
		t.Fatalf("expected critical path depth 3, got %d (%v)", rep.Summary.CriticalPathDepth, rep.CriticalPathNames)
	}
	if len(rep.OversizedEnvs) != 1 || rep.OversizedEnvs[0].EnvKey != "inlineBlob" {
		t.Fatalf("expected inlineBlob oversized env, got %+v", rep.OversizedEnvs)
	}
	if len(rep.TopBlastRadius) == 0 {
		t.Fatalf("expected local inputSrc in TopBlastRadius")
	}
	topBR := rep.TopBlastRadius[0]
	if topBR.AffectedCount != 3 || topBR.TotalDrvs != 3 || topBR.ImpactPct != 100.0 {
		t.Fatalf("expected hello-src.txt to invalidate 3/3 (100%%) drvs, got %+v", topBR)
	}

	// Also verify iets evaluator parity if iets is installed on PATH.
	if _, err := exec.LookPath("iets"); err == nil {
		beforeEntries, _ := filepath.Glob(filepath.Join(os.TempDir(), "nixperf-closure-iets-*"))
		ietsRep, err := Inspect(ctx, Options{
			Evaluator: "iets",
			Impure:    true,
			Expr:      expr,
		})
		if err != nil {
			t.Fatalf("Inspect(iets) failed: %v", err)
		}
		afterEntries, _ := filepath.Glob(filepath.Join(os.TempDir(), "nixperf-closure-iets-*"))
		if len(afterEntries) > len(beforeEntries) {
			t.Fatalf("Inspect(iets) leaked temp dir(s): before=%v after=%v", beforeEntries, afterEntries)
		}
		if ietsRep.Summary.TotalDrvs != rep.Summary.TotalDrvs ||
			ietsRep.Summary.CriticalPathDepth != rep.Summary.CriticalPathDepth ||
			len(ietsRep.OversizedEnvs) != len(rep.OversizedEnvs) {
			t.Fatalf("iets vs nix parity mismatch:\nnix:  %+v\niets: %+v", rep.Summary, ietsRep.Summary)
		}
	}
}

func TestParseRealStoreDrvsSample(t *testing.T) {
	f, err := os.Open("/nix/store")
	if err != nil {
		t.Skip("cannot open /nix/store")
	}
	defer f.Close()

	var drvs []string
	for len(drvs) < 25 {
		names, readErr := f.Readdirnames(1024)
		for _, n := range names {
			if strings.HasSuffix(n, ".drv") {
				drvs = append(drvs, filepath.Join("/nix/store", n))
				if len(drvs) >= 25 {
					break
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	if len(drvs) == 0 {
		t.Skip("no /nix/store/*.drv files available")
	}
	for _, p := range drvs {
		drv, err := ParseDrvFile(p, p)
		if err != nil {
			t.Fatalf("failed to parse real store drv %s: %v", p, err)
		}
		// Verify round-trip parse fidelity on real nixpkgs/NixOS .drv ATerms.
		rt := FormatATerm(drv)
		drv2, err := ParseATerm([]byte(rt), p)
		if err != nil {
			t.Fatalf("round-trip failed on %s: %v", p, err)
		}
		drv.RawSize = drv2.RawSize
		if !reflect.DeepEqual(drv, drv2) {
			t.Fatalf("round-trip mismatch on real drv %s", p)
		}
	}
}

func TestInspectOfflineAndErrorCases(t *testing.T) {
	ctx := context.Background()
	if _, err := Inspect(ctx, Options{Evaluator: "bogus"}); err == nil {
		t.Fatalf("expected error for unsupported evaluator")
	}

	drvDir := t.TempDir()
	p := "/nix/store/11111111111111111111111111111111-solo.drv"
	writeSyntheticDrv(t, drvDir, &Derivation{
		Path:     p,
		Outputs:  []DrvOutput{{Name: "out", Path: "/nix/store/11111111111111111111111111111111-solo"}},
		Platform: "x86_64-linux",
		Builder:  "/bin/sh",
		Env:      map[string]string{"name": "solo"},
	})

	repDir, err := Inspect(ctx, Options{DumpDir: drvDir})
	if err != nil || repDir.Summary.TotalDrvs != 1 || repDir.Evaluator != "dump-dir" {
		t.Fatalf("Inspect(DumpDir) failed: rep=%+v err=%v", repDir, err)
	}

	repFile, err := Inspect(ctx, Options{DrvPaths: []string{p}, SearchDirs: []string{drvDir}})
	if err != nil || repFile.Summary.TotalDrvs != 1 || repFile.Evaluator != "drv-files" {
		t.Fatalf("Inspect(DrvPaths) failed: rep=%+v err=%v", repFile, err)
	}
}

func TestFormatStoreHashDisambiguation(t *testing.T) {
	drvA := "/nix/store/11111111111111111111111111111111-app.drv"
	rep := &Report{
		Evaluator: "nix",
		Summary: Summary{
			TotalDrvs:         2,
			TotalInputSrcs:    5,
			ReadableInputSrcs: 3,
		},
		Graph: &DrvGraph{
			Roots: []string{drvA},
			Nodes: map[string]*Derivation{
				drvA: {Path: drvA, Name: "app", RawSize: 1024},
			},
		},
		TopBlastRadius: []SourceBlastRadius{
			{
				SourcePath:    "/nix/store/abcdef12000000000000000000000000-build.kaem",
				SourceName:    "build.kaem",
				DirectCount:   1,
				AffectedCount: 2,
				TotalDrvs:     2,
				ImpactPct:     100.0,
				DirectDrvs:    []string{drvA},
				Summary:       "touching build.kaem invalidates 2/2",
			},
			{
				SourcePath:    "/nix/store/98765432000000000000000000000000-build.kaem",
				SourceName:    "build.kaem",
				DirectCount:   1,
				AffectedCount: 1,
				TotalDrvs:     2,
				ImpactPct:     50.0,
				DirectDrvs:    []string{drvA},
				Summary:       "touching build.kaem invalidates 1/2",
			},
			{
				SourcePath:    "/nix/store/55555555000000000000000000000000-setup.sh",
				SourceName:    "setup.sh",
				DirectCount:   1,
				AffectedCount: 1,
				TotalDrvs:     2,
				ImpactPct:     50.0,
				DirectDrvs:    []string{drvA},
				Summary:       "touching setup.sh invalidates 1/2",
			},
		},
		HeavyInputSrcs: []InputSrcInfo{
			{
				Path:           "/nix/store/aaaa1111000000000000000000000000-source",
				Name:           "source",
				Readable:       true,
				SizeBytes:      190 * 1024 * 1024,
				FileCount:      4000,
				TransitiveDrvs: 2,
				ImpactPct:      100.0,
			},
			{
				Path:           "/nix/store/bbbb2222000000000000000000000000-source",
				Name:           "source",
				Readable:       true,
				SizeBytes:      370 * 1024,
				FileCount:      20,
				TransitiveDrvs: 1,
				ImpactPct:      50.0,
			},
			{
				Path:           "/nix/store/cccc3333000000000000000000000000-patch.diff",
				Name:           "patch.diff",
				Readable:       true,
				SizeBytes:      4096,
				FileCount:      1,
				TransitiveDrvs: 1,
				ImpactPct:      50.0,
			},
		},
	}

	llm := FormatLLM(rep)
	for _, want := range []string{
		"| `abcdef12-build.kaem` |",
		"| `98765432-build.kaem` |",
		"| `setup.sh` |",
		"| `aaaa1111-source` |",
		"| `bbbb2222-source` |",
		"| `patch.diff` |",
	} {
		if !strings.Contains(llm, want) {
			t.Errorf("FormatLLM missing %q:\n%s", want, llm)
		}
	}
	if strings.Contains(llm, "55555555-setup.sh") || strings.Contains(llm, "cccc3333-patch.diff") {
		t.Errorf("FormatLLM should NOT add hash prefix to unique basenames:\n%s", llm)
	}

	htmlOut := FormatHTML(rep)
	for _, want := range []string{"abcdef12-build.kaem", "98765432-build.kaem"} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("FormatHTML missing %q", want)
		}
	}

	mmd := FormatMermaid(rep, 20)
	for _, want := range []string{"abcdef12-build.kaem", "98765432-build.kaem"} {
		if !strings.Contains(mmd, want) {
			t.Errorf("FormatMermaid missing %q:\n%s", want, mmd)
		}
	}
}
