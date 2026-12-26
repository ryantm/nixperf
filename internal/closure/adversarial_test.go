package closure

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdversarialHostileATermParsing(t *testing.T) {
	deepOpenParens := "Derive(" + strings.Repeat("(", 2000) + strings.Repeat(")", 2000) + ")"
	deepOpenBrackets := "Derive(" + strings.Repeat("[", 2000) + strings.Repeat("]", 2000) + ")"

	badInputs := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"whitespace_only", "   \n\t\r  "},
		{"wrong_prefix", "Derivation([],[],[],\"\",\"\",[],[])"},
		{"truncated_after_derive", "Derive"},
		{"truncated_after_lparen", "Derive("},
		{"truncated_outputs", `Derive([("out","/nix/store/a","",""`},
		{"truncated_input_drvs", `Derive([],[("/nix/store/a.drv",["out"`},
		{"unterminated_string", `Derive([],[],[],"x86_64-linux","/bin/sh",[],[("k","unterminated`},
		{"trailing_backslash_eof", `Derive([],[],[],"x86_64-linux","/bin/sh",[],[("k","abc\`},
		{"trailing_backslash_before_eof_no_quote", `Derive([("out","\`},
		{"deeply_nested_parens", deepOpenParens},
		{"deeply_nested_brackets", deepOpenBrackets},
		{"trailing_comma_in_outputs", `Derive([("out","/nix/store/a","",""),],[],[],"x","y",[],[])`},
		{"trailing_comma_in_env", `Derive([],[],[],"x","y",[],[("a","b"),])`},
		{"trailing_garbage", `Derive([],[],[],"x","y",[],[]) GARBAGE`},
		{"missing_closing_paren", `Derive([],[],[],"x","y",[],[]`},
		{"non_string_platform", `Derive([],[],[],123,"y",[],[])`},
		{"extra_field", `Derive([],[],[],"x","y",[],[],[])`},
	}

	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			drv, err := ParseATerm([]byte(tc.raw), "/nix/store/00000000000000000000000000000000-hostile.drv")
			if err == nil {
				t.Fatalf("expected error for hostile ATerm %q, got %+v", tc.name, drv)
			}
		})
	}
}

func TestAdversarialATermEscapeSequences(t *testing.T) {
	// Test \", \\, \n, \r, \t, \x (Nix fallback \c -> c), \\", and \\\".
	raw := `Derive([("out","/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-esc","","")],[],[],"x86_64-linux","/bin/sh",["arg\"1","arg\\2","line1\nline2\r\t\xZ"],[("name","esc-test"),("tricky","end-slash\\"),("escaped_quote","a\\\"b"),("all","\"\\\n\r\t\x\q")])`
	drv, err := ParseATerm([]byte(raw), "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-esc.drv")
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if drv.Env["tricky"] != `end-slash\` {
		t.Fatalf("tricky mismatch: got %q", drv.Env["tricky"])
	}
	if drv.Env["escaped_quote"] != `a\"b` {
		t.Fatalf("escaped_quote mismatch: got %q", drv.Env["escaped_quote"])
	}
	wantAll := "\"\\\n\r\txq"
	if drv.Env["all"] != wantAll {
		t.Fatalf("all escapes mismatch: got %q, want %q", drv.Env["all"], wantAll)
	}
	if len(drv.Args) != 3 || drv.Args[0] != `arg"1` || drv.Args[1] != `arg\2` || drv.Args[2] != "line1\nline2\r\txZ" {
		t.Fatalf("args mismatch: %#v", drv.Args)
	}

	// Round-trip through FormatATerm -> ParseATerm must preserve every field identically.
	formatted := FormatATerm(drv)
	rt, err := ParseATerm([]byte(formatted), drv.Path)
	if err != nil {
		t.Fatalf("round-trip ParseATerm failed: %v\nformatted: %s", err, formatted)
	}
	for k, v := range drv.Env {
		if rt.Env[k] != v {
			t.Fatalf("round-trip env[%q] mismatch: got %q, want %q", k, rt.Env[k], v)
		}
	}
	for i, a := range drv.Args {
		if rt.Args[i] != a {
			t.Fatalf("round-trip args[%d] mismatch: got %q, want %q", i, rt.Args[i], a)
		}
	}
}

