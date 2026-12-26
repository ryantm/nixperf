package profile

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"math"
	"strings"
	"time"
)

// Protobuf wire field numbers for Google's perftools.profiles.Profile schema
// (https://github.com/google/pprof/blob/main/proto/profile.proto).
const (
	// message Profile
	pprofProfileSampleType    = 1  // repeated ValueType
	pprofProfileSample        = 2  // repeated Sample
	pprofProfileLocation      = 4  // repeated Location
	pprofProfileFunction      = 5  // repeated Function
	pprofProfileStringTable   = 6  // repeated string
	pprofProfileTimeNanos     = 9  // int64
	pprofProfileDurationNanos = 10 // int64
	pprofProfilePeriodType    = 11 // ValueType
	pprofProfilePeriod        = 12 // int64
	pprofProfileComment       = 13 // repeated int64

	// message ValueType
	pprofValueTypeType = 1 // int64 (string table index)
	pprofValueTypeUnit = 2 // int64 (string table index)

	// message Sample
	pprofSampleLocationID = 1 // repeated uint64
	pprofSampleValue      = 2 // repeated int64

	// message Location
	pprofLocationID   = 1 // uint64
	pprofLocationLine = 4 // repeated Line

	// message Line
	pprofLineFunctionID = 1 // uint64
	pprofLineLine       = 2 // int64

	// message Function
	pprofFunctionID         = 1 // uint64
	pprofFunctionName       = 2 // int64 (string table index)
	pprofFunctionSystemName = 3 // int64 (string table index)
	pprofFunctionFilename   = 4 // int64 (string table index)
	pprofFunctionStartLine  = 5 // int64
)

// pprofWire is a minimal, zero-dependency protobuf wire-format encoder.
type pprofWire struct {
	buf []byte
}

func (w *pprofWire) appendVarint(v uint64) {
	for v >= 0x80 {
		w.buf = append(w.buf, byte(v)|0x80)
		v >>= 7
	}
	w.buf = append(w.buf, byte(v))
}

func (w *pprofWire) appendTag(fieldNum int, wireType byte) {
	w.appendVarint(uint64(fieldNum)<<3 | uint64(wireType))
}

func (w *pprofWire) writeUint64(fieldNum int, v uint64) {
	w.appendTag(fieldNum, 0)
	w.appendVarint(v)
}

func (w *pprofWire) writeUint64Opt(fieldNum int, v uint64) {
	if v == 0 {
		return
	}
	w.writeUint64(fieldNum, v)
}

func (w *pprofWire) writeInt64(fieldNum int, v int64) {
	w.writeUint64(fieldNum, uint64(v))
}

func (w *pprofWire) writeInt64Opt(fieldNum int, v int64) {
	if v == 0 {
		return
	}
	w.writeInt64(fieldNum, v)
}

func (w *pprofWire) writeBytes(fieldNum int, b []byte) {
	w.appendTag(fieldNum, 2)
	w.appendVarint(uint64(len(b)))
	w.buf = append(w.buf, b...)
}

func (w *pprofWire) writeString(fieldNum int, s string) {
	w.appendTag(fieldNum, 2)
	w.appendVarint(uint64(len(s)))
	w.buf = append(w.buf, s...)
}

func (w *pprofWire) writePackedUint64(fieldNum int, vals []uint64) {
	if len(vals) == 0 {
		return
	}
	var sub pprofWire
	for _, v := range vals {
		sub.appendVarint(v)
	}
	w.writeBytes(fieldNum, sub.buf)
}

func (w *pprofWire) writePackedInt64(fieldNum int, vals []int64) {
	if len(vals) == 0 {
		return
	}
	var sub pprofWire
	for _, v := range vals {
		sub.appendVarint(uint64(v))
	}
	w.writeBytes(fieldNum, sub.buf)
}

func encodeValueType(typeIdx, unitIdx int64) []byte {
	var w pprofWire
	w.writeInt64Opt(pprofValueTypeType, typeIdx)
	w.writeInt64Opt(pprofValueTypeUnit, unitIdx)
	return w.buf
}

type pprofFunc struct {
	id         uint64
	nameIdx    int64
	sysNameIdx int64
	fileIdx    int64
	startLine  int64
}

type pprofLoc struct {
	id     uint64
	funcID uint64
	line   int64
}

type pprofSample struct {
	locIDs []uint64
	values []int64
}

