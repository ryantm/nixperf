package nixparse

type lexMode uint8

const (
	modeNormal lexMode = iota
	modeDoubleStr
	modeIndStr
	modePathInterp
)

type modeFrame struct {
	mode       lexMode
	braceDepth int
}

type lexer struct {
	src      []byte
	pos      int
	n        int
	lines    *LineIndex
	stack    []modeFrame
	tokens   []Token
	comments []Comment
	errors   []ParseError
}

func lex(src []byte, lines *LineIndex) ([]Token, []Comment, []ParseError) {
	l := &lexer{
		src:    src,
		n:      len(src),
		lines:  lines,
		stack:  []modeFrame{{mode: modeNormal}},
		tokens: make([]Token, 0, len(src)/4+16),
	}
	l.run()
	l.tokens = append(l.tokens, Token{Kind: TokEOF, Start: l.n, End: l.n})
	return l.tokens, l.comments, l.errors
}

func (l *lexer) top() *modeFrame {
	return &l.stack[len(l.stack)-1]
}

func (l *lexer) push(m lexMode) {
	l.stack = append(l.stack, modeFrame{mode: m})
}

func (l *lexer) pop() {
	if len(l.stack) > 1 {
		l.stack = l.stack[:len(l.stack)-1]
	}
}

func (l *lexer) emit(k TokenKind, start, end int) {
	l.tokens = append(l.tokens, Token{Kind: k, Start: start, End: end})
}

func (l *lexer) addErr(offset int, msg string) {
	l.errors = append(l.errors, ParseError{
		Offset:  offset,
		Pos:     l.lines.LineCol(offset),
		Message: msg,
	})
}

func (l *lexer) run() {
	for l.pos < l.n {
		switch l.top().mode {
		case modeNormal:
			l.lexNormal()
		case modeDoubleStr:
			l.lexDoubleStr()
		case modeIndStr:
			l.lexIndStr()
		case modePathInterp:
			l.lexPathInterp()
		}
	}
	// Close any unclosed path interpolation cleanly at EOF.
	for len(l.stack) > 1 && l.top().mode == modePathInterp {
		l.emit(TokPathEnd, l.pos, l.pos)
		l.pop()
	}
}

func (l *lexer) skipWSAndComments() {
	for l.pos < l.n {
		c := l.src[l.pos]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			l.pos++
			continue
		}
		if c == '#' {
			start := l.pos
			for l.pos < l.n && l.src[l.pos] != '\n' {
				l.pos++
			}
			ln := l.lines.LineCol(start).Line
			l.comments = append(l.comments, Comment{
				Span:  Span{Start: start, End: l.pos},
				Line:  ln,
				EndLn: ln,
				Text:  string(l.src[start:l.pos]),
				Block: false,
			})
			continue
		}
		if c == '/' && l.pos+1 < l.n && l.src[l.pos+1] == '*' {
			start := l.pos
			l.pos += 2
			closed := false
			for l.pos+1 < l.n {
				if l.src[l.pos] == '*' && l.src[l.pos+1] == '/' {
					l.pos += 2
					closed = true
					break
				}
				l.pos++
			}
			if !closed {
				l.pos = l.n
				l.addErr(start, "unterminated block comment")
			}
			startLn := l.lines.LineCol(start).Line
			endOff := l.pos
			if endOff > start {
				endOff--
			}
			endLn := l.lines.LineCol(endOff).Line
			l.comments = append(l.comments, Comment{
				Span:  Span{Start: start, End: l.pos},
				Line:  startLn,
				EndLn: endLn,
				Text:  string(l.src[start:l.pos]),
				Block: true,
			})
			continue
		}
		break
	}
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentCont(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9') || c == '\'' || c == '-'
}

func isPathChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' || c == '+'
}

func isURISchemeChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.'
}

func isURIBodyChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
		c == '%' || c == '/' || c == '?' || c == ':' || c == '@' || c == '&' || c == '=' ||
		c == '+' || c == '$' || c == ',' || c == '-' || c == '_' || c == '.' || c == '!' ||
		c == '~' || c == '*' || c == '\''
}

