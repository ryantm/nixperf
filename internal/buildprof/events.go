package buildprof

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/closure"
)

// Nix `--log-format internal-json` numeric activity types (`action: "start"`).
// Verified empirically against Determinate Nix 3.25.0 / Nix 2.35.6.
const (
	ActUnknown       = 0
	ActCopyPath      = 100 // fields: [storePath, srcUri, dstUri]
	ActFileTransfer  = 101 // fields: [url]
	ActRealise       = 102 // top-level realise container
	ActCopyPaths     = 103 // aggregate copy/substitution progress container
	ActBuilds        = 104 // aggregate local build progress container
	ActBuild         = 105 // fields: [drvPath, machineName, curRound, nrRounds]
	ActOptimiseStore = 106
	ActVerifyPaths   = 107
	ActSubstitute    = 108 // fields: [storePath, substituter]
	ActQueryPathInfo = 109 // fields: [storePath, substituter]
	ActPostBuildHook = 110
	ActBuildWaiting  = 111   // waiting for a local/remote build slot
	ActFetchTree     = 112   // fetching flake or source tree
	ActDetSpan       = 10113 // Determinate Nix structured span (name + payload)
)

// Nix `--log-format internal-json` numeric result types (`action: "result"`).
const (
	ResFileLinked       = 100 // fields: [size, blocks]
	ResBuildLogLine     = 101 // fields: [line]
	ResUntrustedPath    = 102
	ResCorruptedPath    = 103
	ResSetPhase         = 104 // fields: [phaseName]
	ResProgress         = 105 // fields: [done, expected, running, failed]
	ResSetExpected      = 106 // fields: [activityType, expected]
	ResPostBuildLogLine = 107 // fields: [line]
	ResFetchStatus      = 108
	ResDetResult        = 10114 // Determinate Nix structured result (payload)
)

// Nix log verbosity levels (`action: "msg"`).
const (
	LevelError     = 0
	LevelWarn      = 1
	LevelNotice    = 2
	LevelInfo      = 3
	LevelTalkative = 4
	LevelChatty    = 5
	LevelDebug     = 6
	LevelVomit     = 7
)

const (
	maxTailLogLines = 12
	maxBuildErrors  = 50
)

var (
	reRunningPhase = regexp.MustCompile(`^Running phase:\s+([A-Za-z0-9_.-]+)`)
	reDrvInText    = regexp.MustCompile(`/nix/store/[0-9a-z]{32}-[^\s'"` + "`" + `]+?\.drv`)
	reStoreInText  = regexp.MustCompile(`/nix/store/[0-9a-z]{32}-[^\s'"` + "`" + `]+`)
	reANSI         = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
)

// RawEvent is one decoded `@nix {...}` protocol line.
type RawEvent struct {
	Action        string         `json:"action"`
	ID            int64          `json:"id,omitempty"`
	Parent        int64          `json:"parent,omitempty"`
	Type          int            `json:"type,omitempty"`
	Level         int            `json:"level,omitempty"`
	Text          string         `json:"text,omitempty"`
	Name          string         `json:"name,omitempty"`
	Msg           string         `json:"msg,omitempty"`
	RawMsg        string         `json:"raw_msg,omitempty"`
	Fields        []any          `json:"fields,omitempty"`
	Payload       map[string]any `json:"payload,omitempty"`
	SID           string         `json:"sid,omitempty"`
	Timestamp     time.Time      `json:"timestamp,omitempty"`
	HasExplicitTS bool           `json:"-"`
}

// PhaseSpan records one stdenv build phase inside a derivation build.
type PhaseSpan struct {
	Name       string  `json:"name"`
	StartMs    float64 `json:"start_ms"`
	EndMs      float64 `json:"end_ms"`
	DurationMs float64 `json:"duration_ms"`
}

// DrvExecution records measured execution details for one derivation build or substitution.
type DrvExecution struct {
	DrvPath       string      `json:"drv_path"`
	StorePath     string      `json:"store_path,omitempty"`
	Name          string      `json:"name"`
	Kind          string      `json:"kind"`   // "build", "substitute", "copy"
	Status        string      `json:"status"` // "succeeded", "failed", "running"
	ActivityID    int64       `json:"activity_id,omitempty"`
	ParentID      int64       `json:"parent_id,omitempty"`
	Machine       string      `json:"machine,omitempty"`
	Substituter   string      `json:"substituter,omitempty"`
	StartMs       float64     `json:"start_ms"`
	EndMs         float64     `json:"end_ms"`
	DurationMs    float64     `json:"duration_ms"`
	WaitMs        float64     `json:"wait_ms,omitempty"`
	DownloadBytes int64       `json:"download_bytes,omitempty"`
	Phases        []PhaseSpan `json:"phases,omitempty"`
	LogLineCount  int         `json:"log_line_count,omitempty"`
	TailLog       []string    `json:"tail_log,omitempty"`
	Error         string      `json:"error,omitempty"`
	Lane          int         `json:"lane"`
}

// ConcurrencySample captures active build/substitute/transfer/wait concurrency at one timestamp.
type ConcurrencySample struct {
	TimeMs            float64 `json:"time_ms"`
	ActiveBuilds      int     `json:"active_builds"`
	ActiveSubstitutes int     `json:"active_substitutes"`
	ActiveTransfers   int     `json:"active_transfers"`
	WaitingBuilds     int     `json:"waiting_builds"`
	TotalActive       int     `json:"total_active"`
}

// BuildError captures a build or Nix error observed in the stream.
type BuildError struct {
	TimeMs  float64  `json:"time_ms"`
	DrvPath string   `json:"drv_path,omitempty"`
	DrvName string   `json:"drv_name,omitempty"`
	Message string   `json:"message"`
	TailLog []string `json:"tail_log,omitempty"`
}

// TransferStat captures one HTTP file transfer activity.
type TransferStat struct {
	URL        string  `json:"url"`
	StartMs    float64 `json:"start_ms"`
	EndMs      float64 `json:"end_ms"`
	DurationMs float64 `json:"duration_ms"`
	Bytes      int64   `json:"bytes"`
	StatusCode int     `json:"status_code,omitempty"`
	Failed     bool    `json:"failed,omitempty"`
}

