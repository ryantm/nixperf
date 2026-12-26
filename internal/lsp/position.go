package lsp

import (
	"net/url"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// Position represents a 0-based line and 0-based UTF-16 character offset in a text document (LSP 3.17).
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Range represents a half-open range [Start, End) in a text document (LSP 3.17).
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

func utf16RuneLen(r rune) int {
	if n := utf16.RuneLen(r); n > 0 {
		return n
	}
	return 1
}

// lineContentEnd returns the byte offset of the end of 1-based line (excluding trailing \r and \n).
func lineContentEnd(src []byte, lines *nixparse.LineIndex, line int) int {
	if line < 1 {
		return 0
	}
	start := lines.LineStart(line)
	var end int
	if line < lines.LineCount() {
		end = lines.LineStart(line + 1)
	} else {
		end = len(src)
	}
	for end > start && (src[end-1] == '\n' || src[end-1] == '\r') {
		end--
	}
	return end
}

// OffsetToPosition converts a byte offset in src to a 0-based LSP Position using UTF-16 code units.
func OffsetToPosition(src []byte, lines *nixparse.LineIndex, offset int) Position {
	if lines == nil {
		lines = nixparse.NewLineIndex(src)
	}
	if offset < 0 {
		offset = 0
	}
	if offset > len(src) {
		offset = len(src)
	}
	line := lines.LineCol(offset).Line // 1-based
	lineStart := lines.LineStart(line)
	if offset < lineStart {
		offset = lineStart
	}

	u16Col := 0
	for i := lineStart; i < offset; {
		r, sz := utf8.DecodeRune(src[i:offset])
		if sz == 0 {
			break
		}
		u16Col += utf16RuneLen(r)
		i += sz
	}
	return Position{
		Line:      line - 1,
		Character: u16Col,
	}
}

// PositionToOffset converts a 0-based UTF-16 LSP Position to a clamped byte offset in src.
func PositionToOffset(src []byte, lines *nixparse.LineIndex, pos Position) int {
	if lines == nil {
		lines = nixparse.NewLineIndex(src)
	}
	if pos.Line < 0 {
		return 0
	}
	if pos.Line >= lines.LineCount() {
		return len(src)
	}
	line := pos.Line + 1 // 1-based
	lineStart := lines.LineStart(line)
	if pos.Character <= 0 {
		return lineStart
	}
	lineEnd := lineContentEnd(src, lines, line)

	u16Col := 0
	off := lineStart
	for off < lineEnd && u16Col < pos.Character {
		r, sz := utf8.DecodeRune(src[off:lineEnd])
		if sz == 0 {
			break
		}
		u16 := utf16RuneLen(r)
		if u16Col+u16 > pos.Character {
			// Position points into the middle of a surrogate pair; clamp to rune start.
			break
		}
		u16Col += u16
		off += sz
	}
	return off
}

// LineColToPosition converts a 1-based byte-column nixparse.Pos to a 0-based UTF-16 LSP Position.
func LineColToPosition(src []byte, lines *nixparse.LineIndex, pos nixparse.Pos) Position {
	if lines == nil {
		lines = nixparse.NewLineIndex(src)
	}
	line := pos.Line
	if line < 1 {
		line = 1
	}
	if line > lines.LineCount() {
		line = lines.LineCount()
	}
	col := pos.Col
	if col < 1 {
		col = 1
	}
	off := lines.LineStart(line) + (col - 1)
	if off > len(src) {
		off = len(src)
	}
	return OffsetToPosition(src, lines, off)
}

// PositionToLineCol converts a 0-based UTF-16 LSP Position to a 1-based byte-column nixparse.Pos.
func PositionToLineCol(src []byte, lines *nixparse.LineIndex, pos Position) nixparse.Pos {
	if lines == nil {
		lines = nixparse.NewLineIndex(src)
	}
	off := PositionToOffset(src, lines, pos)
	return lines.LineCol(off)
}

// SpanToRange converts a half-open byte Span [Start, End) into an LSP Range.
func SpanToRange(src []byte, lines *nixparse.LineIndex, span nixparse.Span) Range {
	if span.End < span.Start {
		span.End = span.Start
	}
	return Range{
		Start: OffsetToPosition(src, lines, span.Start),
		End:   OffsetToPosition(src, lines, span.End),
	}
}

// RangeToSpan converts an LSP Range into a half-open byte Span [Start, End).
func RangeToSpan(src []byte, lines *nixparse.LineIndex, r Range) nixparse.Span {
	start := PositionToOffset(src, lines, r.Start)
	end := PositionToOffset(src, lines, r.End)
	if end < start {
		end = start
	}
	return nixparse.Span{Start: start, End: end}
}

// URIToPath converts a file:// URI to a local filesystem path, or returns uri as-is.
func URIToPath(uri string) string {
	if !strings.HasPrefix(uri, "file://") {
		return uri
	}
	u, err := url.Parse(uri)
	if err != nil {
		return strings.TrimPrefix(uri, "file://")
	}
	p := u.Path
	if unescaped, err := url.PathUnescape(p); err == nil {
		p = unescaped
	}
	if u.Host != "" && u.Host != "localhost" {
		return "//" + u.Host + p
	}
	return p
}

// spanContainsOffset reports whether byte offset lies within [span.Start, span.End].
func spanContainsOffset(span nixparse.Span, offset int) bool {
	if span.End <= span.Start {
		return offset == span.Start
	}
	return offset >= span.Start && offset <= span.End
}

// spansIntersect reports whether two spans overlap (treating point spans as inclusive containment).
func spansIntersect(a, b nixparse.Span) bool {
	if b.Start == b.End {
		return spanContainsOffset(a, b.Start)
	}
	if a.Start == a.End {
		return spanContainsOffset(b, a.Start)
	}
	return a.Start < b.End && b.Start < a.End
}

// spanContainsSpan reports whether outer encloses inner.
func spanContainsSpan(outer, inner nixparse.Span) bool {
	if inner.Start == inner.End {
		return spanContainsOffset(outer, inner.Start)
	}
	return outer.Start <= inner.Start && inner.End <= outer.End
}
