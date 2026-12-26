// Package cache provides a content-addressed, crash-safe incremental disk cache
// for nixperf lint runs.
//
// Each workspace root and lint options fingerprint maps to a single compact
// gob-encoded shard file rather than one file per source file, avoiding tens of
// thousands of open() syscalls on large repositories such as nixpkgs.
package cache

import (
	"bufio"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// CacheSchemaVersion is incremented whenever the on-disk shard format or
// cached payload semantics change in a backwards-incompatible way.
const CacheSchemaVersion = 1

// racyStatWindow guards against coarse filesystem mtime granularity (typically
// 1-4ms on Linux): if a file's mtime is within this window of when the shard
// was saved, LookupStat declines the fast stat-only path so the caller verifies
// ContentSHA256 instead.
const racyStatWindow = int64(25 * time.Millisecond)

// Entry stores validation metadata and a typed cached payload for a single file.
type Entry[T any] struct {
	Path             string
	MtimeUnixNano    int64
	Size             int64
	ContentSHA256    [32]byte
	AuxMtimeUnixNano int64 // optional auxiliary file mtime (e.g. sibling flake.lock)
	AuxSize          int64 // optional auxiliary file size (e.g. sibling flake.lock)
	Payload          T
}

// Shard is a single compact on-disk index storing all cached file entries for a
// (SchemaVersion, OptionsFingerprint, RootFingerprint) tuple.
type Shard[T any] struct {
	SchemaVersion      int
	OptionsFingerprint string
	RootFingerprint    string
	SavedAtUnixNano    int64
	Entries            map[string]Entry[T]
}

// Store manages an in-memory shard backed by an atomic on-disk gob file.
// It is safe for concurrent use by worker goroutines.
type Store[T any] struct {
	mu                 sync.RWMutex
	dir                string
	shardPath          string
	schemaVersion      int
	optionsFingerprint string
	rootFingerprint    string
	shard              *Shard[T]
	dirty              bool
}

// DefaultCacheDir returns the default disk cache directory:
// $XDG_CACHE_HOME/nixperf/lint-v1 or ~/.cache/nixperf/lint-v1.
func DefaultCacheDir() string {
	if xdg := os.Getenv("XDG_CACHE_HOME"); xdg != "" {
		return filepath.Join(xdg, "nixperf", fmt.Sprintf("lint-v%d", CacheSchemaVersion))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".cache", "nixperf", fmt.Sprintf("lint-v%d", CacheSchemaVersion))
	}
	return filepath.Join(os.TempDir(), "nixperf", fmt.Sprintf("lint-v%d", CacheSchemaVersion))
}

// RootFingerprint computes a deterministic hex fingerprint for a set of root paths.
func RootFingerprint(paths []string) string {
	norm := make([]string, 0, len(paths))
	for _, p := range paths {
		c := filepath.Clean(p)
		if abs, err := filepath.Abs(c); err == nil {
			c = abs
		}
		norm = append(norm, c)
	}
	sort.Strings(norm)
	h := sha256.New()
	for _, p := range norm {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ShardFilename returns the deterministic shard filename for a cache key tuple.
func ShardFilename(schemaVersion int, optionsFingerprint, rootFingerprint string) string {
	h := sha256.New()
	fmt.Fprintf(h, "v%d\x00%s\x00%s", schemaVersion, optionsFingerprint, rootFingerprint)
	sum := h.Sum(nil)
	return fmt.Sprintf("shard-%x.gob", sum[:16])
}

// Open loads the shard for (optionsFingerprint, roots) from cacheDir if present.
// Missing, mismatched, or corrupted shards are transparently discarded and
// replaced with a fresh empty shard so linting never fails due to cache corruption.
func Open[T any](cacheDir, optionsFingerprint string, roots []string) *Store[T] {
	if cacheDir == "" {
		cacheDir = DefaultCacheDir()
	}
	rootFP := RootFingerprint(roots)
	shardPath := filepath.Join(cacheDir, ShardFilename(CacheSchemaVersion, optionsFingerprint, rootFP))

	s := &Store[T]{
		dir:                cacheDir,
		shardPath:          shardPath,
		schemaVersion:      CacheSchemaVersion,
		optionsFingerprint: optionsFingerprint,
		rootFingerprint:    rootFP,
		shard: &Shard[T]{
			SchemaVersion:      CacheSchemaVersion,
			OptionsFingerprint: optionsFingerprint,
			RootFingerprint:    rootFP,
			Entries:            make(map[string]Entry[T]),
		},
	}

	s.loadFromDisk()
	return s
}

func (s *Store[T]) loadFromDisk() {
	f, err := os.Open(s.shardPath)
	if err != nil {
		return
	}
	defer f.Close()

	var loaded Shard[T]
	dec := gob.NewDecoder(bufio.NewReaderSize(f, 1<<20))
	if err := dec.Decode(&loaded); err != nil {
		// Corrupted or truncated shard: recover cleanly with an empty shard.
		s.dirty = true
		return
	}
	if loaded.SchemaVersion != s.schemaVersion ||
		loaded.OptionsFingerprint != s.optionsFingerprint ||
		loaded.RootFingerprint != s.rootFingerprint {
		s.dirty = true
		return
	}
	if loaded.Entries == nil {
		loaded.Entries = make(map[string]Entry[T])
	}
	s.shard = &loaded
}

// ShardPath returns the on-disk path of this store's shard file.
func (s *Store[T]) ShardPath() string {
	return s.shardPath
}

// Len returns the number of entries currently in the shard.
func (s *Store[T]) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.shard.Entries)
}