// LiveSnapshot captures point-in-time progress for the live ANSI status writer.
type LiveSnapshot struct {
	Elapsed           time.Duration
	ActiveBuilds      int
	ActiveSubstitutes int
	WaitingBuilds     int
	BuildsDone        int
	BuildsExpected    int
	SubsDone          int
	SubsExpected      int
	DownloadBytes     int64
	CurrentDrv        string
	CurrentPhase      string
}

// ParsedTrace holds the finalized streaming trace extracted from `@nix` events.
type ParsedTrace struct {
	StartTime           time.Time
	EndTime             time.Time
	WallTimeMs          float64
	EvalTimeMs          float64
	BuildPhaseWallMs    float64
	SubstituteWallMs    float64
	TotalBuildWorkMs    float64
	TotalSubstituteMs   float64
	TotalTransferMs     float64
	TotalWaitMs         float64
	DownloadBytes       int64
	Derivations         []DrvExecution
	Transfers           []TransferStat
	ConcurrencyTimeline []ConcurrencySample
	Errors              []BuildError
	PlannedDrvs         []string
	RealiseWaves        int
	IFDDetected         bool
	IFDWaveDetails      []string
	EventCount          int
	MalformedLines      int
}

type activityState struct {
	id            int64
	parent        int64
	actType       int
	detName       string
	text          string
	drvPath       string
	storePath     string
	name          string
	machine       string
	substituter   string
	url           string
	startTS       time.Time
	endTS         time.Time
	stopped       bool
	failed        bool
	errorMsg      string
	downloadBytes int64
	statusCode    int
	detStartSec   int64
	detStopSec    int64
	detStatus     string
	detSuccess    *bool
	phases        []phaseState
	logLines      int
	tailLog       []string
	expected      int
	done          int
}

type phaseState struct {
	name    string
	startTS time.Time
	endTS   time.Time
	closed  bool
	source  phaseSource
}

// phaseSource records which signal opened a stdenv phase so adjacent duplicate
// transitions from the other signal can be folded into the same phase.
type phaseSource uint8

const (
	phaseSrcStructured phaseSource = iota // @nix resSetPhase / top-level setPhase
	phaseSrcLogLine                       // "Running phase: <name>" build log line
)

type interval struct {
	start float64
	end   float64
}

// EventStreamParser incrementally decodes Nix `--log-format internal-json` lines.
type EventStreamParser struct {
	hasStart      bool
	startTS       time.Time
	lastTS        time.Time
	syntheticTick int64
	eventCount    int
	malformed     int

	// syntheticClock is set when the first event had no usable timestamp and the
	// parser anchored its clock at the Unix epoch. Explicit timestamps that
	// arrive later are rebased onto that synthetic timeline (preserving their
	// relative spacing) instead of jumping decades ahead of the epoch anchor.
	syntheticClock    bool
	hasExplicitOffset bool
	explicitOffset    time.Duration

	activities     map[int64]*activityState
	activityOrder  []int64
	activeBuilds   map[int64]bool
	activeSubs     map[int64]bool
	activeTrans    map[int64]bool
	activeWaits    map[int64]bool
	activeRealise  map[int64]bool
	subPathToActID map[string]int64
	plannedDrvs    map[string]bool

	concurrency []ConcurrencySample
	errors      []BuildError

	firstBuildOrRealiseTS time.Time
	firstWorkStartTS      time.Time
	lastWorkEndTS         time.Time

	realiseWaves       int
	completedBuildOnce bool
	ifdDetected        bool
	ifdDetails         []string
	awaitingPlanned    bool

	buildsDone     int
	buildsExpected int
	subsDone       int
	subsExpected   int
	totalBytes     int64
	lastActiveDrv  string
	lastPhase      string
}

// NewEventStreamParser creates a new streaming parser for Nix `internal-json` logs.
func NewEventStreamParser() *EventStreamParser {
	return &EventStreamParser{
		activities:     make(map[int64]*activityState),
		activeBuilds:   make(map[int64]bool),
		activeSubs:     make(map[int64]bool),
		activeTrans:    make(map[int64]bool),
		activeWaits:    make(map[int64]bool),
		activeRealise:  make(map[int64]bool),
		subPathToActID: make(map[string]int64),
		plannedDrvs:    make(map[string]bool),
	}
}

// ParseLog parses a complete raw Nix `internal-json` log byte slice.
func ParseLog(data []byte) (*ParsedTrace, error) {
	p := NewEventStreamParser()
	sc := bufio.NewScanner(bytes.NewReader(data))
	// Allow up to 4 MiB lines for long Nix build output lines.
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		_, _ = p.FeedLine(sc.Text(), time.Time{})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan build log: %w", err)
	}
	return p.Finalize(time.Time{}), nil
}

// FeedLine ingests one line of Nix stderr/stdout. Non-`@nix` lines are ignored cleanly.
// Pass a live wall-clock `now` during live execution or zero time for offline logs.
func (p *EventStreamParser) FeedLine(line string, now time.Time) (*RawEvent, error) {
	line = strings.TrimRight(line, "\r\n")
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return nil, nil
	}

	prefixTS, hasPrefixTS, jsonPart, ok := splitNixJSONLine(trimmed)
	if !ok {
		return nil, nil
	}

	var rawMap map[string]any
	if err := json.Unmarshal([]byte(jsonPart), &rawMap); err != nil {
		p.malformed++
		return nil, err
	}

	ev := decodeRawEvent(rawMap)
	if hasPrefixTS && !ev.HasExplicitTS {
		ev.Timestamp = prefixTS
		ev.HasExplicitTS = true
	}

	ts := p.resolveTimestamp(ev, now)
	ev.Timestamp = ts
	p.eventCount++

	switch ev.Action {
	case "start":
		p.handleStart(ev, ts)
	case "stop":
		p.handleStop(ev, ts)
	case "result":
		p.handleResult(ev, ts)
	case "msg":
		p.handleMsg(ev, ts)
	case "setPhase":
		// Rare top-level setPhase emitted directly in synthetic logs.
		if phase, ok := rawMap["phase"].(string); ok && phase != "" {
			p.applyPhaseToLatestBuild(phase, ts)
		}
	}

	return ev, nil
}

