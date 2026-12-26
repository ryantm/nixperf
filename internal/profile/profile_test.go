package profile

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestFlamegraphParsingAndBoundaryAttribution(t *testing.T) {
	folded := strings.Join([]string{
		"/repo/flake.nix:10:5:mkApp;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/lists.nix:42:3:foldl';/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/lists.nix:42:3:foldl';/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/lists.nix:42:3:foldl' 80",
		"/repo/modules/foo.nix:25:9:buildSet;/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-source/lib/attrsets.nix:100:1:recursiveUpdate 20",
	}, "\n")

	fg := ParseFlamegraph([]byte(folded), "/repo", 99, 10)
	if fg.TotalSamples != 100 {
		t.Fatalf("expected 100 samples, got %d", fg.TotalSamples)
	}
	if len(fg.UserHotspots) != 2 {
		t.Fatalf("expected 2 user hotspots, got %d: %+v", len(fg.UserHotspots), fg.UserHotspots)
	}
	if fg.UserHotspots[0].Display != "flake.nix:10:5:mkApp" || fg.UserHotspots[0].BoundarySamples != 80 {
		t.Fatalf("unexpected top user hotspot: %+v", fg.UserHotspots[0])
	}
	if !strings.Contains(fg.TopCallPaths[0].Path, "[x3]") {
		t.Fatalf("expected recursion collapse [x3] in call path, got %q", fg.TopCallPaths[0].Path)
	}
	if !strings.Contains(fg.TopCallPaths[0].Path, "<nixpkgs>/lib/lists.nix") {
		t.Fatalf("expected normalized store path in call path, got %q", fg.TopCallPaths[0].Path)
	}
}

func TestLiveProfileQuadraticVsOptimized(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH")
	}

	// Pathological quadratic `//` fold over 1200 keys
	badExpr := `let xs = builtins.genList (i: { "k${toString i}" = i; }) 1200; in builtins.length (builtins.attrNames (builtins.foldl' (acc: x: acc // x) {} xs))`
	// Optimized O(n) listToAttrs
	goodExpr := `let xs = builtins.genList (i: { name = "k${toString i}"; value = i; }) 1200; in builtins.length (builtins.attrNames (builtins.listToAttrs xs))`

	badRes, err := Run(context.Background(), Options{
		Expr:         badExpr,
		Freq:         99,
		AutoResample: true,
		TraceIFD:     true,
		TraceCalls:   true,
	})
	if err != nil {
		t.Fatalf("profile badExpr failed: %v", err)
	}
	if badRes.ExitCode != 0 {
		t.Fatalf("badExpr exited %d: %s", badRes.ExitCode, badRes.StderrPreview)
	}
	if badRes.NixStats == nil {
		t.Fatalf("expected NixStats to be populated")
	}
	if badRes.NixStats.NrOpUpdates < 500 || badRes.Derived.OpUpdateCopyRatio < 25 {
		t.Fatalf("expected high // copy ratio on quadratic fold, got updates=%d ratio=%.1f",
			badRes.NixStats.NrOpUpdates, badRes.Derived.OpUpdateCopyRatio)
	}
	if badRes.CallTrace == nil || badRes.CallTrace.TotalEvents == 0 {
		t.Errorf("expected CallTrace events when TraceCalls=true")
	}
	hasRT001 := false
	for _, an := range badRes.Anomalies {
		if an.Code == "RT001" {
			hasRT001 = true
		}
	}
	if !hasRT001 {
		t.Errorf("expected RT001 anomaly for quadratic // fold, got %+v", badRes.Anomalies)
	}

	goodRes, err := Run(context.Background(), Options{
		Expr:         goodExpr,
		Freq:         99,
		AutoResample: true,
		TraceIFD:     true,
	})
	if err != nil {
		t.Fatalf("profile goodExpr failed: %v", err)
	}
	if goodRes.NixStats.NrOpUpdateValuesCopied >= badRes.NixStats.NrOpUpdateValuesCopied {
		t.Errorf("expected optimized version to copy fewer values: bad=%d good=%d",
			badRes.NixStats.NrOpUpdateValuesCopied, goodRes.NixStats.NrOpUpdateValuesCopied)
	}
	t.Logf("Quadratic // copied %d values (%.2f MiB GC) vs listToAttrs copied %d values (%.2f MiB GC)",
		badRes.NixStats.NrOpUpdateValuesCopied, bytesToMiB(badRes.Derived.GCTotalBytes),
		goodRes.NixStats.NrOpUpdateValuesCopied, bytesToMiB(goodRes.Derived.GCTotalBytes))

	llmReport := FormatLLM(badRes)
	if !strings.Contains(llmReport, "RT001") || !strings.Contains(llmReport, AnomalyDocURL("RT001")) || !strings.Contains(llmReport, "Headline Metrics") {
		t.Errorf("unexpected LLM report output:\n%s", llmReport)
	}
}

