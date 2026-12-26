package profile

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// IetsObjectBucket captures count and bytes for a single object kind in `IETS_STATS=1`.
type IetsObjectBucket struct {
	Kind  string `json:"kind"`
	Count int64  `json:"count"`
	Bytes int64  `json:"bytes"`
}

// IetsStoreAdd records a `store-add` JSONL event emitted by `IETS_EVENTS=store`.
type IetsStoreAdd struct {
	Event string `json:"event"`
	Path  string `json:"path"`
	Kind  string `json:"kind"` // "tree", "flat", "text"
	Size  int64  `json:"size"`
	From  string `json:"from"`
	At    string `json:"at"`
}

// IetsStats captures rich allocator, compiler, and store-copy telemetry from `iets`.
type IetsStats struct {
	Files              int64                       `json:"files"`
	Thunks             int64                       `json:"thunks"`
	Calls              int64                       `json:"calls"`
	Drvs               int64                       `json:"drvs"`
	StoreAddCount      int64                       `json:"store_adds"`
	ArenaBytes         int64                       `json:"arena_bytes"`
	ArenaMappedBytes   int64                       `json:"arena_mapped_bytes"`
	RSSBytes           int64                       `json:"rss_bytes"`
	CompileMs          float64                     `json:"compile_ms"`
	IRSize             int64                       `json:"ir_size"`
	Buckets            map[string]IetsObjectBucket `json:"buckets,omitempty"`
	TopBuckets         []IetsObjectBucket          `json:"top_buckets,omitempty"`
	StoreAdds          []IetsStoreAdd              `json:"store_adds_detail,omitempty"`
	TotalStoreAddBytes int64                       `json:"total_store_add_bytes,omitempty"`
	ProfileMode        string                      `json:"profile_mode,omitempty"` // "eval" or "alloc"
}

var (
	reIetsHeader = regexp.MustCompile(`files=(\d+)\s+thunks=(\d+)\s+calls=(\d+)\s+drvs=(\d+)\s+store_adds=(\d+)\s+arena_bytes=(\d+)\s+arena_mapped=(\d+)\s+rss_kb=(\d+)(?:\s+compile=([0-9.]+)(ns|µs|us|ms|s))?(?:\s+ir_size=(\d+))?`)
	reIetsBucket = regexp.MustCompile(`^\s*([a-z0-9_]+)\s+count=\s*(\d+)\s+bytes=\s*(\d+)`)
)

func buildIetsCommand(opts Options) (string, []string) {
	args := []string{"eval"}
	if !opts.UseEvalCache {
		args = append(args, "--no-cache")
	}
	if opts.Impure {
		args = append(args, "--impure")
	}
	// IETS_PROFILE requires single worker; omit explicit --workers if profiling, or pass --workers 1.
	args = append(args, "--workers", "1")
	if opts.Expr != "" {
		args = append(args, "--expr", opts.Expr)
	}
	if opts.File != "" {
		args = append(args, "--file", opts.File)
	}
	args = append(args, opts.ExtraNixArgs...)
	if opts.Installable != "" {
		args = append(args, opts.Installable)
	}
	return "iets", args
}