func (l *lexer) lexNormal() {
	l.skipWSAndComments()
	if l.pos >= l.n {
		return
	}
	start := l.pos
	c := l.src[l.pos]

	// 1. Check for interpolated/plain paths starting with ~/, ./, ../, /, or ident/path-chars followed by /
	if c == '~' && l.pos+1 < l.n && l.src[l.pos+1] == '/' {
		if l.tryLexPath(start) {
			return
		}
	}
	if isPathChar(c) || c == '/' {
		// Distinguish path vs float vs slash/update operator vs ident vs URI
		// In Nix, a path has [a-zA-Z0-9._+-]*(/[a-zA-Z0-9._+-]+)+/? or .../ ${
		if l.looksLikePath(start) {
			if l.tryLexPath(start) {
				return
			}
		}
	}

	// 2. Search path <nixpkgs/lib>
	// Nix SPATH regex: <[a-zA-Z0-9._+-]+(/[a-zA-Z0-9._+-]+)*>
	if c == '<' && l.pos+1 < l.n && isPathChar(l.src[l.pos+1]) {
		end := l.pos + 1
		valid := true
		for end < l.n && l.src[end] != '>' {
			if isPathChar(l.src[end]) {
				end++
				continue
			}
			if l.src[end] == '/' && end+1 < l.n && isPathChar(l.src[end+1]) {
				end++
				continue
			}
			valid = false
			break
		}
		if valid && end < l.n && l.src[end] == '>' {
			l.pos = end + 1
			l.emit(TokSearchPath, start, l.pos)
			return
		}
	}

	// 3. Double-quoted string
	if c == '"' {
		l.pos++
		l.emit(TokStrStart, start, l.pos)
		l.push(modeDoubleStr)
		return
	}

	// 4. Indented string ''...''
	if c == '\'' && l.pos+1 < l.n && l.src[l.pos+1] == '\'' {
		l.pos += 2
		l.emit(TokIndStrStart, start, l.pos)
		l.push(modeIndStr)
		return
	}

	// 5. Interpolation start ${
	if c == '$' && l.pos+1 < l.n && l.src[l.pos+1] == '{' {
		l.pos += 2
		l.emit(TokInterpStart, start, l.pos)
		l.push(modeNormal)
		return
	}

	// 6. Numbers (int or float)
	if (c >= '0' && c <= '9') || (c == '.' && l.pos+1 < l.n && l.src[l.pos+1] >= '0' && l.src[l.pos+1] <= '9') {
		l.lexNumber(start)
		return
	}

	// 7. URI or Identifier / Keyword
	if isIdentStart(c) {
		// Check URI: [a-zA-Z][a-zA-Z0-9+.-]*:[body]+
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			if uriEnd := l.matchURI(start); uriEnd > start {
				l.pos = uriEnd
				l.emit(TokURI, start, l.pos)
				return
			}
		}
		l.pos++
		for l.pos < l.n && isIdentCont(l.src[l.pos]) {
			l.pos++
		}
		kind := keywordKind(l.src[start:l.pos])
		l.emit(kind, start, l.pos)
		return
	}

	// 8. Braces with interpolation-closing tracking
	if c == '{' {
		l.top().braceDepth++
		l.pos++
		l.emit(TokLBrace, start, l.pos)
		return
	}
	if c == '}' {
		if l.top().braceDepth > 0 {
			l.top().braceDepth--
			l.pos++
			l.emit(TokRBrace, start, l.pos)
			return
		}
		if len(l.stack) > 1 {
			l.pos++
			l.emit(TokInterpEnd, start, l.pos)
			l.pop()
			return
		}
		l.pos++
		l.emit(TokRBrace, start, l.pos)
		return
	}

	// 9. Multi-char & single-char operators and punctuation
	if l.pos+2 < l.n && c == '.' && l.src[l.pos+1] == '.' && l.src[l.pos+2] == '.' {
		l.pos += 3
		l.emit(TokEllipsis, start, l.pos)
		return
	}
	if l.pos+1 < l.n {
		c2 := l.src[l.pos+1]
		switch {
		case c == '-' && c2 == '>':
			l.pos += 2
			l.emit(TokArrow, start, l.pos)
			return
		case c == '|' && c2 == '|':
			l.pos += 2
			l.emit(TokOrOr, start, l.pos)
			return
		case c == '&' && c2 == '&':
			l.pos += 2
			l.emit(TokAndAnd, start, l.pos)
			return
		case c == '=' && c2 == '=':
			l.pos += 2
			l.emit(TokEq, start, l.pos)
			return
		case c == '!' && c2 == '=':
			l.pos += 2
			l.emit(TokNeq, start, l.pos)
			return
		case c == '<' && c2 == '=':
			l.pos += 2
			l.emit(TokLeq, start, l.pos)
			return
		case c == '>' && c2 == '=':
			l.pos += 2
			l.emit(TokGeq, start, l.pos)
			return
		case c == '/' && c2 == '/':
			l.pos += 2
			l.emit(TokUpdate, start, l.pos)
			return
		case c == '+' && c2 == '+':
			l.pos += 2
			l.emit(TokConcat, start, l.pos)
			return
		}
	}

	l.pos++
	switch c {
	case '<':
		l.emit(TokLt, start, l.pos)
	case '>':
		l.emit(TokGt, start, l.pos)
	case '+':
		l.emit(TokPlus, start, l.pos)
	case '-':
		l.emit(TokMinus, start, l.pos)
	case '*':
		l.emit(TokStar, start, l.pos)
	case '/':
		l.emit(TokSlash, start, l.pos)
	case '!':
		l.emit(TokNot, start, l.pos)
	case '?':
		l.emit(TokQuestion, start, l.pos)
	case '.':
		l.emit(TokDot, start, l.pos)
	case ',':
		l.emit(TokComma, start, l.pos)
	case ';':
		l.emit(TokSemi, start, l.pos)
	case ':':
		l.emit(TokColon, start, l.pos)
	case '=':
		l.emit(TokAssign, start, l.pos)
	case '@':
		l.emit(TokAt, start, l.pos)
	case '(':
		l.emit(TokLParen, start, l.pos)
	case ')':
		l.emit(TokRParen, start, l.pos)
	case '[':
		l.emit(TokLBrack, start, l.pos)
	case ']':
		l.emit(TokRBrack, start, l.pos)
	default:
		l.addErr(start, "unexpected character")
		l.emit(TokError, start, l.pos)
	}
}