func (p *EventStreamParser) resolveTimestamp(ev *RawEvent, now time.Time) time.Time {
	var ts time.Time
	switch {
	case ev.HasExplicitTS && !ev.Timestamp.IsZero():
		ts = ev.Timestamp
		if p.syntheticClock {
			if !p.hasExplicitOffset {
				p.explicitOffset = p.lastTS.Add(time.Millisecond).Sub(ts)
				p.hasExplicitOffset = true
			}
			ts = ts.Add(p.explicitOffset)
		}
	case !now.IsZero():
		ts = now
	default:
		// Offline log without explicit timestamps: advance monotonic synthetic clock by 1ms
		// so event ordering is preserved without collapsing all spans to identical timestamps.
		if !p.hasStart {
			ts = time.Unix(0, 0).UTC()
			p.syntheticClock = true
		} else {
			p.syntheticTick++
			ts = p.startTS.Add(time.Duration(p.syntheticTick) * time.Millisecond)
		}
	}
	if !p.hasStart {
		p.hasStart = true
		p.startTS = ts
		p.lastTS = ts
	} else if ts.Before(p.lastTS) {
		// Guard against minor clock skew or out-of-order log lines.
		ts = p.lastTS
	} else {
		p.lastTS = ts
	}
	return ts
}

func (p *EventStreamParser) relMs(ts time.Time) float64 {
	if !p.hasStart || ts.IsZero() {
		return 0
	}
	ms := float64(ts.Sub(p.startTS)) / float64(time.Millisecond)
	if ms < 0 {
		return 0
	}
	return ms
}

func (p *EventStreamParser) handleStart(ev *RawEvent, ts time.Time) {
	// A reused activity ID replaces the previous activity: drop its stale
	// active-set membership so it cannot leak, and keep a single entry in
	// activityOrder so Finalize never emits the same ID twice.
	prev, existed := p.activities[ev.ID]
	if existed {
		delete(p.activeBuilds, ev.ID)
		delete(p.activeSubs, ev.ID)
		delete(p.activeTrans, ev.ID)
		delete(p.activeWaits, ev.ID)
		delete(p.activeRealise, ev.ID)
		if prev != nil && prev.storePath != "" && p.subPathToActID[prev.storePath] == ev.ID {
			delete(p.subPathToActID, prev.storePath)
		}
	}

	st := &activityState{
		id:      ev.ID,
		parent:  ev.Parent,
		actType: ev.Type,
		detName: ev.Name,
		text:    stripANSI(ev.Text),
		startTS: ts,
	}

	switch ev.Type {
	case ActBuild:
		drvPath := fieldString(ev.Fields, 0)
		if drvPath == "" {
			drvPath = extractDrvPath(st.text)
		}
		drvPath = closure.StripDrvOutputSuffix(drvPath)
		st.drvPath = drvPath
		st.machine = fieldString(ev.Fields, 1)
		st.name = drvShortName(drvPath, st.text)
		p.markFirstBuildOrRealise(ts)
		p.markWorkStart(ts)
		p.activeBuilds[ev.ID] = true
		p.lastActiveDrv = st.name
		p.lastPhase = ""
		p.recordConcurrency(ts)

	case ActSubstitute:
		storePath := fieldString(ev.Fields, 0)
		if storePath == "" {
			storePath = extractStorePath(st.text)
		}
		st.storePath = storePath
		st.substituter = fieldString(ev.Fields, 1)
		st.name = drvShortName(storePath, st.text)
		p.markFirstBuildOrRealise(ts)
		p.markWorkStart(ts)
		p.activeSubs[ev.ID] = true
		if storePath != "" {
			p.subPathToActID[storePath] = ev.ID
		}
		p.recordConcurrency(ts)

	case ActCopyPath:
		storePath := fieldString(ev.Fields, 0)
		if storePath == "" {
			storePath = extractStorePath(st.text)
		}
		st.storePath = storePath
		st.substituter = fieldString(ev.Fields, 1)
		st.name = drvShortName(storePath, st.text)
		// Only treat top-level remote copy paths (not nested inside ActSubstitute) as independent.
		if !p.hasAncestorType(ev.Parent, ActSubstitute) && strings.Contains(st.substituter, "://") {
			p.markFirstBuildOrRealise(ts)
			p.markWorkStart(ts)
			p.activeSubs[ev.ID] = true
			p.recordConcurrency(ts)
		}

	case ActFileTransfer:
		st.url = fieldString(ev.Fields, 0)
		p.activeTrans[ev.ID] = true
		p.recordConcurrency(ts)

	case ActBuildWaiting:
		st.drvPath = closure.StripDrvOutputSuffix(extractDrvPath(st.text))
		st.name = drvShortName(st.drvPath, st.text)
		p.activeWaits[ev.ID] = true
		p.recordConcurrency(ts)

	case ActRealise:
		p.markFirstBuildOrRealise(ts)
		p.activeRealise[ev.ID] = true
		p.realiseWaves++
		if p.realiseWaves > 1 || p.completedBuildOnce {
			p.ifdDetected = true
			p.ifdDetails = append(p.ifdDetails,
				fmt.Sprintf("realise wave #%d started at %.1fms after prior build activity", p.realiseWaves, p.relMs(ts)))
		}

	case ActQueryPathInfo:
		st.storePath = fieldString(ev.Fields, 0)
		st.substituter = fieldString(ev.Fields, 1)
		p.markFirstBuildOrRealise(ts)

	case ActDetSpan:
		// Determinate Nix structured spans (`type: 10113`).
		switch ev.Name {
		case "SubstitutionGoal":
			if sp := payloadString(ev.Payload, "nix.store.path"); sp != "" {
				st.storePath = sp
				st.name = closure.StoreBasename(sp)
			}
		case "FileTransferAttempt":
			if u := payloadString(ev.Payload, "url.full"); u != "" {
				st.url = u
			}
		case "QueryMissing":
			p.markFirstBuildOrRealise(ts)
			if p.completedBuildOnce && len(p.activeRealise) == 0 {
				p.ifdDetected = true
				p.ifdDetails = append(p.ifdDetails,
					fmt.Sprintf("QueryMissing span started at %.1fms after a build completed (IFD serialization)", p.relMs(ts)))
			}
		default:
			lowerName := strings.ToLower(ev.Name)
			if p.completedBuildOnce && (strings.Contains(lowerName, "eval") || strings.Contains(lowerName, "flake")) {
				p.ifdDetected = true
				p.ifdDetails = append(p.ifdDetails,
					fmt.Sprintf("eval span %q started at %.1fms after a build completed (IFD serialization)", ev.Name, p.relMs(ts)))
			}
		}
	}

	p.activities[ev.ID] = st
	if !existed {
		p.activityOrder = append(p.activityOrder, ev.ID)
	}
}