func TestAdversarialCyclicAndDanglingDrvGraphs(t *testing.T) {
	tmp := t.TempDir()
	aPath := "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-cycle-a.drv"
	bPath := "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-cycle-b.drv"
	cPath := "/nix/store/cccccccccccccccccccccccccccccccc-self.drv"
	missingPath := "/nix/store/dddddddddddddddddddddddddddddddd-missing.drv"

	drvA := &Derivation{
		Path:      aPath,
		Name:      "cycle-a",
		Platform:  "x86_64-linux",
		Builder:   "/bin/sh",
		InputDrvs: map[string][]string{bPath: {"out"}, missingPath: {"out"}},
		InputSrcs: []string{"/nix/store/11111111111111111111111111111111-shared.nix"},
		Env:       map[string]string{"name": "cycle-a"},
	}
	drvB := &Derivation{
		Path:      bPath,
		Name:      "cycle-b",
		Platform:  "x86_64-linux",
		Builder:   "/bin/sh",
		InputDrvs: map[string][]string{aPath: {"out"}, cPath: {"out"}},
		InputSrcs: []string{"/nix/store/22222222222222222222222222222222-leaf.nix"},
		Env:       map[string]string{"name": "cycle-b"},
	}
	drvC := &Derivation{
		Path:      cPath,
		Name:      "self-loop",
		Platform:  "x86_64-linux",
		Builder:   "/bin/sh",
		InputDrvs: map[string][]string{cPath: {"out"}},
		Env:       map[string]string{"name": "self-loop"},
	}

	for _, d := range []*Derivation{drvA, drvB, drvC} {
		out := filepath.Join(tmp, filepath.Base(d.Path))
		if err := os.WriteFile(out, []byte(FormatATerm(d)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Test LoadClosure with cycle + self-loop + missing dependency.
	g, err := LoadClosure([]string{aPath + "!out"}, tmp)
	if err != nil {
		t.Fatalf("LoadClosure failed on cyclic graph: %v", err)
	}
	if g.TotalDrvs != 3 {
		t.Fatalf("expected 3 drvs, got %d", g.TotalDrvs)
	}
	if len(g.MissingDrvs) != 1 || g.MissingDrvs[0] != missingPath {
		t.Fatalf("expected 1 missing drv %q, got %v", missingPath, g.MissingDrvs)
	}

	// Test LoadDumpDir on pure cycle (every node has a parent -> root fallback must kick in).
	gDump, err := LoadDumpDir(tmp)
	if err != nil {
		t.Fatalf("LoadDumpDir failed on cyclic graph: %v", err)
	}
	if len(gDump.Roots) == 0 {
		t.Fatalf("expected fallback root on purely cyclic graph")
	}

	// Analyze + all formatters must terminate cleanly without panic or infinite loop.
	rep := Analyze(g, Options{SkipStoreSizes: true})
	if rep.Summary.TotalDrvs != 3 || rep.Summary.MissingDrvs != 1 {
		t.Fatalf("unexpected summary: %+v", rep.Summary)
	}
	if rep.Summary.CriticalPathDepth < 1 || rep.Summary.CriticalPathDepth > 3 {
		t.Fatalf("unexpected critical path depth on 3-node cyclic graph: %d", rep.Summary.CriticalPathDepth)
	}
	_ = FormatLLM(rep)
	if _, err := FormatJSON(rep); err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	if m := FormatMermaid(rep, 10); !strings.Contains(m, "flowchart LR") {
		t.Fatalf("unexpected Mermaid output: %q", m)
	}
	_ = FormatHTML(rep)

	// Missing root must return an error.
	if _, err := LoadClosure([]string{missingPath}, tmp); err == nil {
		t.Fatalf("expected error when root drv is missing")
	}
}

func TestAdversarialEmptyGraphsAndBlastRadiusEdgeCases(t *testing.T) {
	// Nil and empty graph resilience.
	for _, g := range []*DrvGraph{nil, {}, {Nodes: map[string]*Derivation{}}} {
		rep := Analyze(g, Options{SkipStoreSizes: true})
		if rep == nil || rep.Summary.TotalDrvs != 0 {
			t.Fatalf("unexpected empty graph report: %+v", rep)
		}
		br := SimulateBlastRadius(g, []string{"*.nix"})
		if br == nil || br.CombinedAffectedCount != 0 || br.CombinedImpactPct != 0 {
			t.Fatalf("unexpected empty blast radius: %+v", br)
		}
		_ = FormatLLM(rep)
		_ = FormatHTML(rep)
		_ = FormatMermaid(rep, 0)
		if _, err := FormatJSON(rep); err != nil {
			t.Fatalf("FormatJSON(empty) failed: %v", err)
		}
	}

	// Diamond graph for blast-radius edge cases.
	src1 := "/nix/store/11111111111111111111111111111111-flake.nix"
	src2 := "/nix/store/22222222222222222222222222222222-common.nix"
	leaf := "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-leaf.drv"
	mid1 := "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-mid1.drv"
	mid2 := "/nix/store/cccccccccccccccccccccccccccccccc-mid2.drv"
	root := "/nix/store/dddddddddddddddddddddddddddddddd-root.drv"

	g := &DrvGraph{
		Roots: []string{root},
		Nodes: map[string]*Derivation{
			leaf: {Path: leaf, Name: "leaf", InputSrcs: []string{src1, src1}}, // duplicate src in same drv!
			mid1: {Path: mid1, Name: "mid1", InputDrvs: map[string][]string{leaf: {"out"}}, InputSrcs: []string{src2}},
			mid2: {Path: mid2, Name: "mid2", InputDrvs: map[string][]string{leaf: {"out"}}},
			root: {Path: root, Name: "root", InputDrvs: map[string][]string{mid1: {"out"}, mid2: {"out"}}},
		},
		TotalDrvs: 4,
	}

	// 1. Empty slice returns ALL sources.
	brAll := SimulateBlastRadius(g, nil)
	if len(brAll.MatchedSources) != 2 || brAll.CombinedAffectedCount != 4 {
		t.Fatalf("nil patterns should match all 2 sources & 4 drvs, got %+v", brAll)
	}
	// Duplicate inputSrc entry in leaf must not double-count DirectCount.
	for _, ps := range brAll.PerSource {
		if ps.SourcePath == src1 && ps.DirectCount != 1 {
			t.Fatalf("expected deduplicated DirectCount=1 for %s, got %d", src1, ps.DirectCount)
		}
	}

	// 2. Empty / whitespace-only pattern strings should match nothing.
	brBlank := SimulateBlastRadius(g, []string{"", "   ", "\t"})
	if len(brBlank.MatchedSources) != 0 || brBlank.CombinedAffectedCount != 0 {
		t.Fatalf("blank patterns should match 0 sources, got %+v", brBlank)
	}

	// 3. Overlapping glob + exact + substring patterns must deduplicate both sources and affected drvs.
	brOverlap := SimulateBlastRadius(g, []string{"*.nix", "flake.nix", "common", "11111111111111111111111111111111-flake.nix"})
	if len(brOverlap.MatchedSources) != 2 {
		t.Fatalf("expected 2 deduplicated matched sources, got %v", brOverlap.MatchedSources)
	}
	if brOverlap.CombinedAffectedCount != 4 || brOverlap.CombinedImpactPct != 100.0 {
		t.Fatalf("expected deduplicated combined count 4 (100%%), got %d (%.1f%%)", brOverlap.CombinedAffectedCount, brOverlap.CombinedImpactPct)
	}

	// 4. Malformed glob syntax must not panic and should cleanly return 0 matches.
	brBadGlob := SimulateBlastRadius(g, []string{"[unclosed-bracket", "no-such-file-xyz"})
	if len(brBadGlob.MatchedSources) != 0 || brBadGlob.CombinedAffectedCount != 0 {
		t.Fatalf("expected 0 matches for unmatched/malformed patterns, got %+v", brBadGlob)
	}
}

func TestAdversarialFormatHTMLXSSInjection(t *testing.T) {
	xssName := `<script>alert(1)</script>" onmouseover="alert(2)" &<>`
	xssClose := `</script><img src=x onerror=alert(3)>`
	xssKey := `BAD_KEY"><script>alert(4)</script>`
	bigPayload := xssName + xssClose + strings.Repeat("A", 40*1024)

	drv1 := "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-" + xssName + ".drv"
	drv2 := "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-dup.drv"
	srcPath := "/nix/store/11111111111111111111111111111111-" + xssClose

	g := &DrvGraph{
		Roots: []string{drv1},
		Nodes: map[string]*Derivation{
			drv1: {
				Path:      drv1,
				Name:      xssName,
				RawSize:   len(bigPayload),
				InputDrvs: map[string][]string{drv2: {"out"}},
				InputSrcs: []string{srcPath},
				Env: map[string]string{
					"name":       xssName,
					xssKey:       bigPayload,
					"passAsFile": "text",
					"text":       xssClose + strings.Repeat("B", 100),
				},
			},
			drv2: {
				Path:      drv2,
				Name:      xssClose,
				RawSize:   2048,
				InputSrcs: []string{srcPath},
				Env: map[string]string{
					"name":       xssClose,
					"passAsFile": "text",
					"text":       xssClose + strings.Repeat("B", 100),
				},
			},
		},
		TotalDrvs:      2,
		TotalInputSrcs: 1,
		TotalRawBytes:  int64(len(bigPayload) + 2048),
	}

	rep := Analyze(g, Options{
		SkipStoreSizes:    true,
		OversizedEnvBytes: 1024,
		ChangedSources:    []string{xssClose},
	})
	rep.Evaluator = xssName
	rep.Timestamp = xssClose
	rep.Command = []string{"nix", xssName, xssClose}

	htmlOut := FormatHTML(rep)

	forbidden := []string{
		"<script>",
		"</script>",
		"<img src=x",
		`onmouseover="alert(2)"`,
	}
	for _, bad := range forbidden {
		if strings.Contains(htmlOut, bad) {
			t.Fatalf("XSS vulnerability: unescaped %q found in FormatHTML output", bad)
		}
	}
	if !strings.Contains(htmlOut, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("expected escaped script payload to be present in HTML report")
	}
	if !strings.Contains(htmlOut, fmt.Sprintf("&amp;&lt;&gt;")) {
		t.Fatalf("expected escaped &<> characters in HTML report")
	}
}
