package nixparse

import (
	"fmt"
	"os"
)

// ParseBytes parses Nix source bytes into a File AST.
func ParseBytes(path string, src []byte) *File {
	lines := NewLineIndex(src)
	tokens, comments, lexErrs := lex(src, lines)
	p := &parser{
		src:    src,
		lines:  lines,
		tokens: tokens,
		errors: lexErrs,
	}
	var root Expr
	if p.cur().Kind != TokEOF {
		root = p.parseExpr()
		if p.cur().Kind != TokEOF {
			p.errorAt(p.cur(), fmt.Sprintf("unexpected token %s after expression", p.cur().Kind))
		}
	}
	return &File{
		Path:     path,
		Src:      src,
		Lines:    lines,
		Root:     root,
		Comments: comments,
		Errors:   p.errors,
	}
}

// ParseFile reads and parses a Nix file from disk.
func ParseFile(path string) (*File, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseBytes(path, src), nil
}

const maxParseDepth = 2048

type parser struct {
	src        []byte
	lines      *LineIndex
	tokens     []Token
	pos        int
	depth      int
	depthAbort bool
	errors     []ParseError
}

func (p *parser) cur() Token {
	if p.pos >= len(p.tokens) {
		return p.tokens[len(p.tokens)-1]
	}
	return p.tokens[p.pos]
}

func (p *parser) peek(delta int) Token {
	idx := p.pos + delta
	if idx < 0 {
		idx = 0
	}
	if idx >= len(p.tokens) {
		return p.tokens[len(p.tokens)-1]
	}
	return p.tokens[idx]
}

func (p *parser) advance() Token {
	tok := p.cur()
	if p.pos < len(p.tokens)-1 {
		p.pos++
	}
	return tok
}

func (p *parser) slice(tok Token) string {
	return string(p.src[tok.Start:tok.End])
}

func (p *parser) errorAt(tok Token, msg string) {
	// Avoid flooding duplicate errors at the exact same offset.
	if len(p.errors) > 0 && p.errors[len(p.errors)-1].Offset == tok.Start {
		return
	}
	p.errors = append(p.errors, ParseError{
		Offset:  tok.Start,
		Pos:     p.lines.LineCol(tok.Start),
		Message: msg,
	})
}

func (p *parser) expect(k TokenKind) Token {
	tok := p.cur()
	if tok.Kind == k {
		return p.advance()
	}
	p.errorAt(tok, fmt.Sprintf("expected %s, got %s", k, tok.Kind))
	return tok
}

func (p *parser) parseExpr() Expr {
	if p.depthAbort {
		return nil
	}
	p.depth++
	if p.depth > maxParseDepth {
		p.depth--
		p.depthAbort = true
		p.errorAt(p.cur(), "maximum expression nesting depth exceeded")
		return nil
	}
	defer func() { p.depth-- }()

	tok := p.cur()
	switch tok.Kind {
	case TokAssert:
		return p.parseAssert()
	case TokWith:
		return p.parseWith()
	case TokIf:
		return p.parseIf()
	case TokLet:
		if p.peek(1).Kind != TokLBrace {
			return p.parseLet()
		}
	case TokIdent:
		next := p.peek(1).Kind
		if next == TokColon {
			return p.parseSimpleLambda()
		}
		if next == TokAt && p.peek(2).Kind == TokLBrace {
			return p.parseAtFormalLambda()
		}
	case TokLBrace:
		if p.isFormalLambda() {
			return p.parseFormalLambda("")
		}
	}
	return p.parseOp(1)
}

func (p *parser) parseAssert() Expr {
	start := p.advance().Start
	cond := p.parseExpr()
	p.expect(TokSemi)
	body := p.parseExpr()
	return &AssertExpr{
		Span: Span{Start: start, End: exprEnd(body, p.cur().Start)},
		Cond: cond,
		Body: body,
	}
}

func (p *parser) parseWith() Expr {
	start := p.advance().Start
	ns := p.parseExpr()
	p.expect(TokSemi)
	body := p.parseExpr()
	return &WithExpr{
		Span:      Span{Start: start, End: exprEnd(body, p.cur().Start)},
		Namespace: ns,
		Body:      body,
	}
}