func (p *EventStreamParser) handleStop(ev *RawEvent, ts time.Time) {
	st, ok := p.activities[ev.ID]
	if !ok {
		return
	}
	st.endTS = ts
	st.stopped = true

	// Close any open stdenv phase.
	if len(st.phases) > 0 {
		last := &st.phases[len(st.phases)-1]
		if !last.closed {
			last.endTS = ts
			last.closed = true
		}
	}

	switch st.actType {
	case ActBuild:
		delete(p.activeBuilds, ev.ID)
		p.completedBuildOnce = true
		p.markWorkEnd(ts)
		p.recordConcurrency(ts)
	case ActSubstitute, ActCopyPath:
		if p.activeSubs[ev.ID] {
			delete(p.activeSubs, ev.ID)
			p.markWorkEnd(ts)
			p.recordConcurrency(ts)
		}
	case ActFileTransfer:
		delete(p.activeTrans, ev.ID)
		p.propagateTransferBytes(st)
		p.recordConcurrency(ts)
	case ActBuildWaiting:
		delete(p.activeWaits, ev.ID)
		p.recordConcurrency(ts)
	case ActRealise:
		delete(p.activeRealise, ev.ID)
	case ActDetSpan:
		if st.detName == "FileTransferAttempt" {
			p.propagateTransferBytes(st)
		}
	}
}

func (p *EventStreamParser) handleResult(ev *RawEvent, ts time.Time) {
	st := p.activities[ev.ID]

	switch ev.Type {
	case ResSetPhase:
		phase := fieldString(ev.Fields, 0)
		if phase != "" && st != nil {
			p.startPhaseFrom(st, phase, ts, phaseSrcStructured)
			p.lastPhase = phase
		}

	case ResBuildLogLine:
		line := stripANSI(fieldString(ev.Fields, 0))
		if st != nil {
			st.logLines++
			st.tailLog = appendTail(st.tailLog, line, maxTailLogLines)
			// Heuristic fallback: modern stdenv prints "Running phase: <name>" even if
			// structured @nix setPhase was omitted or suppressed.
			if m := reRunningPhase.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				phaseName := m[1]
				if len(st.phases) == 0 || st.phases[len(st.phases)-1].name != phaseName {
					p.startPhaseFrom(st, phaseName, ts, phaseSrcLogLine)
					p.lastPhase = phaseName
				}
			}
		}

	case ResProgress:
		done := fieldInt64(ev.Fields, 0)
		expected := fieldInt64(ev.Fields, 1)
		if st != nil {
			switch st.actType {
			case ActBuilds:
				if int(done) > p.buildsDone {
					p.buildsDone = int(done)
				}
				if int(expected) > p.buildsExpected {
					p.buildsExpected = int(expected)
				}
			case ActCopyPaths:
				if int(done) > p.subsDone {
					p.subsDone = int(done)
				}
				if int(expected) > p.subsExpected {
					p.subsExpected = int(expected)
				}
			case ActFileTransfer, ActCopyPath, ActSubstitute:
				if done > st.downloadBytes {
					delta := done - st.downloadBytes
					st.downloadBytes = done
					p.totalBytes += delta
				}
			}
			st.done = int(done)
			st.expected = int(expected)
		}

	case ResSetExpected:
		targetType := int(fieldInt64(ev.Fields, 0))
		expected := int(fieldInt64(ev.Fields, 1))
		if targetType == ActBuild && expected > p.buildsExpected {
			p.buildsExpected = expected
		} else if (targetType == ActSubstitute || targetType == ActCopyPath) && expected > p.subsExpected {
			p.subsExpected = expected
		}

	case ResDetResult:
		// Determinate Nix structured result (`type: 10114`).
		if st == nil || ev.Payload == nil {
			return
		}
		if rawSize, ok := ev.Payload["http.response.body.size"]; ok {
			sz := anyToInt64(rawSize)
			if sz > st.downloadBytes {
				delta := sz - st.downloadBytes
				st.downloadBytes = sz
				p.totalBytes += delta
			}
		}
		if rawCode, ok := ev.Payload["http.response.status_code"]; ok {
			st.statusCode = int(anyToInt64(rawCode))
			if st.statusCode >= 400 {
				st.failed = true
			}
		}
		if rawBuild, ok := ev.Payload["nix.build.result"].(map[string]any); ok {
			st.detStartSec = anyToInt64(rawBuild["startTime"])
			st.detStopSec = anyToInt64(rawBuild["stopTime"])
			if s, ok := rawBuild["status"].(string); ok {
				st.detStatus = s
			}
			if b, ok := rawBuild["success"].(bool); ok {
				st.detSuccess = &b
				if !b && st.actType == ActBuild {
					st.failed = true
				}
			}
			if em, ok := rawBuild["errorMsg"].(string); ok && em != "" {
				st.errorMsg = stripANSI(em)
			}
			if pathMap, ok := rawBuild["path"].(map[string]any); ok {
				if dp, ok := pathMap["drvPath"].(string); ok && dp != "" && st.drvPath == "" {
					if !strings.HasPrefix(dp, "/nix/store/") {
						dp = "/nix/store/" + dp
					}
					st.drvPath = closure.StripDrvOutputSuffix(dp)
					st.name = closure.StoreBasename(st.drvPath)
				}
			}
			if outputs, ok := rawBuild["builtOutputs"].(map[string]any); ok && st.storePath == "" {
				if outObj, ok := outputs["out"].(map[string]any); ok {
					if op, ok := outObj["outPath"].(string); ok && op != "" {
						if !strings.HasPrefix(op, "/nix/store/") {
							op = "/nix/store/" + op
						}
						st.storePath = op
					}
				}
			}
		}
	}
}