func runSingleIets(ctx context.Context, opts Options, freq int, saveRaw bool) (*ProfileResult, error) {
	tmpDir, err := os.MkdirTemp("", "nixperf-iets-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	profilePath := filepath.Join(tmpDir, "profile.folded")
	eventsPath := filepath.Join(tmpDir, "events.jsonl")

	mode := strings.ToLower(strings.TrimSpace(opts.ProfileMode))
	if mode != "alloc" {
		mode = "eval"
	}
	hz := freq
	if hz <= 0 {
		hz = 999 // iets requires positive Hz for sampling
	}

	bin, args := buildIetsCommand(opts)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = opts.WorkDir
	cmd.Env = append(os.Environ(),
		"IETS_STATS=1",
		"IETS_PROGRESS=0",
		"IETS_PROFILE="+mode,
		"IETS_PROFILE_TO="+profilePath,
		"IETS_PROFILE_HZ="+strconv.Itoa(hz),
		"IETS_EVENTS=store",
		"IETS_EVENTS_TO="+eventsPath,
	)

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to execute %s: %w", bin, err)
	}
	sampler := startMemSampler(cmd.Process.Pid, start, defaultMemSampleInterval)
	runErr := cmd.Wait()
	timeline, sampledPeakRSS := sampler.Stop()
	wall := time.Since(start)

	exitCode := 0
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			return nil, fmt.Errorf("failed to execute %s: %w", bin, runErr)
		}
	}

	pm := extractProcessMetrics(cmd.ProcessState)
	if sampledPeakRSS > pm.PeakRSSBytes {
		pm.PeakRSSBytes = sampledPeakRSS
	}
	ietsStats, synthNix := ParseIetsStats(stderrBuf.Bytes())
	if ietsStats != nil {
		ietsStats.ProfileMode = mode
		if ietsStats.RSSBytes > pm.PeakRSSBytes {
			pm.PeakRSSBytes = ietsStats.RSSBytes
		}
		if rawEv, err := os.ReadFile(eventsPath); err == nil && len(rawEv) > 0 {
			adds, totalBytes := ParseIetsStoreEvents(rawEv)
			ietsStats.StoreAdds = adds
			ietsStats.TotalStoreAddBytes = totalBytes
			if saveRaw && opts.SaveRawDir != "" {
				_ = os.MkdirAll(opts.SaveRawDir, 0o755)
				_ = os.WriteFile(filepath.Join(opts.SaveRawDir, "events.jsonl"), rawEv, 0o644)
			}
		}
	}
	if synthNix != nil {
		// Populate CPU time from getrusage since iets doesn't emit NixStats cpuTime directly.
		synthNix.Time.CPU = (pm.UserCPUMs + pm.SysCPUMs) / 1000.0
		synthNix.CPUTime = synthNix.Time.CPU
	}
	stderrStr := stderrBuf.String()
	oomKilled, exitCode := detectOOMKilled(ctx, exitCode, cmd.ProcessState, stderrStr, timeline, pm.PeakRSSBytes)

	res := &ProfileResult{
		SchemaVersion:  "1",
		Timestamp:      time.Now().UTC().Format(time.RFC3339),
		Evaluator:      "iets",
		Command:        append([]string{bin}, args...),
		WorkDir:        opts.WorkDir,
		ExitCode:       exitCode,
		WallMs:         float64(wall.Microseconds()) / 1000.0,
		Process:        pm,
		NixStats:       synthNix,
		IetsStats:      ietsStats,
		MemoryTimeline: timeline,
		OOMKilled:      oomKilled,
		StdoutPreview:  truncatePreview(stdoutBuf.String(), 300),
		StdoutHash:     hashNormalizedOutput(stdoutBuf.Bytes()),
		StderrPreview:  truncatePreview(filterIetsNoiseStderr(stderrStr), 600),
	}
	if synthNix != nil {
		res.Derived = ComputeDerivedStats(synthNix, opts.WorkDir, opts.TopN)
	}

	if rawProf, err := os.ReadFile(profilePath); err == nil && len(rawProf) > 0 {
		res.Flamegraph = ParseFlamegraph(rawProf, opts.WorkDir, hz, opts.TopN)
		if saveRaw && opts.SaveRawDir != "" {
			_ = os.MkdirAll(opts.SaveRawDir, 0o755)
			_ = os.WriteFile(filepath.Join(opts.SaveRawDir, "profile.folded"), rawProf, 0o644)
		}
	}
	if saveRaw && opts.SaveRawDir != "" {
		_ = os.MkdirAll(opts.SaveRawDir, 0o755)
		_ = os.WriteFile(filepath.Join(opts.SaveRawDir, "stdout.txt"), stdoutBuf.Bytes(), 0o644)
		_ = os.WriteFile(filepath.Join(opts.SaveRawDir, "stderr.log"), stderrBuf.Bytes(), 0o644)
	}

	return res, nil
}