func TestDetectAnomaliesRT011ToRT018(t *testing.T) {
	res := &ProfileResult{
		WallMs: 2000,
		Process: ProcessMetrics{
			UserCPUMs: 200,
			SysCPUMs:  200,
		},
		NixStats: &NixStats{
			NrLookups:       100_000,
			NrFunctionCalls: 1_000_000,
			NrPrimOpCalls:   50_000,
			Sets:            NixAllocBucket{Bytes: 40 * 1024 * 1024},
			Envs:            NixAllocBucket{Bytes: 40 * 1024 * 1024, Number: 600_000},
			Symbols:         NixAllocBucket{Bytes: 20 * 1024 * 1024, Number: 150_000},
			PrimOps: map[string]int64{
				"match":        4_000,
				"split":        2_000,
				"tryEval":      800,
				"deepSeq":      1_500,
				"elem":         15_000,
				"fetchTarball": 6,
			},
		},
		Derived: DerivedStats{
			StructuredBytesTotal: 100 * 1024 * 1024,
			TopAttributes: []HotAttrLookup{
				{Display: "lib.nix:12:5", Scope: "user", Count: 30_000},
			},
		},
	}
	anomalies := DetectAnomalies(res)
	got := make(map[string]bool)
	for _, a := range anomalies {
		got[a.Code] = true
		if a.DocsURL != AnomalyDocURL(a.Code) {
			t.Errorf("anomaly %s missing expected DocsURL, got %q", a.Code, a.DocsURL)
		}
	}
	for _, want := range []string{"RT011", "RT012", "RT013", "RT014", "RT015", "RT016", "RT017", "RT018"} {
		if !got[want] {
			t.Errorf("expected anomaly %s to trigger, got %+v", want, got)
		}
	}
}

func TestDetectAnomaliesRT019AndRT020(t *testing.T) {
	res := &ProfileResult{
		NixStats: &NixStats{
			Time:            NixTimeStats{CPU: 0.5},
			NrFibersSpawned: 8,
			MaxLiveFibers:   8,
			NrThunksAwaited: 2400,
			WaitingTime:     0.35,
		},
		Flamegraph: &FlamegraphSummary{
			TotalSamples: 100,
			TopCallPaths: []CallPathEntry{
				{
					Path:    "flake.nix:10:5:go -> <nixpkgs>/lib/lists.nix:42:3:foldr [x128]",
					Samples: 40,
					Pct:     40.0,
				},
			},
		},
	}
	anomalies := DetectAnomalies(res)
	got := make(map[string]Anomaly)
	for _, a := range anomalies {
		got[a.Code] = a
		if a.DocsURL != AnomalyDocURL(a.Code) {
			t.Errorf("anomaly %s missing expected DocsURL, got %q", a.Code, a.DocsURL)
		}
	}
	if _, ok := got["RT019"]; !ok {
		t.Errorf("expected RT019 to trigger on deep recursion [x128], got %+v", anomalies)
	}
	if got["RT019"].Severity != "high" {
		t.Errorf("expected RT019 severity high for [x128] at 40%%, got %q", got["RT019"].Severity)
	}
	if _, ok := got["RT020"]; !ok {
		t.Errorf("expected RT020 to trigger on fiber thunk contention, got %+v", anomalies)
	}
	if got["RT020"].Severity != "high" {
		t.Errorf("expected RT020 severity high for waitRatio 70%%, got %q", got["RT020"].Severity)
	}
}