func (p *EventStreamParser) handleMsg(ev *RawEvent, ts time.Time) {
	msg := stripANSI(ev.Msg)
	if msg == "" {
		msg = stripANSI(ev.RawMsg)
	}
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return
	}

	if strings.HasPrefix(trimmed, "this derivation will be built:") ||
		(strings.HasPrefix(trimmed, "these ") && strings.Contains(trimmed, "derivations will be built:")) {
		p.awaitingPlanned = true
		return
	}
	if p.awaitingPlanned {
		if strings.HasPrefix(trimmed, "/nix/store/") && strings.HasSuffix(trimmed, ".drv") {
			p.plannedDrvs[closure.StripDrvOutputSuffix(trimmed)] = true
			return
		}
		p.awaitingPlanned = false
	}

	// Detect explicit IFD messages or evaluation messages interleaved after a build.
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "import-from-derivation") || strings.Contains(lower, "building derivation during evaluation") {
		p.ifdDetected = true
		p.ifdDetails = append(p.ifdDetails, trimmed)
	}

	if ev.Level == LevelError {
		drvPath := closure.StripDrvOutputSuffix(extractDrvPath(trimmed))
		drvName := ""
		var tail []string
		if drvPath != "" {
			drvName = closure.StoreBasename(drvPath)
			// Mark matching build activity as failed.
			for _, id := range p.activityOrder {
				st := p.activities[id]
				if st.actType == ActBuild && st.drvPath == drvPath {
					st.failed = true
					if st.errorMsg == "" {
						st.errorMsg = trimmed
					}
					tail = append([]string(nil), st.tailLog...)
				}
			}
		}
		if len(p.errors) < maxBuildErrors {
			p.errors = append(p.errors, BuildError{
				TimeMs:  p.relMs(ts),
				DrvPath: drvPath,
				DrvName: drvName,
				Message: trimmed,
				TailLog: tail,
			})
		}
	}
}

func (p *EventStreamParser) startPhase(st *activityState, phase string, ts time.Time) {
	p.startPhaseFrom(st, phase, ts, phaseSrcStructured)
}

// startPhaseFrom opens a new stdenv phase on st. Determinate Nix (and modern stdenv)
// emits BOTH a "Running phase: <name>" log line and an @nix resSetPhase result for
// every phase, ~0.04 ms apart and in either order. When the currently open phase
// already has the same name and was opened by the OTHER signal, the transition is a
// duplicate and is folded into the existing phase (keeping its earlier start time)
// instead of creating a zero-length stub that doubles PhaseSummary.Count.
func (p *EventStreamParser) startPhaseFrom(st *activityState, phase string, ts time.Time, src phaseSource) {
	if n := len(st.phases); n > 0 {
		last := &st.phases[n-1]
		if !last.closed && last.name == phase && last.source != src {
			return
		}
	}
	if len(st.phases) > 0 {
		prev := &st.phases[len(st.phases)-1]
		if !prev.closed {
			prev.endTS = ts
			prev.closed = true
		}
	}
	st.phases = append(st.phases, phaseState{
		name:    phase,
		startTS: ts,
		source:  src,
	})
}

func (p *EventStreamParser) applyPhaseToLatestBuild(phase string, ts time.Time) {
	for i := len(p.activityOrder) - 1; i >= 0; i-- {
		st := p.activities[p.activityOrder[i]]
		if st.actType == ActBuild && !st.stopped {
			p.startPhase(st, phase, ts)
			p.lastPhase = phase
			return
		}
	}
}

func (p *EventStreamParser) propagateTransferBytes(st *activityState) {
	if st == nil {
		return
	}
	// Walk parent chain up to ActSubstitute or ActCopyPath to attribute bytes & HTTP status.
	cur := st.parent
	for depth := 0; cur != 0 && depth < 8; depth++ {
		parent, ok := p.activities[cur]
		if !ok {
			break
		}
		if parent.actType == ActSubstitute || parent.actType == ActCopyPath {
			if st.downloadBytes > parent.downloadBytes {
				parent.downloadBytes = st.downloadBytes
			}
			return
		}
		if parent.actType == ActFileTransfer {
			if st.downloadBytes > parent.downloadBytes {
				parent.downloadBytes = st.downloadBytes
			}
			if st.statusCode > 0 && parent.statusCode == 0 {
				parent.statusCode = st.statusCode
				parent.failed = st.failed
			}
		}
		cur = parent.parent
	}
}

func (p *EventStreamParser) hasAncestorType(parentID int64, wantType int) bool {
	cur := parentID
	for depth := 0; cur != 0 && depth < 8; depth++ {
		st, ok := p.activities[cur]
		if !ok {
			return false
		}
		if st.actType == wantType {
			return true
		}
		cur = st.parent
	}
	return false
}

func (p *EventStreamParser) markFirstBuildOrRealise(ts time.Time) {
	if p.firstBuildOrRealiseTS.IsZero() || ts.Before(p.firstBuildOrRealiseTS) {
		p.firstBuildOrRealiseTS = ts
	}
}

func (p *EventStreamParser) markWorkStart(ts time.Time) {
	if p.firstWorkStartTS.IsZero() || ts.Before(p.firstWorkStartTS) {
		p.firstWorkStartTS = ts
	}
}

func (p *EventStreamParser) markWorkEnd(ts time.Time) {
	if p.lastWorkEndTS.IsZero() || ts.After(p.lastWorkEndTS) {
		p.lastWorkEndTS = ts
	}
}

