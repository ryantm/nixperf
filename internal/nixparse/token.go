package nixparse

// TokenKind identifies a Nix lexical token.
type TokenKind uint8

const (
	TokEOF TokenKind = iota
	TokError

	// Literals & identifiers
	TokIdent
	TokInt
	TokFloat
	TokPath       // literal path segment or whole path without interpolation
	TokSearchPath // <nixpkgs>
	TokURI        // https://...

	// String & path interpolation delimiters/fragments
	TokStrStart    // "
	TokStrEnd      // "
	TokIndStrStart // ''
	TokIndStrEnd   // ''
	TokStrText     // literal chunk inside "..." or ''...''
	TokPathStart   // first chunk of an interpolated path e.g. ./foo/
	TokPathText    // subsequent literal chunk of an interpolated path
	TokPathEnd     // synthetic marker ending an interpolated path
	TokInterpStart // ${
	TokInterpEnd   // } closing a ${

	// Keywords
	TokAssert
	TokElse
	TokIf
	TokIn
	TokInherit
	TokLet
	TokOr
	TokRec
	TokThen
	TokWith

	// Operators & punctuation
	TokArrow    // ->
	TokOrOr     // ||
	TokAndAnd   // &&
	TokEq       // ==
	TokNeq      // !=
	TokLt       // <
	TokLeq      // <=
	TokGt       // >
	TokGeq      // >=
	TokUpdate   // //
	TokConcat   // ++
	TokPlus     // +
	TokMinus    // -
	TokStar     // *
	TokSlash    // /
	TokNot      // !
	TokQuestion // ?
	TokDot      // .
	TokEllipsis // ...
	TokComma    // ,
	TokSemi     // ;
	TokColon    // :
	TokAssign   // =
	TokAt       // @
	TokLParen   // (
	TokRParen   // )
	TokLBrack   // [
	TokRBrack   // ]
	TokLBrace   // {
	TokRBrace   // }
)

// Token represents a single lexed Nix token.
type Token struct {
	Kind  TokenKind
	Start int
	End   int
}

func (k TokenKind) String() string {
	switch k {
	case TokEOF:
		return "EOF"
	case TokError:
		return "ERROR"
	case TokIdent:
		return "IDENT"
	case TokInt:
		return "INT"
	case TokFloat:
		return "FLOAT"
	case TokPath:
		return "PATH"
	case TokSearchPath:
		return "SPATH"
	case TokURI:
		return "URI"
	case TokStrStart:
		return `"`
	case TokStrEnd:
		return `"`
	case TokIndStrStart:
		return "''"
	case TokIndStrEnd:
		return "''"
	case TokStrText:
		return "STR_TEXT"
	case TokPathStart:
		return "PATH_START"
	case TokPathText:
		return "PATH_TEXT"
	case TokPathEnd:
		return "PATH_END"
	case TokInterpStart:
		return "${"
	case TokInterpEnd:
		return "}"
	case TokAssert:
		return "assert"
	case TokElse:
		return "else"
	case TokIf:
		return "if"
	case TokIn:
		return "in"
	case TokInherit:
		return "inherit"
	case TokLet:
		return "let"
	case TokOr:
		return "or"
	case TokRec:
		return "rec"
	case TokThen:
		return "then"
	case TokWith:
		return "with"
	case TokArrow:
		return "->"
	case TokOrOr:
		return "||"
	case TokAndAnd:
		return "&&"
	case TokEq:
		return "=="
	case TokNeq:
		return "!="
	case TokLt:
		return "<"
	case TokLeq:
		return "<="
	case TokGt:
		return ">"
	case TokGeq:
		return ">="
	case TokUpdate:
		return "//"
	case TokConcat:
		return "++"
	case TokPlus:
		return "+"
	case TokMinus:
		return "-"
	case TokStar:
		return "*"
	case TokSlash:
		return "/"
	case TokNot:
		return "!"
	case TokQuestion:
		return "?"
	case TokDot:
		return "."
	case TokEllipsis:
		return "..."
	case TokComma:
		return ","
	case TokSemi:
		return ";"
	case TokColon:
		return ":"
	case TokAssign:
		return "="
	case TokAt:
		return "@"
	case TokLParen:
		return "("
	case TokRParen:
		return ")"
	case TokLBrack:
		return "["
	case TokRBrack:
		return "]"
	case TokLBrace:
		return "{"
	case TokRBrace:
		return "}"
	default:
		return "?"
	}
}