func (p *parser) parseIf() Expr {
	start := p.advance().Start
	cond := p.parseExpr()
	p.expect(TokThen)
	thenExpr := p.parseExpr()
	p.expect(TokElse)
	elseExpr := p.parseExpr()
	return &IfExpr{
		Span: Span{Start: start, End: exprEnd(elseExpr, p.cur().Start)},
		Cond: cond,
		Then: thenExpr,
		Else: elseExpr,
	}
}

func (p *parser) parseLet() Expr {
	start := p.advance().Start
	bindings := p.parseBindings(TokIn)
	p.expect(TokIn)
	body := p.parseExpr()
	return &LetExpr{
		Span:     Span{Start: start, End: exprEnd(body, p.cur().Start)},
		Bindings: bindings,
		Body:     body,
	}
}

func (p *parser) parseSimpleLambda() Expr {
	idTok := p.advance()
	p.advance() // ':'
	body := p.parseExpr()
	return &LambdaExpr{
		Span:  Span{Start: idTok.Start, End: exprEnd(body, p.cur().Start)},
		Param: p.slice(idTok),
		Body:  body,
	}
}

func (p *parser) parseAtFormalLambda() Expr {
	idTok := p.advance()
	p.advance() // '@'
	lam := p.parseFormalLambda(p.slice(idTok))
	lam.Span.Start = idTok.Start
	return lam
}

// isFormalLambda checks whether the current `{` opens a lambda parameter pattern
// (`{ ... }: body` or `{ ... }@ident: body`) rather than an attribute set.
func (p *parser) isFormalLambda() bool {
	if p.cur().Kind != TokLBrace {
		return false
	}
	// O(1) fast path: a valid formal parameter list can only begin with `}`, `...`,
	// or `ident` followed by `,`, `?`, or `}`. All attrset forms (`{ inherit ...`,
	// `{ a = ...`, `{ a.b = ...`, `{ "a" = ...`, `{ ${a} = ...`, `{ or = ...`) exit immediately.
	k1 := p.peek(1).Kind
	switch k1 {
	case TokRBrace:
		k2 := p.peek(2).Kind
		if k2 == TokColon {
			return true
		}
		return k2 == TokAt && p.peek(3).Kind == TokIdent && p.peek(4).Kind == TokColon
	case TokEllipsis:
		// fall through to brace-match check
	case TokIdent:
		k2 := p.peek(2).Kind
		if k2 != TokComma && k2 != TokQuestion && k2 != TokRBrace {
			return false
		}
	default:
		return false
	}

	depth := 0
	for i := p.pos; i < len(p.tokens); i++ {
		k := p.tokens[i].Kind
		if k == TokEOF {
			return false
		}
		switch k {
		case TokLBrace, TokInterpStart:
			depth++
		case TokRBrace, TokInterpEnd:
			depth--
			if depth == 0 {
				next := p.tokens[min(i+1, len(p.tokens)-1)].Kind
				if next == TokColon {
					return true
				}
				if next == TokAt &&
					i+3 < len(p.tokens) &&
					p.tokens[i+2].Kind == TokIdent &&
					p.tokens[i+3].Kind == TokColon {
					return true
				}
				return false
			}
		}
	}
	return false
}