func (p *EventStreamParser) recordConcurrency(ts time.Time) {
	b := len(p.activeBuilds)
	s := len(p.activeSubs)
	t := len(p.activeTrans)
	w := len(p.activeWaits)
	sample := ConcurrencySample{
		TimeMs:            p.relMs(ts),
		ActiveBuilds:      b,
		ActiveSubstitutes: s,
		ActiveTransfers:   t,
		WaitingBuilds:     w,
		TotalActive:       b + s,
	}
	// Coalesce identical timestamp samples by overwriting the latest entry.
	if n := len(p.concurrency); n > 0 && math.Abs(p.concurrency[n-1].TimeMs-sample.TimeMs) < 1e-6 {
		p.concurrency[n-1] = sample
		return
	}
	p.concurrency = append(p.concurrency, sample)
}

// Snapshot returns a live progress summary without mutating parser state.
func (p *EventStreamParser) Snapshot(now time.Time) LiveSnapshot {
	var elapsed time.Duration
	if p.hasStart {
		if !now.IsZero() && now.After(p.startTS) {
			elapsed = now.Sub(p.startTS)
		} else if p.lastTS.After(p.startTS) {
			elapsed = p.lastTS.Sub(p.startTS)
		}
	}
	return LiveSnapshot{
		Elapsed:           elapsed,
		ActiveBuilds:      len(p.activeBuilds),
		ActiveSubstitutes: len(p.activeSubs),
		WaitingBuilds:     len(p.activeWaits),
		BuildsDone:        p.buildsDone,
		BuildsExpected:    p.buildsExpected,
		SubsDone:          p.subsDone,
		SubsExpected:      p.subsExpected,
		DownloadBytes:     p.totalBytes,
		CurrentDrv:        p.lastActiveDrv,
		CurrentPhase:      p.lastPhase,
	}
}