func TestDetectAnomaliesRT021AndRT022(t *testing.T) {
	res := &ProfileResult{
		NixStats: &NixStats{
			PrimOps: map[string]int64{
				"derivationStrict": 1200,
				"sort":             3000,
				"compareVersions":  6000,
			},
		},
	}
	anomalies := DetectAnomalies(res)
	got := make(map[string]Anomaly)
	for _, a := range anomalies {
		got[a.Code] = a
		if a.DocsURL != AnomalyDocURL(a.Code) {
			t.Errorf("anomaly %s missing expected DocsURL, got %q", a.Code, a.DocsURL)
		}
	}
	if _, ok := got["RT021"]; !ok || got["RT021"].Severity != "high" {
		t.Errorf("expected high RT021 on derivationStrict=1200, got %+v", anomalies)
	}
	if _, ok := got["RT022"]; !ok || got["RT022"].Severity != "medium" {
		t.Errorf("expected medium RT022 on sort=3000/compareVersions=6000, got %+v", anomalies)
	}
}

func TestDetectAnomaliesRT023ToRT025(t *testing.T) {
	res := &ProfileResult{
		NixStats: &NixStats{
			PrimOps: map[string]int64{
				"toJSON":       1500,
				"path":         60,
				"filterSource": 10,
				"scopedImport": 8,
				"getFlake":     1,
			},
		},
	}
	anomalies := DetectAnomalies(res)
	got := make(map[string]Anomaly)
	for _, a := range anomalies {
		got[a.Code] = a
		if a.DocsURL != AnomalyDocURL(a.Code) {
			t.Errorf("anomaly %s missing expected DocsURL, got %q", a.Code, a.DocsURL)
		}
	}
	for _, code := range []string{"RT023", "RT024", "RT025"} {
		if _, ok := got[code]; !ok {
			t.Errorf("expected %s to trigger, got %+v", code, anomalies)
		}
	}
}

func TestDetectAnomaliesRT026ToRT028(t *testing.T) {
	res := &ProfileResult{
		NixStats: &NixStats{
			PrimOps: map[string]int64{
				"zipAttrsWith":    2500,
				"addErrorContext": 5500,
				"elemAt":          25000,
				"removeAttrs":     6000,
			},
		},
		Derived: DerivedStats{
			TopFunctions: []HotFunctionCall{
				{Name: "mkIf", Count: 19000},
			},
		},
	}
	anomalies := DetectAnomalies(res)
	got := make(map[string]Anomaly)
	for _, a := range anomalies {
		got[a.Code] = a
		if a.DocsURL != AnomalyDocURL(a.Code) {
			t.Errorf("anomaly %s missing expected DocsURL, got %q", a.Code, a.DocsURL)
		}
	}
	for _, code := range []string{"RT026", "RT027", "RT028"} {
		if _, ok := got[code]; !ok {
			t.Errorf("expected %s to trigger, got %+v", code, anomalies)
		}
	}
}

func TestCallGraphDominatorsAndMemoCandidates(t *testing.T) {
	// Diamond graph: root -> choke -> {branchA, branchB} -> sharedLeaf (80 samples)
	//                root -> other (20 samples)
	// `choke` strictly dominates branchA, branchB, AND sharedLeaf, so its RetainedPct must be 80%!
	folded := `/work/main.nix:1:1:choke;/work/a.nix:10:1:branchA;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-source/lib/foo.nix:5:1:sharedLeaf 50
/work/main.nix:1:1:choke;/work/b.nix:20:1:branchB;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-source/lib/foo.nix:5:1:sharedLeaf 30
/work/other.nix:1:1:other 20
`
	fg := ParseFlamegraph([]byte(folded), "/work", 99, 10)
	if len(fg.Dominators) == 0 {
		t.Fatalf("expected dominators to be computed")
	}
	foundChoke := false
	for _, dom := range fg.Dominators {
		if dom.Display == "main.nix:1:1:choke" {
			foundChoke = true
			if dom.RetainedPct < 79.9 || dom.RetainedPct > 80.1 {
				t.Errorf("expected choke RetainedPct=80.0%%, got %.1f%%", dom.RetainedPct)
			}
			if dom.DominatedSubs != 3 {
				t.Errorf("expected choke to dominate 3 subframes (branchA, branchB, sharedLeaf), got %d", dom.DominatedSubs)
			}
		}
	}
	if !foundChoke {
		t.Errorf("expected main.nix:1:1:choke in dominators, got %+v", fg.Dominators)
	}

	// Memoization ROI ranking
	res := &ProfileResult{
		WorkDir:    "/work",
		Flamegraph: fg,
		NixStats:   &NixStats{},
		Derived: DerivedStats{
			TopFunctions: []HotFunctionCall{
				{Display: "main.nix:1:1 (choke)", Scope: "user", File: "/work/main.nix", Line: 1, Name: "choke", Count: 5000},
			},
		},
	}
	memos := ComputeMemoizationCandidates(res, 5)
	if len(memos) != 1 || memos[0].Calls != 5000 {
		t.Fatalf("expected 1 memoization candidate with 5000 calls, got %+v", memos)
	}
}