// ParseIetsStats parses `IETS_STATS=1` output from stderr into both IetsStats and a compatible NixStats.
func ParseIetsStats(stderr []byte) (*IetsStats, *NixStats) {
	if len(stderr) == 0 {
		return nil, nil
	}
	st := &IetsStats{
		Buckets: make(map[string]IetsObjectBucket),
	}
	foundHeader := false
	scanner := bufio.NewScanner(bytes.NewReader(stderr))
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !foundHeader {
			if m := reIetsHeader.FindStringSubmatch(line); m != nil {
				foundHeader = true
				st.Files, _ = strconv.ParseInt(m[1], 10, 64)
				st.Thunks, _ = strconv.ParseInt(m[2], 10, 64)
				st.Calls, _ = strconv.ParseInt(m[3], 10, 64)
				st.Drvs, _ = strconv.ParseInt(m[4], 10, 64)
				st.StoreAddCount, _ = strconv.ParseInt(m[5], 10, 64)
				st.ArenaBytes, _ = strconv.ParseInt(m[6], 10, 64)
				st.ArenaMappedBytes, _ = strconv.ParseInt(m[7], 10, 64)
				rssKB, _ := strconv.ParseInt(m[8], 10, 64)
				st.RSSBytes = rssKB * 1024
				if m[9] != "" {
					val, _ := strconv.ParseFloat(m[9], 64)
					switch m[10] {
					case "ns":
						st.CompileMs = val / 1e6
					case "µs", "us":
						st.CompileMs = val / 1e3
					case "ms":
						st.CompileMs = val
					case "s":
						st.CompileMs = val * 1e3
					}
				}
				if m[11] != "" {
					st.IRSize, _ = strconv.ParseInt(m[11], 10, 64)
				}
				continue
			}
		}
		if m := reIetsBucket.FindStringSubmatch(line); m != nil {
			cnt, _ := strconv.ParseInt(m[2], 10, 64)
			byt, _ := strconv.ParseInt(m[3], 10, 64)
			b := IetsObjectBucket{Kind: m[1], Count: cnt, Bytes: byt}
			st.Buckets[m[1]] = b
		}
	}
	if !foundHeader {
		return nil, nil
	}

	// Build sorted TopBuckets by bytes descending.
	top := make([]IetsObjectBucket, 0, len(st.Buckets))
	for _, b := range st.Buckets {
		if b.Bytes > 0 || b.Count > 0 {
			top = append(top, b)
		}
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].Bytes != top[j].Bytes {
			return top[i].Bytes > top[j].Bytes
		}
		return top[i].Count > top[j].Count
	})
	st.TopBuckets = top

	// Synthesize compatible NixStats so compare, anomalies, and summary tables work seamlessly.
	sumKinds := func(kinds ...string) (cnt, byt int64) {
		for _, k := range kinds {
			b := st.Buckets[k]
			cnt += b.Count
			byt += b.Bytes
		}
		return
	}
	thkCnt, thkBytes := sumKinds("thunk", "thunk_app", "thunk_app2", "thunk_map")
	if st.Thunks > thkCnt {
		thkCnt = st.Thunks
	}
	envCnt, envBytes := sumKinds("env")
	listCnt, listBytes := sumKinds("list_lit", "list_map", "list_gen", "list_concat", "list_other")
	attrsCnt, attrsBytes := sumKinds("attrs_lit", "attrs_upd", "attrs_map", "attrs_listto", "attrs_remove", "attrs_zip", "attrs_inter", "attrs_other")
	valCnt, valBytes := sumKinds("lambda", "primop_app", "str_obj", "str_bytes", "ctx", "path", "float", "bigint")
	valCnt += thkCnt
	valBytes += thkBytes

	ns := &NixStats{
		GC: NixGCStats{
			TotalBytes: st.ArenaBytes,
			HeapSize:   st.ArenaMappedBytes,
		},
		Values: NixAllocBucket{
			Number: valCnt,
			Bytes:  valBytes,
		},
		Envs: NixAllocBucket{
			Number: envCnt,
			Bytes:  envBytes,
		},
		Sets: NixAllocBucket{
			Number: attrsCnt,
			Bytes:  attrsBytes,
		},
		List: NixListStats{
			Elements: listCnt,
			Concats:  st.Buckets["list_concat"].Count,
			Bytes:    listBytes,
		},
		NrThunks:        thkCnt,
		NrFunctionCalls: st.Calls,
		NrPrimOpCalls:   st.Buckets["primop_app"].Count,
		NrOpUpdates:     st.Buckets["attrs_upd"].Count,
	}
	return st, ns
}

// ParseIetsStoreEvents parses `IETS_EVENTS=store` JSONL records, returning top store-add events sorted by size.
func ParseIetsStoreEvents(raw []byte) ([]IetsStoreAdd, int64) {
	var adds []IetsStoreAdd
	var total int64
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		ln := bytes.TrimSpace(scanner.Bytes())
		if len(ln) == 0 {
			continue
		}
		var ev IetsStoreAdd
		if err := json.Unmarshal(ln, &ev); err != nil {
			continue
		}
		if ev.Event == "store-add" {
			adds = append(adds, ev)
			total += ev.Size
		}
	}
	sort.Slice(adds, func(i, j int) bool {
		if adds[i].Size != adds[j].Size {
			return adds[i].Size > adds[j].Size
		}
		return adds[i].Path < adds[j].Path
	})
	return adds, total
}

func detectIetsVersion(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "iets", "--version").Output()
	if err != nil {
		return "iets (unknown)"
	}
	return strings.TrimSpace(string(out))
}

func filterIetsNoiseStderr(s string) string {
	var kept []string
	inMimalloc := false
	for _, ln := range strings.Split(s, "\n") {
		trim := strings.TrimSpace(ln)
		if trim == "" {
			continue
		}
		if strings.HasPrefix(trim, "warning: unknown setting ") ||
			strings.HasPrefix(trim, "files=") ||
			strings.HasPrefix(trim, "non-arena:") ||
			strings.HasPrefix(trim, "subproc ") ||
			reIetsBucket.MatchString(ln) {
			continue
		}
		if strings.HasPrefix(trim, "pages ") && strings.Contains(trim, "peak") {
			inMimalloc = true
			continue
		}
		if inMimalloc {
			continue
		}
		kept = append(kept, ln)
	}
	return strings.Join(kept, "\n")
}

// normalizeIetsFrameName converts iets-specific folded frame names (`«__foo»`, `bar«thunk»`)
// to match Nix's conventions (`primop foo`, `bar`) so Nix vs iets profiles line up in `compare`.
func normalizeIetsFrameName(name string) string {
	if strings.HasPrefix(name, "«__") && strings.HasSuffix(name, "»") && len(name) > len("«__»") {
		inner := name[len("«__") : len(name)-len("»")]
		return "primop " + inner
	}
	if strings.HasSuffix(name, "«thunk»") {
		base := strings.TrimSuffix(name, "«thunk»")
		if base != "" {
			return base
		}
	}
	return name
}

func normalizeEvaluator(ev string) string {
	switch strings.ToLower(strings.TrimSpace(ev)) {
	case "iets":
		return "iets"
	default:
		return "nix"
	}
}
