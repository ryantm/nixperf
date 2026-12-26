package cache_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ryantm/nixperf/internal/cache"
	"github.com/ryantm/nixperf/internal/lint"
)

func TestAdversarialCorruptedTruncatedAndWrongSchemaShards(t *testing.T) {
	type payloadA struct {
		Count int
		Tags  []string
	}
	type wrongSchema struct {
		SchemaVersion      int
		OptionsFingerprint string
		RootFingerprint    string
		SavedAtUnixNano    int64
		Entries            map[string]struct {
			Path    string
			Payload map[int]float64 // incompatible payload type
		}
	}

	rootDir := t.TempDir()
	roots := []string{rootDir}
	optFP := "opt-fp-adversarial"

	// Create a valid shard first so we can generate truncated variants.
	seedCacheDir := t.TempDir()
	seedStore := cache.Open[payloadA](seedCacheDir, optFP, roots)
	sampleFile := filepath.Join(rootDir, "sample.nix")
	writeTestFile(t, sampleFile, "{ a = 1; }\n")
	info, err := os.Stat(sampleFile)
	if err != nil {
		t.Fatal(err)
	}
	seedStore.Put(sampleFile, info, sha256.Sum256([]byte("{ a = 1; }\n")), 0, 0, payloadA{Count: 42, Tags: []string{"ok"}})
	if err := seedStore.Save(); err != nil {
		t.Fatalf("seed Save failed: %v", err)
	}
	validBytes, err := os.ReadFile(seedStore.ShardPath())
	if err != nil {
		t.Fatal(err)
	}

	// Build wrong-schema gob bytes.
	var wrongBuf bytes.Buffer
	if err := gob.NewEncoder(&wrongBuf).Encode(wrongSchema{
		SchemaVersion:      cache.CacheSchemaVersion,
		OptionsFingerprint: optFP,
		RootFingerprint:    cache.RootFingerprint(roots),
		SavedAtUnixNano:    time.Now().UnixNano(),
		Entries: map[string]struct {
			Path    string
			Payload map[int]float64
		}{
			sampleFile: {Path: sampleFile, Payload: map[int]float64{1: 3.14}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Build future schema version gob bytes.
	var futureBuf bytes.Buffer
	if err := gob.NewEncoder(&futureBuf).Encode(cache.Shard[payloadA]{
		SchemaVersion:      cache.CacheSchemaVersion + 99,
		OptionsFingerprint: optFP,
		RootFingerprint:    cache.RootFingerprint(roots),
		SavedAtUnixNano:    time.Now().UnixNano(),
		Entries:            map[string]cache.Entry[payloadA]{},
	}); err != nil {
		t.Fatal(err)
	}

	corruptCases := []struct {
		name string
		data []byte
	}{
		{"empty_file", []byte{}},
		{"random_garbage", []byte("not-a-gob-file-\x00\xff\xfe\xfd\x80\x81")},
		{"truncated_half", validBytes[:len(validBytes)/2]},
		{"truncated_1_byte", validBytes[:1]},
		{"truncated_minus_2", validBytes[:len(validBytes)-2]},
		{"wrong_gob_schema_type", wrongBuf.Bytes()},
		{"wrong_schema_version", futureBuf.Bytes()},
	}

	for _, tc := range corruptCases {
		t.Run(tc.name, func(t *testing.T) {
			cdir := t.TempDir()
			shardPath := filepath.Join(cdir, cache.ShardFilename(cache.CacheSchemaVersion, optFP, cache.RootFingerprint(roots)))
			if err := os.WriteFile(shardPath, tc.data, 0o644); err != nil {
				t.Fatal(err)
			}

			// Open must NEVER panic and must recover cleanly with an empty dirty shard.
			st := cache.Open[payloadA](cdir, optFP, roots)
			if st.Len() != 0 {
				t.Fatalf("expected 0 entries after corrupt shard recovery, got %d", st.Len())
			}
			if !st.Dirty() {
				t.Fatalf("expected dirty=true after discarding corrupt shard")
			}

			// Subsequent Put + Save must overwrite the corrupted shard cleanly.
			st.Put(sampleFile, info, sha256.Sum256([]byte("{ a = 1; }\n")), 0, 0, payloadA{Count: 7})
			if err := st.Save(); err != nil {
				t.Fatalf("Save after recovery failed: %v", err)
			}
			reopened := cache.Open[payloadA](cdir, optFP, roots)
			if reopened.Len() != 1 {
				t.Fatalf("expected 1 entry after rewrite, got %d", reopened.Len())
			}
		})
	}
}

func TestAdversarialConcurrentOpenLookupPutSaveRace(t *testing.T) {
	cdir := t.TempDir()
	workDir := t.TempDir()
	roots := []string{workDir}
	optFP := "race-stress"

	const numFiles = 12
	filePaths := make([]string, numFiles)
	fileInfos := make([]os.FileInfo, numFiles)
	fileBytes := make([][]byte, numFiles)
	fileHashes := make([][32]byte, numFiles)

	for i := 0; i < numFiles; i++ {
		p := filepath.Join(workDir, fmt.Sprintf("f%d.nix", i))
		content := fmt.Sprintf("{ v = %d; }\n", i)
		writeTestFile(t, p, content)
		backdateFile(t, p, 2*time.Second)
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		filePaths[i] = p
		fileInfos[i] = fi
		fileBytes[i] = []byte(content)
		fileHashes[i] = sha256.Sum256(fileBytes[i])
	}

	sharedStore := cache.Open[int](cdir, optFP, roots)

	const goroutines = 12
	const iters = 40
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for g := 0; g < goroutines; g++ {
		go func(gid int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				idx := (gid + i) % numFiles
				p := filePaths[idx]
				fi := fileInfos[idx]

				switch i % 5 {
				case 0:
					sharedStore.Put(p, fi, fileHashes[idx], 0, 0, idx)
				case 1:
					_, _ = sharedStore.LookupStat(p, fi, 0, 0)
				case 2:
					_, _, _ = sharedStore.LookupContent(p, fi, fileBytes[idx], 0, 0)
				case 3:
					_ = sharedStore.Save()
				case 4:
					// Independent Open + Save racing on the same shard path on disk.
					local := cache.Open[int](cdir, optFP, roots)
					_, _ = local.LookupStat(p, fi, 0, 0)
					local.Put(p, fi, fileHashes[idx], 0, 0, idx)
					_ = local.Save()
				}
			}
		}(g)
	}
	wg.Wait()

	// Final save and reopen must yield a valid shard with intact entries.
	if err := sharedStore.Save(); err != nil {
		t.Fatalf("final Save failed: %v", err)
	}
	final := cache.Open[int](cdir, optFP, roots)
	if final.Len() == 0 {
		t.Fatalf("expected populated shard after concurrent stress")
	}
}

func TestAdversarialRapidSameSizeSameMtimeRewrites(t *testing.T) {
	cdir := t.TempDir()
	workDir := t.TempDir()
	f := filepath.Join(workDir, "rapid.nix")

	// Two expressions of IDENTICAL byte length, one with PERF001 (foldl' ++), one clean.
	bad := "xs: builtins.foldl' (a: x: a ++ [x]) [] xs\n"
	good := "xs: builtins.map (x: x + 1) xs            \n"
	if len(bad) != len(good) {
		t.Fatalf("test setup error: len(bad)=%d != len(good)=%d", len(bad), len(good))
	}

	writeTestFile(t, f, bad)
	fi0, err := os.Stat(f)
	if err != nil {
		t.Fatal(err)
	}
	origMod := fi0.ModTime()

	opts := lint.RunOptions{UseCache: true, CacheDir: cdir, Workers: 2}
	res1, err := lint.RunPaths([]string{workDir}, opts)
	if err != nil {
		t.Fatalf("run 1 failed: %v", err)
	}
	if len(res1.Diagnostics) == 0 {
		t.Fatalf("expected diagnostic on bad input")
	}

	// Immediately rewrite with identical length AND explicitly restore identical mtime
	// within the 25ms racy-stat window!
	writeTestFile(t, f, good)
	if err := os.Chtimes(f, origMod, origMod); err != nil {
		t.Fatal(err)
	}

	res2, err := lint.RunPaths([]string{workDir}, opts)
	if err != nil {
		t.Fatalf("run 2 failed: %v", err)
	}
	if len(res2.Diagnostics) != 0 {
		t.Fatalf("stale cache hit on rapid same-size same-mtime rewrite! got diags: %+v", res2.Diagnostics)
	}
}

func TestAdversarialPermissionDeniedCacheDirFallback(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod permission-denied test requires non-root unix")
	}

	workDir := t.TempDir()
	f := filepath.Join(workDir, "a.nix")
	writeTestFile(t, f, "xs: builtins.foldl' (acc: x: acc ++ [x]) [] xs\n")

	// Case 1: Read-only directory (0500) where temp file creation fails.
	roDir := filepath.Join(t.TempDir(), "readonly-cache")
	if err := os.MkdirAll(roDir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(roDir, 0o700)

	// Direct Store.Save should return an error (not panic).
	st := cache.Open[string](roDir, "fp", []string{workDir})
	fi, _ := os.Stat(f)
	st.Put(f, fi, sha256.Sum256([]byte("x")), 0, 0, "v")
	if err := st.Save(); err == nil {
		t.Fatalf("expected Save error on read-only cache dir")
	}

	// lint.RunPaths must gracefully fall back and still return accurate diagnostics.
	res, err := lint.RunPaths([]string{workDir}, lint.RunOptions{
		UseCache: true,
		CacheDir: roDir,
		Workers:  2,
	})
	if err != nil {
		t.Fatalf("RunPaths should gracefully handle read-only cache dir, got err: %v", err)
	}
	if res.FilesScanned != 1 || len(res.Diagnostics) == 0 {
		t.Fatalf("expected full lint results despite read-only cache dir, got %+v", res)
	}

	// Case 2: CacheDir path points beneath a regular file (impossible to MkdirAll).
	blockerFile := filepath.Join(t.TempDir(), "not-a-dir")
	writeTestFile(t, blockerFile, "file")
	badCacheDir := filepath.Join(blockerFile, "subdir")
	res2, err := lint.RunPaths([]string{workDir}, lint.RunOptions{
		UseCache: true,
		CacheDir: badCacheDir,
		Workers:  2,
	})
	if err != nil {
		t.Fatalf("RunPaths should gracefully handle invalid cache path, got err: %v", err)
	}
	if res2.FilesScanned != 1 || len(res2.Diagnostics) == 0 {
		t.Fatalf("expected full lint results despite invalid cache path, got %+v", res2)
	}
}

func TestAdversarialWatchPathsRapidBurstAndCleanCancelRace(t *testing.T) {
	workDir := t.TempDir()
	cdir := t.TempDir()
	f1 := filepath.Join(workDir, "one.nix")
	f2 := filepath.Join(workDir, "two.nix")
	writeTestFile(t, f1, "{ a = 1; }\n")
	writeTestFile(t, f2, "{ b = 2; }\n")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var updates atomic.Int64
	initialDone := make(chan struct{})
	var initOnce sync.Once

	errCh := make(chan error, 1)
	go func() {
		errCh <- lint.WatchPaths(
			ctx,
			[]string{workDir},
			lint.RunOptions{UseCache: true, CacheDir: cdir, Workers: 2},
			15*time.Millisecond,
			func(changed []string, res *lint.RunResult) {
				updates.Add(1)
				initOnce.Do(func() { close(initialDone) })
			},
		)
	}()

	select {
	case <-initialDone:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatalf("WatchPaths did not emit initial update")
	}

	// Rapid burst of edits, additions, and deletions while watcher polls.
	for i := 0; i < 12; i++ {
		if i%2 == 0 {
			writeTestFile(t, f1, fmt.Sprintf("xs: builtins.foldl' (a: x: a ++ [x]) [] xs # %d\n", i))
		} else {
			writeTestFile(t, f1, fmt.Sprintf("{ clean = %d; }\n", i))
		}
		tmpNix := filepath.Join(workDir, fmt.Sprintf("ephemeral_%d.nix", i))
		writeTestFile(t, tmpNix, "{ e = 1; }\n")
		if i > 0 {
			_ = os.Remove(filepath.Join(workDir, fmt.Sprintf("ephemeral_%d.nix", i-1)))
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Wait briefly for at least one post-initial update to be processed.
	deadline := time.Now().Add(2 * time.Second)
	for updates.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if updates.Load() < 2 {
		cancel()
		t.Fatalf("expected WatchPaths to observe rapid edit burst, got only %d update(s)", updates.Load())
	}

	// Cancel context and verify clean, fast, race-free exit returning nil.
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("WatchPaths returned non-nil error on ctx cancel: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("WatchPaths failed to exit cleanly after ctx.Cancel()")
	}
}