// Dirty reports whether the in-memory shard has unsaved modifications.
func (s *Store[T]) Dirty() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.dirty
}

func (s *Store[T]) isRacyMtimeLocked(mtimeNano int64) bool {
	if s.shard.SavedAtUnixNano == 0 {
		return true
	}
	return mtimeNano >= s.shard.SavedAtUnixNano-racyStatWindow
}

// LookupStat checks whether path hits the cache using only file metadata
// (Mtime, Size, and optional auxiliary file Mtime/Size).
// If the file's mtime is within the racy-stat window of when the shard was
// saved, LookupStat returns false so the caller verifies ContentSHA256.
func (s *Store[T]) LookupStat(path string, info os.FileInfo, auxMtime, auxSize int64) (T, bool) {
	var zero T
	if info == nil {
		return zero, false
	}
	mtime := info.ModTime().UnixNano()
	size := info.Size()

	s.mu.RLock()
	e, ok := s.shard.Entries[path]
	racy := s.isRacyMtimeLocked(mtime)
	s.mu.RUnlock()

	if !ok || racy {
		return zero, false
	}
	if e.MtimeUnixNano == mtime && e.Size == size &&
		e.AuxMtimeUnixNano == auxMtime && e.AuxSize == auxSize {
		return e.Payload, true
	}
	return zero, false
}

// LookupContent verifies path against the cached SHA-256 content digest.
// It always returns the computed contentSHA256 so callers can pass it to Put
// on a cache miss without hashing twice.
// On a content hit whose mtime/size drifted (e.g. after touch), the cached
// metadata is updated so subsequent runs hit the fast LookupStat path.
func (s *Store[T]) LookupContent(path string, info os.FileInfo, src []byte, auxMtime, auxSize int64) (T, [32]byte, bool) {
	var zero T
	sum := sha256.Sum256(src)

	s.mu.RLock()
	e, ok := s.shard.Entries[path]
	s.mu.RUnlock()

	if !ok {
		return zero, sum, false
	}
	if e.ContentSHA256 != sum || e.AuxMtimeUnixNano != auxMtime || e.AuxSize != auxSize {
		return zero, sum, false
	}

	if info != nil {
		mtime := info.ModTime().UnixNano()
		size := info.Size()
		if e.MtimeUnixNano != mtime || e.Size != size {
			s.mu.Lock()
			if cur, exists := s.shard.Entries[path]; exists && cur.ContentSHA256 == sum {
				cur.MtimeUnixNano = mtime
				cur.Size = size
				s.shard.Entries[path] = cur
				s.dirty = true
			}
			s.mu.Unlock()
		}
	}
	return e.Payload, sum, true
}

// Put inserts or replaces the cached entry for path.
func (s *Store[T]) Put(path string, info os.FileInfo, contentSHA256 [32]byte, auxMtime, auxSize int64, payload T) {
	var mtime, size int64
	if info != nil {
		mtime = info.ModTime().UnixNano()
		size = info.Size()
	}
	s.mu.Lock()
	s.shard.Entries[path] = Entry[T]{
		Path:             path,
		MtimeUnixNano:    mtime,
		Size:             size,
		ContentSHA256:    contentSHA256,
		AuxMtimeUnixNano: auxMtime,
		AuxSize:          auxSize,
		Payload:          payload,
	}
	s.dirty = true
	s.mu.Unlock()
}

// Prune removes any cached entries whose paths are not in keep.
func (s *Store[T]) Prune(keep map[string]bool) {
	s.mu.Lock()
	for k := range s.shard.Entries {
		if !keep[k] {
			delete(s.shard.Entries, k)
			s.dirty = true
		}
	}
	s.mu.Unlock()
}

// Save atomically persists the shard to disk using a temporary file in the same
// directory followed by os.Rename. If the shard has not been modified since
// load/last save, Save is a no-op.
func (s *Store[T]) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.dirty {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}

	s.shard.SavedAtUnixNano = time.Now().UnixNano()

	tmp, err := os.CreateTemp(s.dir, ".shard-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	bw := bufio.NewWriterSize(tmp, 1<<20)
	if err := gob.NewEncoder(bw).Encode(s.shard); err != nil {
		cleanup()
		return err
	}
	if err := bw.Flush(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, s.shardPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	s.dirty = false
	return nil
}