func (p *parser) parseFormalLambda(atParam string) *LambdaExpr {
	start := p.expect(TokLBrace).Start
	var formals []Formal
	hasEllipsis := false

	for p.cur().Kind != TokRBrace && p.cur().Kind != TokEOF && !p.depthAbort {
		if p.cur().Kind == TokEllipsis {
			p.advance()
			hasEllipsis = true
			break
		}
		if p.cur().Kind != TokIdent {
			p.errorAt(p.cur(), fmt.Sprintf("expected formal parameter name, got %s", p.cur().Kind))
			p.advance()
			continue
		}
		nameTok := p.advance()
		f := Formal{
			Span: Span{Start: nameTok.Start, End: nameTok.End},
			Name: p.slice(nameTok),
		}
		if p.cur().Kind == TokQuestion {
			p.advance()
			f.Default = p.parseExpr()
			f.Span.End = exprEnd(f.Default, p.cur().Start)
		}
		formals = append(formals, f)
		if p.cur().Kind == TokComma {
			p.advance()
		} else {
			break
		}
	}
	p.expect(TokRBrace)
	if atParam == "" && p.cur().Kind == TokAt {
		p.advance()
		idTok := p.expect(TokIdent)
		atParam = p.slice(idTok)
	}
	p.expect(TokColon)
	body := p.parseExpr()
	return &LambdaExpr{
		Span:        Span{Start: start, End: exprEnd(body, p.cur().Start)},
		Param:       atParam,
		HasFormals:  true,
		Formals:     formals,
		HasEllipsis: hasEllipsis,
		Body:        body,
	}
}

// Operator precedence table matching Nix's Bison grammar (parser.y).
// 1:  -> (right)
// 2:  || (left)
// 3:  && (left)
// 4:  == != (non-assoc/left)
// 5:  < <= > >= (non-assoc/left)
// 6:  // (right)
// 7:  ! (unary prefix)
// 8:  + - (left)
// 9:  * / (left)
// 10: ++ (right)
// 11: ? (hasAttr, non-assoc)
// 12: - (unary negate)
// 13: application
type opAssoc uint8

const (
	assocLeft opAssoc = iota
	assocRight
	assocNon
)

func binaryPrec(k TokenKind) (prec int, assoc opAssoc) {
	switch k {
	case TokArrow:
		return 1, assocRight
	case TokOrOr:
		return 2, assocLeft
	case TokAndAnd:
		return 3, assocLeft
	case TokEq, TokNeq:
		return 4, assocNon
	case TokLt, TokLeq, TokGt, TokGeq:
		return 5, assocNon
	case TokUpdate:
		return 6, assocRight
	case TokPlus, TokMinus:
		return 8, assocLeft
	case TokStar, TokSlash:
		return 9, assocLeft
	case TokConcat:
		return 10, assocRight
	case TokQuestion:
		return 11, assocLeft
	default:
		return 0, assocLeft
	}
}

func (p *parser) parseOp(minPrec int) Expr {
	if p.depthAbort {
		return nil
	}
	p.depth++
	if p.depth > maxParseDepth {
		p.depth--
		p.depthAbort = true
		p.errorAt(p.cur(), "maximum expression nesting depth exceeded")
		return nil
	}
	defer func() { p.depth-- }()

	var left Expr
	switch p.cur().Kind {
	case TokNot:
		opTok := p.advance()
		operand := p.parseOp(7)
		left = &UnaryExpr{
			Span: Span{Start: opTok.Start, End: exprEnd(operand, opTok.End)},
			Op:   TokNot,
			Expr: operand,
		}
	case TokMinus:
		opTok := p.advance()
		operand := p.parseOp(12)
		left = &UnaryExpr{
			Span: Span{Start: opTok.Start, End: exprEnd(operand, opTok.End)},
			Op:   TokMinus,
			Expr: operand,
		}
	default:
		left = p.parseApp()
	}

	lastNonAssocPrec := 0
	for !p.depthAbort {
		tok := p.cur()
		prec, assoc := binaryPrec(tok.Kind)
		if prec == 0 || prec < minPrec {
			break
		}
		if assoc == assocNon && lastNonAssocPrec == prec {
			p.errorAt(tok, fmt.Sprintf("non-associative operator %s cannot be chained", tok.Kind))
		}
		p.advance()
		if tok.Kind == TokQuestion {
			path := p.parseAttrPath()
			end := tok.End
			if len(path) > 0 {
				end = path[len(path)-1].Span.End
			}
			left = &HasAttrExpr{
				Span:   Span{Start: exprStart(left, tok.Start), End: end},
				Target: left,
				Path:   path,
			}
			lastNonAssocPrec = 0
			continue
		}
		nextMin := prec + 1
		if assoc == assocRight {
			nextMin = prec
		}
		right := p.parseOp(nextMin)
		left = &BinaryExpr{
			Span:  Span{Start: exprStart(left, tok.Start), End: exprEnd(right, tok.End)},
			Op:    tok.Kind,
			Left:  left,
			Right: right,
		}
		if assoc == assocNon {
			lastNonAssocPrec = prec
		} else {
			lastNonAssocPrec = 0
		}
	}
	return left
}

