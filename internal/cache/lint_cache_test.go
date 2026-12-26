package cache_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ryantm/nixperf/internal/cache"
	"github.com/ryantm/nixperf/internal/lint"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func backdateFile(t *testing.T, path string, age time.Duration) {
	t.Helper()
	past := time.Now().Add(-age)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

func TestDefaultCacheDir(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "/tmp/custom-xdg-cache")
	got := cache.DefaultCacheDir()
	want := filepath.Join("/tmp/custom-xdg-cache", "nixperf", "lint-v1")
	if got != want {
		t.Fatalf("DefaultCacheDir() = %q, want %q", got, want)
	}
}

func TestStoreStatAndContentFallbackAndCorruptRecovery(t *testing.T) {
	dir := t.TempDir()
	cacheDir := t.TempDir()
	fPath := filepath.Join(dir, "a.nix")
	content := "{ x = 1; }\n"
	writeTestFile(t, fPath, content)
	backdateFile(t, fPath, 2*time.Second)

	info, err := os.Stat(fPath)
	if err != nil {
		t.Fatal(err)
	}

	s1 := cache.Open[string](cacheDir, "opts-fp-1", []string{dir})
	if _, ok := s1.LookupStat(fPath, info, 0, 0); ok {
		t.Fatal("expected cold miss")
	}
	_, sum, ok := s1.LookupContent(fPath, info, []byte(content), 0, 0)
	if ok {
		t.Fatal("expected cold content miss")
	}
	s1.Put(fPath, info, sum, 0, 0, "payload-v1")
	if err := s1.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Re-open and verify fast stat hit.
	s2 := cache.Open[string](cacheDir, "opts-fp-1", []string{dir})
	got, ok := s2.LookupStat(fPath, info, 0, 0)
	if !ok || got != "payload-v1" {
		t.Fatalf("LookupStat = (%q, %v), want (payload-v1, true)", got, ok)
	}

	// Touch file (mtime changes, content identical): LookupStat misses, LookupContent hits!
	backdateFile(t, fPath, 1*time.Second)
	infoTouched, err := os.Stat(fPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.LookupStat(fPath, infoTouched, 0, 0); ok {
		t.Fatal("expected stat miss after touch")
	}
	got, _, ok = s2.LookupContent(fPath, infoTouched, []byte(content), 0, 0)
	if !ok || got != "payload-v1" {
		t.Fatalf("LookupContent after touch = (%q, %v), want (payload-v1, true)", got, ok)
	}
	if !s2.Dirty() {
		t.Fatal("expected store to be marked dirty after mtime refresh")
	}
	if err := s2.Save(); err != nil {
		t.Fatalf("Save after touch failed: %v", err)
	}

	// Corrupt the shard file on disk and verify graceful recovery.
	if err := os.WriteFile(s2.ShardPath(), []byte("not-valid-gob-garbage!!!"), 0o644); err != nil {
		t.Fatal(err)
	}
	s3 := cache.Open[string](cacheDir, "opts-fp-1", []string{dir})
	if s3.Len() != 0 {
		t.Fatalf("expected empty shard after corrupt recovery, got %d entries", s3.Len())
	}
	if _, ok := s3.LookupStat(fPath, infoTouched, 0, 0); ok {
		t.Fatal("expected miss after corrupt recovery")
	}
}

func TestCachedLintIdenticalToUncachedIncludingCrossFile(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()

	// Create a multi-file repo exercising:
	// - Single-file rule (PERF001)
	// - Cross-file PERF079 (repeated nixpkgs import across files)
	// - Cross-file PERF230 (repeated readFile/fromJSON on shared data.json)
	// - Cross-file PERF240 (exported quadratic fold helper called across files)
	// - Parse error file
	writeTestFile(t, filepath.Join(repo, "data.json"), `{"a": 1}`)
	writeTestFile(t, filepath.Join(repo, "step.nix"), `acc: x: acc ++ [ x ]
`)
	writeTestFile(t, filepath.Join(repo, "a.nix"), `let
  pkgs = import <nixpkgs> {};
  d = builtins.fromJSON (builtins.readFile ./data.json);
  step = import ./step.nix;
  bad = builtins.foldl' (acc: x: acc ++ [ x ]) [] [ 1 2 3 ];
  cross = builtins.foldl' step [] [ 1 2 3 ];
in { inherit pkgs d bad cross; }
`)
	writeTestFile(t, filepath.Join(repo, "b.nix"), `let
  pkgs = import <nixpkgs> {};
  d = builtins.fromJSON (builtins.readFile ./data.json);
in { inherit pkgs d; }
`)
	writeTestFile(t, filepath.Join(repo, "broken.nix"), `{ a = ; }
`)

	// Backdate files so warm run uses fast stat path.
	for _, name := range []string{"step.nix", "a.nix", "b.nix", "broken.nix"} {
		backdateFile(t, filepath.Join(repo, name), 2*time.Second)
	}

	uncached, err := lint.RunPaths([]string{repo}, lint.RunOptions{
		UseCache: false,
	})
	if err != nil {
		t.Fatalf("uncached RunPaths: %v", err)
	}

	// Verify our fixture actually triggers cross-file PERF079, PERF230, PERF240 and single-file PERF001.
	seenRules := make(map[string]bool)
	for _, d := range uncached.Diagnostics {
		seenRules[d.RuleID] = true
	}
	for _, wantRule := range []string{"PERF001", "PERF079", "PERF230", "PERF240"} {
		if !seenRules[wantRule] {
			t.Fatalf("fixture did not trigger %s; got rules: %v", wantRule, seenRules)
		}
	}
	if uncached.ParseErrors == 0 {
		t.Fatal("fixture expected at least one parse error from broken.nix")
	}

	// Cold cached run.
	cold, err := lint.RunPaths([]string{repo}, lint.RunOptions{
		UseCache: true,
		CacheDir: cacheDir,
	})
	if err != nil {
		t.Fatalf("cold cached RunPaths: %v", err)
	}
	if cold.CacheHits != 0 {
		t.Fatalf("cold CacheHits = %d, want 0", cold.CacheHits)
	}

	// Verify only a single shard file was written to cacheDir.
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("ReadDir(cacheDir): %v", err)
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".gob") {
		t.Fatalf("expected exactly 1 .gob shard in cacheDir, got %d entries", len(entries))
	}

	// Warm cached run.
	warm, err := lint.RunPaths([]string{repo}, lint.RunOptions{
		UseCache: true,
		CacheDir: cacheDir,
	})
	if err != nil {
		t.Fatalf("warm cached RunPaths: %v", err)
	}
	if warm.CacheHits != warm.FilesScanned {
		t.Fatalf("warm CacheHits = %d, want %d (FilesScanned)", warm.CacheHits, warm.FilesScanned)
	}
	if warm.ParseErrors != uncached.ParseErrors {
		t.Fatalf("warm ParseErrors = %d, want %d", warm.ParseErrors, uncached.ParseErrors)
	}
	if warm.BytesScanned != uncached.BytesScanned {
		t.Fatalf("warm BytesScanned = %d, want %d", warm.BytesScanned, uncached.BytesScanned)
	}

	// Byte-for-byte identical JSON diagnostics comparison.
	uncachedJSON, _ := json.Marshal(uncached.Diagnostics)
	coldJSON, _ := json.Marshal(cold.Diagnostics)
	warmJSON, _ := json.Marshal(warm.Diagnostics)
	if string(coldJSON) != string(uncachedJSON) {
		t.Fatalf("cold diagnostics differ from uncached:\ncold:     %s\nuncached: %s", coldJSON, uncachedJSON)
	}
	if string(warmJSON) != string(uncachedJSON) {
		t.Fatalf("warm diagnostics differ from uncached:\nwarm:     %s\nuncached: %s", warmJSON, uncachedJSON)
	}
	if !reflect.DeepEqual(warm.Diagnostics, uncached.Diagnostics) {
		t.Fatal("warm.Diagnostics not DeepEqual to uncached.Diagnostics")
	}

	// Edit one file (b.nix) to remove its duplicate nixpkgs & data.json read:
	// only b.nix should miss cache, and cross-file PERF079/PERF230 should disappear!
	writeTestFile(t, filepath.Join(repo, "b.nix"), `{ ok = 42; }
`)
	afterEdit, err := lint.RunPaths([]string{repo}, lint.RunOptions{
		UseCache: true,
		CacheDir: cacheDir,
	})
	if err != nil {
		t.Fatalf("afterEdit RunPaths: %v", err)
	}
	if afterEdit.CacheHits != afterEdit.FilesScanned-1 {
		t.Fatalf("afterEdit CacheHits = %d, want %d", afterEdit.CacheHits, afterEdit.FilesScanned-1)
	}
	uncachedAfterEdit, err := lint.RunPaths([]string{repo}, lint.RunOptions{UseCache: false})
	if err != nil {
		t.Fatalf("uncachedAfterEdit: %v", err)
	}
	afterEditJSON, _ := json.Marshal(afterEdit.Diagnostics)
	uncachedAfterEditJSON, _ := json.Marshal(uncachedAfterEdit.Diagnostics)
	if string(afterEditJSON) != string(uncachedAfterEditJSON) {
		t.Fatalf("afterEdit diagnostics differ from uncached:\ncached:   %s\nuncached: %s", afterEditJSON, uncachedAfterEditJSON)
	}
}