func TestParseIetsStatsAndStoreEvents(t *testing.T) {
	sample := `warning: unknown setting 'eval-cores'
files=2 thunks=1 calls=57313 drvs=0 store_adds=1 arena_bytes=926320 arena_mapped=33554432 rss_kb=23424 compile=159.464µs ir_size=32
       thunk count=        2 bytes=         32 (0.0 MiB)
   thunk_app count=     1000 bytes=      16000 (0.0 MiB)
         env count=    57315 bytes=     917032 (0.9 MiB)
 list_concat count=      200 bytes=      40000 (0.0 MiB)
   attrs_upd count=       10 bytes=       1200 (0.0 MiB)
`
	ist, ns := ParseIetsStats([]byte(sample))
	if ist == nil || ns == nil {
		t.Fatalf("expected parsed iets stats and synthesized nix stats")
	}
	if ist.Calls != 57313 || ist.ArenaBytes != 926320 || ist.StoreAddCount != 1 {
		t.Fatalf("unexpected iets header stats: %+v", ist)
	}
	if ns.NrFunctionCalls != 57313 || ns.List.Concats != 200 || ns.NrOpUpdates != 10 {
		t.Fatalf("unexpected synthesized nix stats: %+v", ns)
	}
	if got := normalizeIetsFrameName("«__lessThan»"); got != "primop lessThan" {
		t.Errorf("expected primop lessThan, got %q", got)
	}
	if got := normalizeIetsFrameName("r«thunk»"); got != "r" {
		t.Errorf("expected r, got %q", got)
	}

	evRaw := `{"event":"store-add","path":"/nix/store/aaa-x","kind":"tree","size":4096,"from":"/repo/src","at":"default.nix:5:1"}
{"event":"store-add","path":"/nix/store/bbb-y","kind":"text","size":128,"from":"text","at":"default.nix:9:1"}
`
	adds, total := ParseIetsStoreEvents([]byte(evRaw))
	if len(adds) != 2 || total != 4224 || adds[0].Size != 4096 {
		t.Fatalf("unexpected store events: len=%d total=%d adds=%+v", len(adds), total, adds)
	}
}

func TestLiveProfileIetsBackend(t *testing.T) {
	if _, err := exec.LookPath("iets"); err != nil {
		t.Skip("iets not found on PATH")
	}
	res, err := Run(context.Background(), Options{
		Evaluator:    "iets",
		ProfileMode:  "alloc",
		Freq:         1000,
		Expr:         `let f = n: if n <= 1 then n else f (n - 1) + f (n - 2); in { r = f 20; p = builtins.toFile "nixperf-test" "hello"; }`,
		ExtraNixArgs: []string{"--strict"},
	})
	if err != nil {
		t.Fatalf("iets profile failed: %v", err)
	}
	if res.ExitCode != 0 || res.Evaluator != "iets" || res.IetsStats == nil {
		t.Fatalf("unexpected iets profile result: exit=%d eval=%q iets=%+v", res.ExitCode, res.Evaluator, res.IetsStats)
	}
	if res.IetsStats.Calls < 10000 || res.IetsStats.ArenaBytes == 0 || len(res.IetsStats.StoreAdds) != 1 {
		t.Fatalf("expected calls/arena/store-add telemetry, got %+v", res.IetsStats)
	}
	md := FormatLLM(res)
	if !strings.Contains(md, "Bump-Arena & Store-Add Telemetry") || !strings.Contains(md, "Store Additions") {
		t.Errorf("expected iets sections in markdown:\n%s", md)
	}
}