func (p *parser) parseApp() Expr {
	fn := p.parseSelect()
	if fn == nil {
		return nil
	}
	for !p.depthAbort {
		if !p.canStartSimple() {
			break
		}
		arg := p.parseSelect()
		if arg == nil {
			break
		}
		fn = &AppExpr{
			Span: Span{Start: fn.GetSpan().Start, End: arg.GetSpan().End},
			Fn:   fn,
			Arg:  arg,
		}
	}
	return fn
}

func (p *parser) parseSelect() Expr {
	if p.depthAbort {
		return nil
	}
	p.depth++
	if p.depth > maxParseDepth {
		p.depth--
		p.depthAbort = true
		p.errorAt(p.cur(), "maximum expression nesting depth exceeded")
		return nil
	}
	defer func() { p.depth-- }()

	target := p.parseSimple()
	if target == nil {
		return nil
	}
	if p.cur().Kind == TokOr {
		// Legacy Nix `expr_simple OR_KW` (`f or`, `f a or`, `[ f or ]`, `a.b or f or 1`).
		orTok := p.advance()
		return &AppExpr{
			Span: Span{Start: target.GetSpan().Start, End: orTok.End},
			Fn:   target,
			Arg:  &Ident{Span: Span{Start: orTok.Start, End: orTok.End}, Name: "or"},
		}
	}
	if p.cur().Kind != TokDot {
		return target
	}
	p.advance() // '.'
	path := p.parseAttrPath()
	end := target.GetSpan().End
	if len(path) > 0 {
		end = path[len(path)-1].Span.End
	}
	var def Expr
	if p.cur().Kind == TokOr {
		p.advance()
		def = p.parseSelect()
		end = exprEnd(def, end)
	}
	return &SelectExpr{
		Span:    Span{Start: target.GetSpan().Start, End: end},
		Target:  target,
		Path:    path,
		Default: def,
	}
}

func (p *parser) canStartSimple() bool {
	switch p.cur().Kind {
	case TokIdent, TokInt, TokFloat, TokPath, TokPathStart, TokSearchPath, TokURI,
		TokStrStart, TokIndStrStart, TokLParen, TokLBrack, TokLBrace, TokRec:
		return true
	case TokLet:
		return p.peek(1).Kind == TokLBrace
	default:
		return false
	}
}

func (p *parser) parseSimple() Expr {
	tok := p.cur()
	switch tok.Kind {
	case TokIdent:
		p.advance()
		return &Ident{Span: Span{Start: tok.Start, End: tok.End}, Name: p.slice(tok)}
	case TokInt:
		p.advance()
		return &IntLit{Span: Span{Start: tok.Start, End: tok.End}, Raw: p.slice(tok)}
	case TokFloat:
		p.advance()
		return &FloatLit{Span: Span{Start: tok.Start, End: tok.End}, Raw: p.slice(tok)}
	case TokPath:
		p.advance()
		return &PathExpr{
			Span: Span{Start: tok.Start, End: tok.End},
			Parts: []StringPart{{
				Span: Span{Start: tok.Start, End: tok.End},
				Text: p.slice(tok),
			}},
		}
	case TokPathStart:
		return p.parseInterpPath()
	case TokSearchPath:
		p.advance()
		return &SearchPath{Span: Span{Start: tok.Start, End: tok.End}, Raw: p.slice(tok)}
	case TokURI:
		p.advance()
		return &URIExpr{Span: Span{Start: tok.Start, End: tok.End}, Raw: p.slice(tok)}
	case TokStrStart:
		return p.parseString(false)
	case TokIndStrStart:
		return p.parseString(true)
	case TokLParen:
		start := p.advance().Start
		inner := p.parseExpr()
		endTok := p.expect(TokRParen)
		return &ParenExpr{
			Span: Span{Start: start, End: endTok.End},
			Expr: inner,
		}
	case TokLBrack:
		return p.parseList()
	case TokLBrace:
		return p.parseAttrSet(false, false, Span{})
	case TokRec:
		recTok := p.advance()
		return p.parseAttrSet(true, false, Span{Start: recTok.Start, End: recTok.End})
	case TokLet:
		if p.peek(1).Kind == TokLBrace {
			letTok := p.advance()
			return p.parseAttrSet(false, true, Span{Start: letTok.Start, End: letTok.End})
		}
	}
	p.errorAt(tok, fmt.Sprintf("unexpected token %s", tok.Kind))
	if tok.Kind != TokEOF {
		p.advance()
	}
	return nil
}