func TestCacheInvalidationOnOptionsChangeAndSameSizeEdit(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()

	file := filepath.Join(repo, "main.nix")
	writeTestFile(t, file, `builtins.foldl' (acc: x: acc ++ [ x ]) [] [ 1 2 ]
`)

	// Run with default options (PERF001 enabled).
	r1, err := lint.RunPaths([]string{repo}, lint.RunOptions{
		UseCache: true,
		CacheDir: cacheDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(r1.Diagnostics) == 0 {
		t.Fatal("expected PERF001 diagnostic")
	}

	// Run with DisabledRules={"PERF001": true} -> must invalidate (different shard key) and emit 0 PERF001.
	r2, err := lint.RunPaths([]string{repo}, lint.RunOptions{
		UseCache: true,
		CacheDir: cacheDir,
		Lint: lint.Options{
			DisabledRules: map[string]bool{"PERF001": true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r2.CacheHits != 0 {
		t.Fatalf("expected 0 cache hits after DisabledRules change, got %d", r2.CacheHits)
	}
	for _, d := range r2.Diagnostics {
		if d.RuleID == "PERF001" {
			t.Fatal("PERF001 should be disabled")
		}
	}

	// Run with MinSeverity=SeverityError vs SeverityWarning -> must invalidate.
	r3, err := lint.RunPaths([]string{repo}, lint.RunOptions{
		UseCache: true,
		CacheDir: cacheDir,
		Lint: lint.Options{
			MinSeverity: lint.SeverityError,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r3.CacheHits != 0 {
		t.Fatalf("expected 0 cache hits after MinSeverity change, got %d", r3.CacheHits)
	}

	// Same-size rapid edit test (racy-stat guard):
	// Overwrite with exact same byte count immediately after caching.
	orig := `builtins.foldl' (acc: x: acc ++ [ x ]) [] [ 1 2 ]` + "\n"
	clean := `builtins.map    (x: x                )    [ 1 2 ]` + "\n"
	if len(orig) != len(clean) {
		t.Fatalf("test setup bug: len(orig)=%d != len(clean)=%d", len(orig), len(clean))
	}
	writeTestFile(t, file, orig)
	_, err = lint.RunPaths([]string{repo}, lint.RunOptions{UseCache: true, CacheDir: cacheDir})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, file, clean)
	rAfter, err := lint.RunPaths([]string{repo}, lint.RunOptions{UseCache: true, CacheDir: cacheDir})
	if err != nil {
		t.Fatal(err)
	}
	if rAfter.CacheHits != 0 {
		t.Fatalf("expected cache miss on rapid same-size edit, got CacheHits=%d", rAfter.CacheHits)
	}
	for _, d := range rAfter.Diagnostics {
		if d.RuleID == "PERF001" {
			t.Fatal("stale PERF001 diagnostic returned after rapid same-size edit")
		}
	}
}

func TestCorruptedCacheRecoveryInRunPaths(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()
	writeTestFile(t, filepath.Join(repo, "a.nix"), `builtins.foldl' (acc: x: acc ++ [ x ]) [] [ 1 ]
`)

	r1, err := lint.RunPaths([]string{repo}, lint.RunOptions{UseCache: true, CacheDir: cacheDir})
	if err != nil {
		t.Fatal(err)
	}

	// Corrupt every shard file in cacheDir.
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.WriteFile(filepath.Join(cacheDir, e.Name()), []byte{0xff, 0x00, 0xde, 0xad}, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	r2, err := lint.RunPaths([]string{repo}, lint.RunOptions{UseCache: true, CacheDir: cacheDir})
	if err != nil {
		t.Fatalf("RunPaths should recover from corrupt cache, got error: %v", err)
	}
	if r2.CacheHits != 0 {
		t.Fatalf("expected 0 cache hits on corrupted shard, got %d", r2.CacheHits)
	}
	if !reflect.DeepEqual(r1.Diagnostics, r2.Diagnostics) {
		t.Fatal("diagnostics after corrupt cache recovery differ")
	}
}

func TestWatchPathsDetectsEditAndExitsCleanly(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()

	aPath := filepath.Join(repo, "a.nix")
	bPath := filepath.Join(repo, "b.nix")
	writeTestFile(t, aPath, "{ ok = 1; }\n")
	writeTestFile(t, bPath, "{ ok = 2; }\n")
	backdateFile(t, aPath, 2*time.Second)
	backdateFile(t, bPath, 2*time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type event struct {
		changed []string
		res     *lint.RunResult
	}
	eventsCh := make(chan event, 16)
	var mu sync.Mutex
	var events []event

	errCh := make(chan error, 1)
	go func() {
		errCh <- lint.WatchPaths(ctx, []string{repo}, lint.RunOptions{
			CacheDir: cacheDir,
		}, 15*time.Millisecond, func(changed []string, res *lint.RunResult) {
			cp := append([]string(nil), changed...)
			ev := event{changed: cp, res: res}
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			eventsCh <- ev
		})
	}()

	// Wait for initial scan.
	select {
	case ev := <-eventsCh:
		if ev.res.FilesScanned != 2 {
			t.Fatalf("initial FilesScanned = %d, want 2", ev.res.FilesScanned)
		}
		if len(ev.res.Diagnostics) != 0 {
			t.Fatalf("expected 0 initial diagnostics, got %d", len(ev.res.Diagnostics))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial WatchPaths callback")
	}

	// Edit a.nix to introduce PERF001.
	writeTestFile(t, aPath, "builtins.foldl' (acc: x: acc ++ [ x ]) [] [ 1 2 3 ]\n")

	select {
	case ev := <-eventsCh:
		if len(ev.changed) != 1 || ev.changed[0] != aPath {
			t.Fatalf("changed = %v, want [%s]", ev.changed, aPath)
		}
		if ev.res.CacheHits != 1 {
			t.Fatalf("expected 1 cache hit for unchanged b.nix, got %d", ev.res.CacheHits)
		}
		foundPerf001 := false
		for _, d := range ev.res.Diagnostics {
			if d.RuleID == "PERF001" && d.File == aPath {
				foundPerf001 = true
			}
		}
		if !foundPerf001 {
			t.Fatalf("expected PERF001 on %s after edit, got %+v", aPath, ev.res.Diagnostics)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for WatchPaths edit callback")
	}

	// Cancel context and verify clean exit.
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("WatchPaths returned error on ctx cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for WatchPaths to exit after ctx cancel")
	}
}

func TestCacheBypassedWhenFixOrDryRunEnabled(t *testing.T) {
	repo := t.TempDir()
	cacheDir := t.TempDir()
	fPath := filepath.Join(repo, "a.nix")
	writeTestFile(t, fPath, "builtins.foldl' (acc: x: acc ++ [ x ]) [] [ 1 2 ]\n")
	backdateFile(t, fPath, 2*time.Second)

	// Populate cache first.
	_, err := lint.RunPaths([]string{repo}, lint.RunOptions{UseCache: true, CacheDir: cacheDir})
	if err != nil {
		t.Fatal(err)
	}

	// FixDryRun with UseCache=true must bypass cache and produce a diff.
	dry, err := lint.RunPaths([]string{repo}, lint.RunOptions{
		UseCache:  true,
		CacheDir:  cacheDir,
		FixDryRun: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if dry.CacheHits != 0 {
		t.Fatalf("expected CacheHits=0 with FixDryRun=true, got %d", dry.CacheHits)
	}
	if dry.AppliedFixes == 0 || len(dry.Diffs) == 0 {
		t.Fatalf("expected FixDryRun to compute fixes/diffs, got applied=%d diffs=%d", dry.AppliedFixes, len(dry.Diffs))
	}
}

func TestBenchmarkNixpkgsColdVsWarm(t *testing.T) {
	if os.Getenv("NIXPERF_BENCH_NIXPKGS") != "1" {
		t.Skip("set NIXPERF_BENCH_NIXPKGS=1 to run the 45,995-file nixpkgs cold vs warm benchmark")
	}
	nixpkgsDir := "/home/ryantm/p/nixpkgs"
	if _, err := os.Stat(nixpkgsDir); err != nil {
		t.Skipf("nixpkgs not found at %s: %v", nixpkgsDir, err)
	}
	cacheDir := t.TempDir()

	// Uncached baseline.
	t0 := time.Now()
	uncached, err := lint.RunPaths([]string{nixpkgsDir}, lint.RunOptions{
		UseCache: false,
	})
	uncachedDur := time.Since(t0)
	if err != nil {
		t.Fatalf("uncached nixpkgs: %v", err)
	}

	// Cold cached run (populates single gob shard).
	t1 := time.Now()
	cold, err := lint.RunPaths([]string{nixpkgsDir}, lint.RunOptions{
		UseCache: true,
		CacheDir: cacheDir,
	})
	coldDur := time.Since(t1)
	if err != nil {
		t.Fatalf("cold cached nixpkgs: %v", err)
	}

	// Warm cached run (reads single gob shard, stat-hits all unchanged files).
	t2 := time.Now()
	warm, err := lint.RunPaths([]string{nixpkgsDir}, lint.RunOptions{
		UseCache: true,
		CacheDir: cacheDir,
	})
	warmDur := time.Since(t2)
	if err != nil {
		t.Fatalf("warm cached nixpkgs: %v", err)
	}

	// Verify 100% identical diagnostics across uncached, cold, and warm!
	if warm.CacheHits != warm.FilesScanned {
		t.Fatalf("warm CacheHits = %d, want %d", warm.CacheHits, warm.FilesScanned)
	}
	if len(warm.Diagnostics) != len(uncached.Diagnostics) {
		t.Fatalf("warm diagnostics len=%d != uncached len=%d", len(warm.Diagnostics), len(uncached.Diagnostics))
	}
	if !reflect.DeepEqual(warm.Diagnostics, uncached.Diagnostics) {
		t.Fatal("warm nixpkgs diagnostics differ from uncached!")
	}
	if !reflect.DeepEqual(cold.Diagnostics, uncached.Diagnostics) {
		t.Fatal("cold nixpkgs diagnostics differ from uncached!")
	}

	entries, _ := os.ReadDir(cacheDir)
	var shardBytes int64
	if len(entries) == 1 {
		if fi, err := entries[0].Info(); err == nil {
			shardBytes = fi.Size()
		}
	}

	speedupCold := float64(coldDur) / float64(warmDur)
	speedupUncached := float64(uncachedDur) / float64(warmDur)
	t.Logf("nixpkgs benchmark: files=%d bytes=%d diagnostics=%d parse_errors=%d",
		warm.FilesScanned, warm.BytesScanned, len(warm.Diagnostics), warm.ParseErrors)
	t.Logf("  uncached: %v (%d ms)", uncachedDur.Round(time.Millisecond), uncachedDur.Milliseconds())
	t.Logf("  cold:     %v (%d ms) [cache_hits=%d, shard_files=%d, shard_size=%.2f MiB]",
		coldDur.Round(time.Millisecond), coldDur.Milliseconds(), cold.CacheHits, len(entries), float64(shardBytes)/(1024*1024))
	t.Logf("  warm:     %v (%d ms) [cache_hits=%d/%d, speedup=%.2fx vs cold, %.2fx vs uncached]",
		warmDur.Round(time.Millisecond), warmDur.Milliseconds(), warm.CacheHits, warm.FilesScanned, speedupCold, speedupUncached)
}