// Finalize closes any unfinished activities and returns the normalized ParsedTrace.
func (p *EventStreamParser) Finalize(endTime time.Time) *ParsedTrace {
	endTS := p.lastTS
	if !endTime.IsZero() && (endTS.IsZero() || endTime.After(endTS)) {
		endTS = endTime
	}

	trace := &ParsedTrace{
		StartTime:           p.startTS,
		EndTime:             endTS,
		RealiseWaves:        p.realiseWaves,
		IFDDetected:         p.ifdDetected,
		IFDWaveDetails:      append([]string(nil), p.ifdDetails...),
		EventCount:          p.eventCount,
		MalformedLines:      p.malformed,
		ConcurrencyTimeline: append([]ConcurrencySample(nil), p.concurrency...),
		Errors:              append([]BuildError(nil), p.errors...),
	}

	if p.hasStart && !endTS.IsZero() && endTS.After(p.startTS) {
		trace.WallTimeMs = float64(endTS.Sub(p.startTS)) / float64(time.Millisecond)
	}

	// Accumulate wait time from actBuildWaiting spans.
	waitByDrv := make(map[string]float64)
	var totalWaitMs float64
	var subIntervals []interval

	for _, id := range p.activityOrder {
		st := p.activities[id]
		stopTS := st.endTS
		if !st.stopped {
			stopTS = endTS
		}
		durMs := durationMs(st.startTS, stopTS)

		switch st.actType {
		case ActBuildWaiting:
			totalWaitMs += durMs
			if st.drvPath != "" {
				waitByDrv[st.drvPath] += durMs
			}
		case ActFileTransfer:
			startMs := p.relMs(st.startTS)
			endMs := startMs + durMs
			trace.Transfers = append(trace.Transfers, TransferStat{
				URL:        st.url,
				StartMs:    startMs,
				EndMs:      endMs,
				DurationMs: durMs,
				Bytes:      st.downloadBytes,
				StatusCode: st.statusCode,
				Failed:     st.failed,
			})
			trace.TotalTransferMs += durMs
			// Only count non-404 / non-narinfo or successful transfers toward substitute wall time,
			// or all transfers if they took measurable time.
			if durMs > 0 {
				subIntervals = append(subIntervals, interval{start: startMs, end: endMs})
			}
		}
	}
	trace.TotalWaitMs = totalWaitMs

	// Extract DrvExecution records from builds, substitutes, remote copies, and Determinate SubstitutionGoals.
	seenSubStore := make(map[string]bool)
	for _, id := range p.activityOrder {
		st := p.activities[id]
		stopTS := st.endTS
		if !st.stopped {
			stopTS = endTS
		}

		switch st.actType {
		case ActBuild:
			startMs := p.relMs(st.startTS)
			durMs := durationMs(st.startTS, stopTS)
			// If offline log had no timestamps (synthetic 1ms ticks) and Determinate Nix reported
			// Unix startTime/stopTime seconds, prefer those when larger.
			if p.syntheticTick > 0 && st.detStopSec > st.detStartSec && st.detStartSec > 0 {
				detDurMs := float64(st.detStopSec-st.detStartSec) * 1000.0
				if detDurMs > durMs {
					durMs = detDurMs
				}
			}
			endMs := startMs + durMs

			status := "succeeded"
			if st.failed {
				status = "failed"
			} else if !st.stopped {
				status = "running"
			}

			var phases []PhaseSpan
			for _, ph := range st.phases {
				phEnd := ph.endTS
				if !ph.closed {
					phEnd = stopTS
				}
				phStartMs := p.relMs(ph.startTS)
				phDurMs := durationMs(ph.startTS, phEnd)
				phases = append(phases, PhaseSpan{
					Name:       ph.name,
					StartMs:    phStartMs,
					EndMs:      phStartMs + phDurMs,
					DurationMs: phDurMs,
				})
			}

			exec := DrvExecution{
				DrvPath:       st.drvPath,
				StorePath:     st.storePath,
				Name:          st.name,
				Kind:          "build",
				Status:        status,
				ActivityID:    st.id,
				ParentID:      st.parent,
				Machine:       st.machine,
				StartMs:       startMs,
				EndMs:         endMs,
				DurationMs:    durMs,
				WaitMs:        waitByDrv[st.drvPath],
				DownloadBytes: st.downloadBytes,
				Phases:        phases,
				LogLineCount:  st.logLines,
				TailLog:       append([]string(nil), st.tailLog...),
				Error:         st.errorMsg,
			}
			trace.Derivations = append(trace.Derivations, exec)
			trace.TotalBuildWorkMs += durMs

		case ActSubstitute:
			startMs := p.relMs(st.startTS)
			durMs := durationMs(st.startTS, stopTS)
			endMs := startMs + durMs
			status := "succeeded"
			if st.failed {
				status = "failed"
			} else if !st.stopped {
				status = "running"
			}
			if st.storePath != "" {
				seenSubStore[st.storePath] = true
			}
			exec := DrvExecution{
				DrvPath:       st.drvPath,
				StorePath:     st.storePath,
				Name:          st.name,
				Kind:          "substitute",
				Status:        status,
				ActivityID:    st.id,
				ParentID:      st.parent,
				Substituter:   st.substituter,
				StartMs:       startMs,
				EndMs:         endMs,
				DurationMs:    durMs,
				DownloadBytes: st.downloadBytes,
				Error:         st.errorMsg,
			}
			trace.Derivations = append(trace.Derivations, exec)
			trace.TotalSubstituteMs += durMs
			subIntervals = append(subIntervals, interval{start: startMs, end: endMs})

		case ActCopyPath:
			if p.hasAncestorType(st.parent, ActSubstitute) || !strings.Contains(st.substituter, "://") {
				continue
			}
			if st.storePath != "" && seenSubStore[st.storePath] {
				continue
			}
			if st.storePath != "" {
				seenSubStore[st.storePath] = true
			}
			startMs := p.relMs(st.startTS)
			durMs := durationMs(st.startTS, stopTS)
			endMs := startMs + durMs
			exec := DrvExecution{
				StorePath:     st.storePath,
				Name:          st.name,
				Kind:          "substitute",
				Status:        "succeeded",
				ActivityID:    st.id,
				ParentID:      st.parent,
				Substituter:   st.substituter,
				StartMs:       startMs,
				EndMs:         endMs,
				DurationMs:    durMs,
				DownloadBytes: st.downloadBytes,
			}
			trace.Derivations = append(trace.Derivations, exec)
			trace.TotalSubstituteMs += durMs
			subIntervals = append(subIntervals, interval{start: startMs, end: endMs})

		case ActDetSpan:
			// Determinate Nix SubstitutionGoal that succeeded without a classic ActSubstitute.
			if st.detName == "SubstitutionGoal" && st.detStatus == "Substituted" {
				if st.storePath != "" && seenSubStore[st.storePath] {
					continue
				}
				if st.storePath != "" {
					seenSubStore[st.storePath] = true
				}
				startMs := p.relMs(st.startTS)
				durMs := durationMs(st.startTS, stopTS)
				endMs := startMs + durMs
				exec := DrvExecution{
					StorePath:     st.storePath,
					Name:          st.name,
					Kind:          "substitute",
					Status:        "succeeded",
					ActivityID:    st.id,
					ParentID:      st.parent,
					StartMs:       startMs,
					EndMs:         endMs,
					DurationMs:    durMs,
					DownloadBytes: st.downloadBytes,
				}
				trace.Derivations = append(trace.Derivations, exec)
				trace.TotalSubstituteMs += durMs
				subIntervals = append(subIntervals, interval{start: startMs, end: endMs})
			}
		}
	}

	// Compute download bytes accurately (prefer max of tracked transfers vs drv bytes so we never double-count).
	var transferBytes int64
	for _, tr := range trace.Transfers {
		transferBytes += tr.Bytes
	}
	var drvBytes int64
	for _, d := range trace.Derivations {
		drvBytes += d.DownloadBytes
	}
	trace.DownloadBytes = max(transferBytes, drvBytes)

	// Compute merged wall time for substitute/transfer activity.
	trace.SubstituteWallMs = mergedIntervalDuration(subIntervals)

	// Eval time: time from stream start to first realise/build/substitute activity.
	if p.hasStart && !p.firstBuildOrRealiseTS.IsZero() && p.firstBuildOrRealiseTS.After(p.startTS) {
		trace.EvalTimeMs = float64(p.firstBuildOrRealiseTS.Sub(p.startTS)) / float64(time.Millisecond)
	}

	// Build phase wall time: span from earliest build/sub start to latest build/sub stop.
	if len(trace.Derivations) > 0 {
		minStart := trace.Derivations[0].StartMs
		maxEnd := trace.Derivations[0].EndMs
		for _, d := range trace.Derivations[1:] {
			if d.StartMs < minStart {
				minStart = d.StartMs
			}
			if d.EndMs > maxEnd {
				maxEnd = d.EndMs
			}
		}
		if maxEnd > minStart {
			trace.BuildPhaseWallMs = maxEnd - minStart
		}
		if maxEnd > trace.WallTimeMs {
			trace.WallTimeMs = maxEnd
		}
	}

	// Assign non-overlapping concurrency lanes for Gantt & Chrome Trace output.
	assignWorkerLanes(trace.Derivations)

	// Deterministic sorted planned drv list.
	for drv := range p.plannedDrvs {
		trace.PlannedDrvs = append(trace.PlannedDrvs, drv)
	}
	sort.Strings(trace.PlannedDrvs)

	return trace
}

// assignWorkerLanes assigns greedy non-overlapping worker lanes per kind ("build" vs "substitute").
func assignWorkerLanes(drvs []DrvExecution) {
	if len(drvs) == 0 {
		return
	}
	indices := make([]int, len(drvs))
	for i := range drvs {
		indices[i] = i
	}
	sort.SliceStable(indices, func(i, j int) bool {
		a, b := drvs[indices[i]], drvs[indices[j]]
		if a.StartMs != b.StartMs {
			return a.StartMs < b.StartMs
		}
		return a.DurationMs > b.DurationMs
	})

	lanesByKind := make(map[string][]float64)
	for _, idx := range indices {
		d := &drvs[idx]
		kind := d.Kind
		if kind == "" {
			kind = "build"
		}
		laneEnds := lanesByKind[kind]
		assigned := -1
		for l, endMs := range laneEnds {
			if endMs <= d.StartMs+1e-6 {
				assigned = l
				laneEnds[l] = d.EndMs
				break
			}
		}
		if assigned < 0 {
			assigned = len(laneEnds)
			laneEnds = append(laneEnds, d.EndMs)
		}
		lanesByKind[kind] = laneEnds
		d.Lane = assigned
	}
}