// looksLikePath checks whether src[start:] starts a Nix path literal (or interpolated path).
// Nix path rule: [a-zA-Z0-9._+-]*(/[a-zA-Z0-9._+-]+)+/?  or  [a-zA-Z0-9._+-]*/${...}
func (l *lexer) looksLikePath(start int) bool {
	i := start
	for i < l.n && isPathChar(l.src[i]) {
		i++
	}
	if i >= l.n || l.src[i] != '/' {
		return false
	}
	// If it's `//` or `/*`, it's update operator or block comment unless preceded by path chars?
	// In Nix, `a//b` is `a // b` (update), NOT a path! And `/*` is block comment!
	// Specifically, a path must have `/` immediately followed by a path char (not `/` and not `*` and not space)
	// OR `/` immediately followed by `${`!
	if i+1 >= l.n {
		return false
	}
	next := l.src[i+1]
	if isPathChar(next) {
		return true
	}
	if next == '$' && i+2 < l.n && l.src[i+2] == '{' {
		return true
	}
	return false
}

func (l *lexer) tryLexPath(start int) bool {
	i := start
	if l.src[i] == '~' {
		i++ // consume ~
	}
	hasSlash := false
	for i < l.n {
		c := l.src[i]
		if c == '/' {
			// A slash continues a path if followed by a path char or `${`.
			if i+1 < l.n && (isPathChar(l.src[i+1]) || (l.src[i+1] == '$' && i+2 < l.n && l.src[i+2] == '{')) {
				hasSlash = true
				i++
				continue
			}
			// A trailing slash on an already-started path (e.g. `./a/`, `./a//b`, `./a/*c*/`)
			// is a syntax error in Nix ("path has a trailing slash").
			if hasSlash {
				l.addErr(i, "path has a trailing slash")
				i++
			}
			break
		}
		if isPathChar(c) {
			i++
			continue
		}
		if hasSlash && c == '$' && i+1 < l.n && l.src[i+1] == '{' {
			// Interpolated path!
			l.pos = i
			l.emit(TokPathStart, start, l.pos)
			l.push(modePathInterp)
			// Emit the `${` immediately and push modeNormal for the expression inside
			interpStart := l.pos
			l.pos += 2
			l.emit(TokInterpStart, interpStart, l.pos)
			l.push(modeNormal)
			return true
		}
		break
	}
	if !hasSlash {
		return false
	}
	l.pos = i
	l.emit(TokPath, start, l.pos)
	return true
}