// FormatPprof encodes ProfileResult as a gzip-compressed Google pprof protobuf
// (`perftools.profiles.Profile`, `.pb.gz`) with zero external dependencies.
// The emitted bytes are directly consumable by `go tool pprof`.
func FormatPprof(r *ProfileResult) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("profile result is nil")
	}

	// String table must start with "" at index 0 per pprof spec.
	strTable := []string{""}
	strIndex := map[string]int64{"": 0}
	internStr := func(s string) int64 {
		if idx, ok := strIndex[s]; ok {
			return idx
		}
		idx := int64(len(strTable))
		strTable = append(strTable, s)
		strIndex[s] = idx
		return idx
	}

	evalLabel := r.Evaluator
	if evalLabel == "" {
		evalLabel = "nix"
	}

	// Determine sample value types.
	type valTypeSpec struct {
		typ  string
		unit string
	}
	sampleTypes := []valTypeSpec{{typ: "samples", unit: "count"}}
	hasArena := r.IetsStats != nil
	hasTime := r.CallTrace != nil
	if hasArena {
		sampleTypes = append(sampleTypes, valTypeSpec{typ: "arena", unit: "bytes"})
	}
	if hasTime {
		sampleTypes = append(sampleTypes, valTypeSpec{typ: "time", unit: "nanoseconds"})
	}

	// Intern locations & functions per unique normalized frame display string.
	type funcKey struct {
		name string
		file string
	}
	funcMap := make(map[funcKey]uint64)
	locMap := make(map[string]uint64)
	var funcs []pprofFunc
	var locs []pprofLoc

	internLocation := func(display string) uint64 {
		if id, ok := locMap[display]; ok {
			return id
		}
		nf, ln, _, fnName := parseDisplayParts(display)
		fileStr := ""
		if nf != "" && nf != "<expr>" && !strings.HasPrefix(nf, "primop") {
			fileStr = nf
		}
		// Build a readable, unambiguous pprof function name.
		readableName := display
		if fnName != "" {
			if fileStr != "" {
				readableName = fileStr + ":" + fnName
			} else {
				readableName = fnName
			}
		}

		fk := funcKey{name: readableName, file: fileStr}
		fnID, ok := funcMap[fk]
		if !ok {
			fnID = uint64(len(funcs) + 1)
			funcMap[fk] = fnID
			funcs = append(funcs, pprofFunc{
				id:         fnID,
				nameIdx:    internStr(readableName),
				sysNameIdx: internStr(display),
				fileIdx:    internStr(fileStr),
				startLine:  int64(ln),
			})
		}

		locID := uint64(len(locs) + 1)
		locMap[display] = locID
		locs = append(locs, pprofLoc{
			id:     locID,
			funcID: fnID,
			line:   int64(ln),
		})
		return locID
	}

	stacks := extractExportStacks(r.Flamegraph)

	var totalSamples int64
	for _, st := range stacks {
		if len(st.Frames) > 0 && st.Samples > 0 {
			totalSamples += st.Samples
		}
	}

	// Estimate total time in nanoseconds when emitting time/nanoseconds.
	var totalTimeNs int64
	if hasTime {
		if r.WallMs > 0 {
			totalTimeNs = int64(math.Round(r.WallMs * 1e6))
		}
		if totalTimeNs <= 0 && r.CallTrace != nil {
			for _, ct := range r.CallTrace.TopBySelf {
				totalTimeNs += int64(math.Round(ct.TotalSelfMs * 1e6))
			}
		}
		if totalTimeNs <= 0 && totalSamples > 0 {
			hz := 99
			if r.Flamegraph != nil && r.Flamegraph.Frequency > 0 {
				hz = r.Flamegraph.Frequency
			}
			totalTimeNs = totalSamples * (1_000_000_000 / int64(hz))
		}
	}

	var samples []pprofSample
	if totalSamples > 0 {
		for _, st := range stacks {
			if len(st.Frames) == 0 || st.Samples <= 0 {
				continue
			}
			// pprof Sample.location_id is ordered leaf-to-root (innermost first),
			// whereas FoldedStacks.Frames is root-to-leaf.
			locIDs := make([]uint64, len(st.Frames))
			for i := range st.Frames {
				fr := st.Frames[len(st.Frames)-1-i]
				locIDs[i] = internLocation(fr)
			}

			vals := make([]int64, 0, len(sampleTypes))
			vals = append(vals, st.Samples)
			if hasArena {
				var arenaVal int64
				if r.IetsStats.ArenaBytes > 0 {
					arenaVal = int64(math.Round(float64(r.IetsStats.ArenaBytes) * float64(st.Samples) / float64(totalSamples)))
					if arenaVal == 0 {
						arenaVal = 1
					}
				} else {
					arenaVal = st.Samples
				}
				vals = append(vals, arenaVal)
			}
			if hasTime {
				timeVal := int64(math.Round(float64(totalTimeNs) * float64(st.Samples) / float64(totalSamples)))
				if timeVal == 0 && totalTimeNs > 0 {
					timeVal = 1
				}
				vals = append(vals, timeVal)
			}
			samples = append(samples, pprofSample{locIDs: locIDs, values: vals})
		}
	} else if r.CallTrace != nil && len(r.CallTrace.TopBySelf) > 0 {
		// Fallback for --trace-calls profiles that have no folded flamegraph samples.
		for _, ct := range r.CallTrace.TopBySelf {
			if ct.Calls <= 0 {
				continue
			}
			locID := internLocation(ct.Display)
			vals := make([]int64, 0, len(sampleTypes))
			vals = append(vals, ct.Calls)
			if hasArena {
				vals = append(vals, 0)
			}
			if hasTime {
				vals = append(vals, int64(math.Round(ct.TotalSelfMs*1e6)))
			}
			samples = append(samples, pprofSample{
				locIDs: []uint64{locID},
				values: vals,
			})
		}
	}

	// Build top-level Profile protobuf message.
	var prof pprofWire

	for _, st := range sampleTypes {
		tIdx := internStr(st.typ)
		uIdx := internStr(st.unit)
		prof.writeBytes(pprofProfileSampleType, encodeValueType(tIdx, uIdx))
	}

	for _, smp := range samples {
		var sw pprofWire
		sw.writePackedUint64(pprofSampleLocationID, smp.locIDs)
		sw.writePackedInt64(pprofSampleValue, smp.values)
		prof.writeBytes(pprofProfileSample, sw.buf)
	}

	for _, loc := range locs {
		var lw pprofWire
		lw.writeUint64(pprofLocationID, loc.id)
		var lineW pprofWire
		lineW.writeUint64(pprofLineFunctionID, loc.funcID)
		lineW.writeInt64Opt(pprofLineLine, loc.line)
		lw.writeBytes(pprofLocationLine, lineW.buf)
		prof.writeBytes(pprofProfileLocation, lw.buf)
	}

	for _, fn := range funcs {
		var fw pprofWire
		fw.writeUint64(pprofFunctionID, fn.id)
		fw.writeInt64Opt(pprofFunctionName, fn.nameIdx)
		fw.writeInt64Opt(pprofFunctionSystemName, fn.sysNameIdx)
		fw.writeInt64Opt(pprofFunctionFilename, fn.fileIdx)
		fw.writeInt64Opt(pprofFunctionStartLine, fn.startLine)
		prof.writeBytes(pprofProfileFunction, fw.buf)
	}

	// Metadata fields
	if r.Timestamp != "" {
		if ts, err := time.Parse(time.RFC3339, r.Timestamp); err == nil {
			prof.writeInt64Opt(pprofProfileTimeNanos, ts.UnixNano())
		}
	}
	if r.WallMs > 0 {
		prof.writeInt64Opt(pprofProfileDurationNanos, int64(math.Round(r.WallMs*1e6)))
	}
	ptType := internStr("samples")
	ptUnit := internStr("count")
	prof.writeBytes(pprofProfilePeriodType, encodeValueType(ptType, ptUnit))
	prof.writeInt64(pprofProfilePeriod, 1)

	comment := fmt.Sprintf("nixperf profile (%s)", evalLabel)
	if r.NixVersion != "" {
		comment += " " + r.NixVersion
	}
	prof.writeInt64(pprofProfileComment, internStr(comment))

	// Write string_table last after all strings have been interned.
	for _, s := range strTable {
		prof.writeString(pprofProfileStringTable, s)
	}

	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	if _, err := gw.Write(prof.buf); err != nil {
		_ = gw.Close()
		return nil, fmt.Errorf("gzip pprof encode failed: %w", err)
	}
	if err := gw.Close(); err != nil {
		return nil, fmt.Errorf("gzip pprof close failed: %w", err)
	}
	return gzBuf.Bytes(), nil
}