func (p *parser) parseString(indented bool) *StringExpr {
	startTok := p.advance()
	endKind := TokStrEnd
	if indented {
		endKind = TokIndStrEnd
	}
	var parts []StringPart
	for p.cur().Kind != endKind && p.cur().Kind != TokEOF && !p.depthAbort {
		switch p.cur().Kind {
		case TokStrText:
			t := p.advance()
			parts = append(parts, StringPart{
				Span: Span{Start: t.Start, End: t.End},
				Text: p.slice(t),
			})
		case TokInterpStart:
			iStart := p.advance().Start
			expr := p.parseExpr()
			iEnd := p.expect(TokInterpEnd).End
			parts = append(parts, StringPart{
				Span:   Span{Start: iStart, End: iEnd},
				IsExpr: true,
				Expr:   expr,
			})
		default:
			p.errorAt(p.cur(), fmt.Sprintf("unexpected token %s in string", p.cur().Kind))
			p.advance()
		}
	}
	endTok := p.expect(endKind)
	return &StringExpr{
		Span:     Span{Start: startTok.Start, End: endTok.End},
		Indented: indented,
		Parts:    parts,
	}
}

func (p *parser) parseInterpPath() *PathExpr {
	startTok := p.advance()
	parts := []StringPart{{
		Span: Span{Start: startTok.Start, End: startTok.End},
		Text: p.slice(startTok),
	}}
	endPos := startTok.End
	for p.cur().Kind != TokPathEnd && p.cur().Kind != TokEOF && !p.depthAbort {
		switch p.cur().Kind {
		case TokPathText:
			t := p.advance()
			parts = append(parts, StringPart{
				Span: Span{Start: t.Start, End: t.End},
				Text: p.slice(t),
			})
			endPos = t.End
		case TokInterpStart:
			iStart := p.advance().Start
			expr := p.parseExpr()
			iEnd := p.expect(TokInterpEnd).End
			parts = append(parts, StringPart{
				Span:   Span{Start: iStart, End: iEnd},
				IsExpr: true,
				Expr:   expr,
			})
			endPos = iEnd
		default:
			p.errorAt(p.cur(), fmt.Sprintf("unexpected token %s in path", p.cur().Kind))
			p.advance()
		}
	}
	if p.cur().Kind == TokPathEnd {
		p.advance()
	}
	return &PathExpr{
		Span:  Span{Start: startTok.Start, End: endPos},
		Parts: parts,
	}
}

func (p *parser) parseList() *ListExpr {
	start := p.advance().Start // '['
	var elems []Expr
	for p.cur().Kind != TokRBrack && p.cur().Kind != TokEOF && !p.depthAbort {
		if !p.canStartSimple() {
			p.errorAt(p.cur(), fmt.Sprintf("unexpected token %s in list", p.cur().Kind))
			p.advance()
			continue
		}
		el := p.parseSelect()
		if el != nil {
			elems = append(elems, el)
		}
	}
	endTok := p.expect(TokRBrack)
	return &ListExpr{
		Span:  Span{Start: start, End: endTok.End},
		Elems: elems,
	}
}