func (l *lexer) lexPathInterp() {
	start := l.pos
	if l.pos < l.n && l.src[l.pos] == '$' && l.pos+1 < l.n && l.src[l.pos+1] == '{' {
		l.pos += 2
		l.emit(TokInterpStart, start, l.pos)
		l.push(modeNormal)
		return
	}
	i := l.pos
	for i < l.n && (isPathChar(l.src[i]) || l.src[i] == '/') {
		i++
	}
	if i > start {
		l.pos = i
		l.emit(TokPathText, start, l.pos)
		// Check if another `${` immediately follows
		if l.pos < l.n && l.src[l.pos] == '$' && l.pos+1 < l.n && l.src[l.pos+1] == '{' {
			return
		}
		// Path ends here: a trailing `/` is invalid in Nix ("path has a trailing slash").
		if l.src[l.pos-1] == '/' {
			l.addErr(l.pos-1, "path has a trailing slash")
		}
	}
	l.emit(TokPathEnd, l.pos, l.pos)
	l.pop()
}

func (l *lexer) lexDoubleStr() {
	start := l.pos
	for l.pos < l.n {
		c := l.src[l.pos]
		if c == '"' {
			if l.pos > start {
				l.emit(TokStrText, start, l.pos)
			}
			endStart := l.pos
			l.pos++
			l.emit(TokStrEnd, endStart, l.pos)
			l.pop()
			return
		}
		if c == '\\' {
			if l.pos+1 < l.n {
				l.pos += 2
			} else {
				l.pos++
			}
			continue
		}
		if c == '$' && l.pos+1 < l.n {
			// In Nix's lexer, `$$` consumes both `$` as literal characters,
			// so `"$${foo}"` is literal while `"$$${foo}"` interpolates `${foo}`.
			if l.src[l.pos+1] == '$' {
				l.pos += 2
				continue
			}
			if l.src[l.pos+1] == '{' {
				if l.pos > start {
					l.emit(TokStrText, start, l.pos)
				}
				iStart := l.pos
				l.pos += 2
				l.emit(TokInterpStart, iStart, l.pos)
				l.push(modeNormal)
				return
			}
		}
		l.pos++
	}
	if l.pos > start {
		l.emit(TokStrText, start, l.pos)
	}
	l.addErr(start, "unterminated string literal")
	l.pop()
}

func (l *lexer) lexIndStr() {
	start := l.pos
	for l.pos < l.n {
		c := l.src[l.pos]
		if c == '$' && l.pos+1 < l.n {
			// In Nix's lexer, `$$` consumes both `$` as literal characters,
			// so `''$${foo}''` is literal while `''$$${foo}''` interpolates `${foo}`.
			if l.src[l.pos+1] == '$' {
				l.pos += 2
				continue
			}
			if l.src[l.pos+1] == '{' {
				if l.pos > start {
					l.emit(TokStrText, start, l.pos)
				}
				iStart := l.pos
				l.pos += 2
				l.emit(TokInterpStart, iStart, l.pos)
				l.push(modeNormal)
				return
			}
		}
		if c == '\'' && l.pos+1 < l.n && l.src[l.pos+1] == '\'' {
			// Check escapes in indented strings:
			// '''  -> escaped ''
			// ''$  -> escaped $
			// ''\<char> -> escaped char
			if l.pos+2 < l.n {
				c3 := l.src[l.pos+2]
				if c3 == '\'' || c3 == '$' {
					l.pos += 3
					continue
				}
				if c3 == '\\' {
					if l.pos+3 < l.n {
						l.pos += 4
					} else {
						l.pos += 3
					}
					continue
				}
			}
			// Closing ''
			if l.pos > start {
				l.emit(TokStrText, start, l.pos)
			}
			endStart := l.pos
			l.pos += 2
			l.emit(TokIndStrEnd, endStart, l.pos)
			l.pop()
			return
		}
		l.pos++
	}
	if l.pos > start {
		l.emit(TokStrText, start, l.pos)
	}
	l.addErr(start, "unterminated indented string literal")
	l.pop()
}

