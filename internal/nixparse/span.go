package nixparse

import (
	"fmt"
	"sort"
)

// Span represents a half-open byte range [Start, End) in a source buffer.
type Span struct {
	Start int
	End   int
}

// Pos represents a 1-based line and column position.
type Pos struct {
	Line int
	Col  int
}

// LineIndex maps byte offsets to 1-based line and column numbers in O(log L).
type LineIndex struct {
	lineStarts []int
}

// NewLineIndex builds a LineIndex for src.
func NewLineIndex(src []byte) *LineIndex {
	starts := make([]int, 1, len(src)/32+2)
	starts[0] = 0
	for i, b := range src {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return &LineIndex{lineStarts: starts}
}

// LineCol returns the 1-based line and 1-based byte column for offset.
func (li *LineIndex) LineCol(offset int) Pos {
	if offset < 0 {
		offset = 0
	}
	idx := sort.Search(len(li.lineStarts), func(i int) bool {
		return li.lineStarts[i] > offset
	}) - 1
	if idx < 0 {
		idx = 0
	}
	return Pos{
		Line: idx + 1,
		Col:  offset - li.lineStarts[idx] + 1,
	}
}

// LineCount returns the total number of lines.
func (li *LineIndex) LineCount() int {
	return len(li.lineStarts)
}

// LineStart returns the byte offset of the start of a 1-based line.
func (li *LineIndex) LineStart(line int) int {
	if line <= 1 {
		return 0
	}
	if line > len(li.lineStarts) {
		return li.lineStarts[len(li.lineStarts)-1]
	}
	return li.lineStarts[line-1]
}

// ParseError describes a syntax error at a specific byte offset.
type ParseError struct {
	Offset  int
	Pos     Pos
	Message string
}

func (e ParseError) Error() string {
	return fmt.Sprintf("%d:%d: %s", e.Pos.Line, e.Pos.Col, e.Message)
}

// Comment holds a lexed comment and its byte range.
type Comment struct {
	Span  Span
	Line  int
	EndLn int
	Text  string
	Block bool
}

// File is a parsed Nix source file.
type File struct {
	Path      string
	Src       []byte
	Lines     *LineIndex
	Root      Expr
	Comments  []Comment
	Errors    []ParseError
}

// Slice returns the raw source substring for span.
func (f *File) Slice(s Span) string {
	if s.Start < 0 {
		s.Start = 0
	}
	if s.End > len(f.Src) {
		s.End = len(f.Src)
	}
	if s.Start >= s.End {
		return ""
	}
	return string(f.Src[s.Start:s.End])
}

// LineText returns the raw text of a 1-based line without trailing newline.
func (f *File) LineText(line int) string {
	if line < 1 || line > f.Lines.LineCount() {
		return ""
	}
	start := f.Lines.LineStart(line)
	var end int
	if line < f.Lines.LineCount() {
		end = f.Lines.LineStart(line + 1)
	} else {
		end = len(f.Src)
	}
	for end > start && (f.Src[end-1] == '\n' || f.Src[end-1] == '\r') {
		end--
	}
	return string(f.Src[start:end])
}

// SpanLines returns the 1-based start and end line numbers for a span.
func (f *File) SpanLines(s Span) (int, int) {
	start := f.Lines.LineCol(s.Start).Line
	endOff := s.End
	if endOff > s.Start {
		endOff--
	}
	end := f.Lines.LineCol(endOff).Line
	return start, end
}