func mergedIntervalDuration(ivs []interval) float64 {
	if len(ivs) == 0 {
		return 0
	}
	sorted := make([]interval, len(ivs))
	copy(sorted, ivs)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].start != sorted[j].start {
			return sorted[i].start < sorted[j].start
		}
		return sorted[i].end < sorted[j].end
	})
	total := 0.0
	curStart := sorted[0].start
	curEnd := sorted[0].end
	for _, iv := range sorted[1:] {
		if iv.end <= iv.start {
			continue
		}
		if iv.start <= curEnd {
			if iv.end > curEnd {
				curEnd = iv.end
			}
		} else {
			if curEnd > curStart {
				total += curEnd - curStart
			}
			curStart = iv.start
			curEnd = iv.end
		}
	}
	if curEnd > curStart {
		total += curEnd - curStart
	}
	return total
}

func splitNixJSONLine(line string) (ts time.Time, hasTS bool, jsonPart string, ok bool) {
	const marker = "@nix "
	if strings.HasPrefix(line, marker) {
		rest := strings.TrimSpace(line[len(marker):])
		if strings.HasPrefix(rest, "{") {
			return time.Time{}, false, rest, true
		}
		return time.Time{}, false, "", false
	}
	idx := strings.Index(line, marker)
	if idx < 0 {
		return time.Time{}, false, "", false
	}
	prefix := strings.TrimSpace(line[:idx])
	rest := strings.TrimSpace(line[idx+len(marker):])
	if !strings.HasPrefix(rest, "{") {
		return time.Time{}, false, "", false
	}
	if parsed, okTS := parseTimestampPrefix(prefix); okTS {
		return parsed, true, rest, true
	}
	return time.Time{}, false, rest, true
}

func parseTimestampPrefix(prefix string) (time.Time, bool) {
	prefix = strings.TrimSpace(strings.Trim(prefix, "[]"))
	if prefix == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, prefix); err == nil {
			return t, true
		}
	}
	if f, err := strconv.ParseFloat(prefix, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return numericToTime(f), true
	}
	return time.Time{}, false
}

func decodeRawEvent(m map[string]any) *RawEvent {
	ev := &RawEvent{
		Action:  anyToString(m["action"]),
		ID:      anyToInt64(m["id"]),
		Parent:  anyToInt64(m["parent"]),
		Type:    int(anyToInt64(m["type"])),
		Level:   int(anyToInt64(m["level"])),
		Text:    anyToString(m["text"]),
		Name:    anyToString(m["name"]),
		Msg:     anyToString(m["msg"]),
		RawMsg:  anyToString(m["raw_msg"]),
		SID:     anyToString(m["sid"]),
		Payload: nil,
	}
	if fields, ok := m["fields"].([]any); ok {
		ev.Fields = fields
	}
	if payload, ok := m["payload"].(map[string]any); ok {
		ev.Payload = payload
	}
	for _, key := range []string{"timestamp", "ts", "time"} {
		if v, exists := m[key]; exists && v != nil {
			if t, ok := anyToTime(v); ok {
				ev.Timestamp = t
				ev.HasExplicitTS = true
				break
			}
		}
	}
	return ev
}

func anyToTime(v any) (time.Time, bool) {
	switch val := v.(type) {
	case string:
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if t, err := time.Parse(layout, strings.TrimSpace(val)); err == nil {
				return t, true
			}
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return numericToTime(f), true
		}
	case float64:
		if !math.IsNaN(val) && !math.IsInf(val, 0) {
			return numericToTime(val), true
		}
	case int64:
		return numericToTime(float64(val)), true
	case int:
		return numericToTime(float64(val)), true
	}
	return time.Time{}, false
}

func numericToTime(v float64) time.Time {
	switch {
	case v >= 1e17: // nanoseconds
		return time.Unix(0, int64(v)).UTC()
	case v >= 1e14: // microseconds
		return time.UnixMicro(int64(v)).UTC()
	case v >= 1e11: // milliseconds (Unix epoch ms)
		return time.UnixMilli(int64(v)).UTC()
	default: // seconds (possibly fractional, or relative offset seconds)
		sec, frac := math.Modf(v)
		return time.Unix(int64(sec), int64(frac*1e9)).UTC()
	}
}

func durationMs(start, end time.Time) float64 {
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return 0
	}
	return float64(end.Sub(start)) / float64(time.Millisecond)
}

func fieldString(fields []any, idx int) string {
	if idx < 0 || idx >= len(fields) {
		return ""
	}
	return anyToString(fields[idx])
}

func fieldInt64(fields []any, idx int) int64 {
	if idx < 0 || idx >= len(fields) {
		return 0
	}
	return anyToInt64(fields[idx])
}

func payloadString(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	return anyToString(payload[key])
}

func anyToString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func anyToInt64(v any) int64 {
	switch val := v.(type) {
	case float64:
		return int64(val)
	case int64:
		return val
	case int:
		return int64(val)
	case json.Number:
		n, _ := val.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
		return n
	default:
		return 0
	}
}

func stripANSI(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
		return s
	}
	return reANSI.ReplaceAllString(s, "")
}

func extractDrvPath(text string) string {
	if m := reDrvInText.FindString(text); m != "" {
		return m
	}
	return ""
}

func extractStorePath(text string) string {
	if m := reStoreInText.FindString(text); m != "" {
		return m
	}
	return ""
}

func drvShortName(path, fallbackText string) string {
	if path != "" {
		return closure.StoreBasename(path)
	}
	if fallbackText != "" {
		return strings.TrimSpace(fallbackText)
	}
	return "unknown"
}

func appendTail(buf []string, line string, limit int) []string {
	if limit <= 0 {
		return buf
	}
	if len(buf) >= limit {
		copy(buf, buf[1:])
		buf[len(buf)-1] = line
		return buf
	}
	return append(buf, line)
}