// lexNumber matches Nix's exact Flex INT and FLOAT rules:
//
//	INT   = [0-9]+
//	FLOAT = (([1-9][0-9]*\.[0-9]*)|(0?\.[0-9]+))([Ee][+-]?[0-9]+)?
func (l *lexer) lexNumber(start int) {
	isFloat := false
	if l.src[l.pos] == '.' {
		isFloat = true
		l.pos++
		for l.pos < l.n && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
			l.pos++
		}
	} else if l.src[l.pos] == '0' {
		if l.pos+2 < l.n && l.src[l.pos+1] == '.' && l.src[l.pos+2] >= '0' && l.src[l.pos+2] <= '9' {
			isFloat = true
			l.pos += 2
			for l.pos < l.n && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
				l.pos++
			}
		} else {
			for l.pos < l.n && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
				l.pos++
			}
		}
	} else {
		for l.pos < l.n && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
			l.pos++
		}
		if l.pos < l.n && l.src[l.pos] == '.' {
			isFloat = true
			l.pos++
			for l.pos < l.n && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
				l.pos++
			}
		}
	}
	if isFloat && l.pos < l.n && (l.src[l.pos] == 'e' || l.src[l.pos] == 'E') {
		expPos := l.pos + 1
		if expPos < l.n && (l.src[expPos] == '+' || l.src[expPos] == '-') {
			expPos++
		}
		if expPos < l.n && l.src[expPos] >= '0' && l.src[expPos] <= '9' {
			l.pos = expPos
			for l.pos < l.n && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
				l.pos++
			}
		}
	}
	if isFloat {
		l.emit(TokFloat, start, l.pos)
	} else {
		l.emit(TokInt, start, l.pos)
	}
}

func (l *lexer) matchURI(start int) int {
	i := start + 1
	for i < l.n && isURISchemeChar(l.src[i]) {
		i++
	}
	if i >= l.n || l.src[i] != ':' {
		return start
	}
	i++ // consume ':'
	bodyStart := i
	for i < l.n && isURIBodyChar(l.src[i]) {
		i++
	}
	if i == bodyStart {
		return start
	}
	// Make sure it's not a lambda like `x:y` where there's no space after `:`!
	// Wait: in Nix, `x:y` IS lexed as a URI by Nix's own lexer (famous Nix gotcha: `x:x` is a URI!).
	// Wait: `x:1` is also a URI in Nix! Let's check: Nix URI regex is `[a-zA-Z][a-zA-Z0-9+.-]*:[a-zA-Z0-9%/?:@&=+$,_.!~*'()-]+`.
	// Actually, if someone writes `a:b` in Nix, Nix itself treats `a:b` as a URI! Only `a: b` (with space) is a lambda.
	// Wait — what about `{ a }:b`? `}` is not an ident, so that's fine.
	// What about `a:1` vs `a: 1`? With space, `l.src[bodyStart]` is `' '`, which is NOT a URI body char, so `i == bodyStart` and returns `start` (ident + colon)!
	// What about `foo:bar` in Nix? Nix literally parses `foo:bar` as a URI string `"foo:bar"`!
	// Wait: what if someone writes `x:x+1`? In Nix that's a URI `x:x+1`!
	// Wait: what if `bodyStart` starts with `/`? Like `http://...`, `file:///...` — valid URI!
	return i
}

func keywordKind(b []byte) TokenKind {
	switch len(b) {
	case 2:
		if b[0] == 'i' && b[1] == 'f' {
			return TokIf
		}
		if b[0] == 'i' && b[1] == 'n' {
			return TokIn
		}
		if b[0] == 'o' && b[1] == 'r' {
			return TokOr
		}
	case 3:
		if string(b) == "let" {
			return TokLet
		}
		if string(b) == "rec" {
			return TokRec
		}
	case 4:
		if string(b) == "else" {
			return TokElse
		}
		if string(b) == "then" {
			return TokThen
		}
		if string(b) == "with" {
			return TokWith
		}
	case 6:
		if string(b) == "assert" {
			return TokAssert
		}
	case 7:
		if string(b) == "inherit" {
			return TokInherit
		}
	}
	return TokIdent
}