func (p *parser) parseAttrSet(isRec, isLegacy bool, prefixSpan Span) *AttrSetExpr {
	openTok := p.expect(TokLBrace)
	start := openTok.Start
	if isRec || isLegacy {
		start = prefixSpan.Start
	}
	bindings := p.parseBindings(TokRBrace)
	closeTok := p.expect(TokRBrace)
	return &AttrSetExpr{
		Span:     Span{Start: start, End: closeTok.End},
		Rec:      isRec,
		Legacy:   isLegacy,
		RecSpan:  prefixSpan,
		Bindings: bindings,
	}
}

func (p *parser) parseBindings(stopKind TokenKind) []Binding {
	var bindings []Binding
	for p.cur().Kind != stopKind && p.cur().Kind != TokEOF && !p.depthAbort {
		if p.cur().Kind == TokInherit {
			bindings = append(bindings, p.parseInherit())
			continue
		}
		if !p.canStartAttr() {
			p.errorAt(p.cur(), fmt.Sprintf("expected binding or %s, got %s", stopKind, p.cur().Kind))
			p.advance()
			continue
		}
		start := p.cur().Start
		path := p.parseAttrPath()
		p.expect(TokAssign)
		val := p.parseExpr()
		semi := p.expect(TokSemi)
		bindings = append(bindings, &AttrBinding{
			Span:  Span{Start: start, End: semi.End},
			Path:  path,
			Value: val,
		})
	}
	return bindings
}

func (p *parser) parseInherit() *InheritBinding {
	start := p.advance().Start // 'inherit'
	var from Expr
	if p.cur().Kind == TokLParen {
		p.advance()
		from = p.parseExpr()
		p.expect(TokRParen)
	}
	var attrs []AttrSegment
	for p.cur().Kind != TokSemi && p.cur().Kind != TokEOF && !p.depthAbort {
		if !p.canStartAttr() {
			p.errorAt(p.cur(), fmt.Sprintf("expected attribute name in inherit, got %s", p.cur().Kind))
			p.advance()
			continue
		}
		attrs = append(attrs, p.parseAttrSegment())
	}
	semi := p.expect(TokSemi)
	return &InheritBinding{
		Span:  Span{Start: start, End: semi.End},
		From:  from,
		Attrs: attrs,
	}
}

func (p *parser) canStartAttr() bool {
	switch p.cur().Kind {
	case TokIdent, TokOr, TokStrStart, TokInterpStart:
		return true
	default:
		return false
	}
}

func (p *parser) parseAttrPath() []AttrSegment {
	var segs []AttrSegment
	segs = append(segs, p.parseAttrSegment())
	for p.cur().Kind == TokDot {
		p.advance()
		segs = append(segs, p.parseAttrSegment())
	}
	return segs
}

func (p *parser) parseAttrSegment() AttrSegment {
	tok := p.cur()
	switch tok.Kind {
	case TokIdent, TokOr:
		p.advance()
		return AttrSegment{
			Span:   Span{Start: tok.Start, End: tok.End},
			Static: p.slice(tok),
		}
	case TokStrStart:
		str := p.parseString(false)
		if lit, ok := str.StaticString(); ok {
			return AttrSegment{
				Span:   str.Span,
				Static: lit,
			}
		}
		return AttrSegment{
			Span:      str.Span,
			IsDynamic: true,
			Dynamic:   str,
		}
	case TokInterpStart:
		start := p.advance().Start
		expr := p.parseExpr()
		end := p.expect(TokInterpEnd).End
		return AttrSegment{
			Span:      Span{Start: start, End: end},
			IsDynamic: true,
			Dynamic:   expr,
		}
	default:
		p.errorAt(tok, fmt.Sprintf("expected attribute segment, got %s", tok.Kind))
		return AttrSegment{Span: Span{Start: tok.Start, End: tok.End}}
	}
}

func exprStart(e Expr, fallback int) int {
	if e != nil {
		return e.GetSpan().Start
	}
	return fallback
}

func exprEnd(e Expr, fallback int) int {
	if e != nil {
		return e.GetSpan().End
	}
	return fallback
}
