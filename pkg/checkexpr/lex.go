package checkexpr

import (
	"fmt"
	"strings"
	"unicode"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokIdent
	tokNumber
	tokString
	tokLParen
	tokRParen
	tokComma
	tokPlus
	tokMinus
	tokStar
	tokSlash
	tokEq
	tokNeq
	tokGe
	tokLe
	tokGt
	tokLt
	tokDoubleColon
	tokLBracket
	tokRBracket
)

type token struct {
	kind tokenKind
	text string // raw text for idents/numbers; already-unescaped value for strings
	pos  int
}

// ParseError reports a lexer/parser failure with the byte offset it occurred
// at, so callers can log a useful pointer into the original clause text.
type ParseError struct {
	Pos int
	Msg string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("checkexpr: %s (at byte %d)", e.Msg, e.Pos)
}

type lexer struct {
	input []rune
	pos   int
}

func newLexer(s string) *lexer {
	return &lexer{input: []rune(s)}
}

func (l *lexer) peekRune() (rune, bool) {
	if l.pos >= len(l.input) {
		return 0, false
	}
	return l.input[l.pos], true
}

func (l *lexer) skipSpace() {
	for l.pos < len(l.input) && unicode.IsSpace(l.input[l.pos]) {
		l.pos++
	}
}

// next returns the next token, or a tokEOF token once the input is exhausted.
func (l *lexer) next() (token, error) {
	l.skipSpace()
	start := l.pos
	r, ok := l.peekRune()
	if !ok {
		return token{kind: tokEOF, pos: start}, nil
	}

	switch {
	case r == '(':
		l.pos++
		return token{kind: tokLParen, pos: start}, nil
	case r == ')':
		l.pos++
		return token{kind: tokRParen, pos: start}, nil
	case r == ',':
		l.pos++
		return token{kind: tokComma, pos: start}, nil
	case r == '[':
		l.pos++
		return token{kind: tokLBracket, pos: start}, nil
	case r == ']':
		l.pos++
		return token{kind: tokRBracket, pos: start}, nil
	case r == '+':
		l.pos++
		return token{kind: tokPlus, pos: start}, nil
	case r == '-':
		l.pos++
		return token{kind: tokMinus, pos: start}, nil
	case r == '*':
		l.pos++
		return token{kind: tokStar, pos: start}, nil
	case r == '/':
		l.pos++
		return token{kind: tokSlash, pos: start}, nil
	case r == '=':
		l.pos++
		return token{kind: tokEq, pos: start}, nil
	case r == '<':
		l.pos++
		if next, ok := l.peekRune(); ok {
			if next == '>' {
				l.pos++
				return token{kind: tokNeq, pos: start}, nil
			}
			if next == '=' {
				l.pos++
				return token{kind: tokLe, pos: start}, nil
			}
		}
		return token{kind: tokLt, pos: start}, nil
	case r == '>':
		l.pos++
		if next, ok := l.peekRune(); ok && next == '=' {
			l.pos++
			return token{kind: tokGe, pos: start}, nil
		}
		return token{kind: tokGt, pos: start}, nil
	case r == '!':
		l.pos++
		if next, ok := l.peekRune(); ok && next == '=' {
			l.pos++
			return token{kind: tokNeq, pos: start}, nil
		}
		return token{}, &ParseError{Pos: start, Msg: "unexpected '!'"}
	case r == ':':
		l.pos++
		if next, ok := l.peekRune(); ok && next == ':' {
			l.pos++
			return token{kind: tokDoubleColon, pos: start}, nil
		}
		return token{}, &ParseError{Pos: start, Msg: "unexpected ':'"}
	case r == '\'':
		return l.lexString(start)
	case r == '"':
		return l.lexQuotedIdent(start)
	case unicode.IsDigit(r):
		return l.lexNumber(start)
	case isIdentStart(r):
		return l.lexIdent(start)
	default:
		return token{}, &ParseError{Pos: start, Msg: fmt.Sprintf("unexpected character %q", r)}
	}
}

func isIdentStart(r rune) bool {
	return unicode.IsLetter(r) || r == '_'
}

func isIdentPart(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}

func (l *lexer) lexIdent(start int) (token, error) {
	for l.pos < len(l.input) && isIdentPart(l.input[l.pos]) {
		l.pos++
	}
	return token{kind: tokIdent, text: string(l.input[start:l.pos]), pos: start}, nil
}

func (l *lexer) lexNumber(start int) (token, error) {
	for l.pos < len(l.input) && unicode.IsDigit(l.input[l.pos]) {
		l.pos++
	}
	if l.pos < len(l.input) && l.input[l.pos] == '.' {
		l.pos++
		for l.pos < len(l.input) && unicode.IsDigit(l.input[l.pos]) {
			l.pos++
		}
	}
	// Scientific notation, e.g. 1e10 / 1.5e-3 — rare in CHECK literals but cheap to support.
	if l.pos < len(l.input) && (l.input[l.pos] == 'e' || l.input[l.pos] == 'E') {
		save := l.pos
		l.pos++
		if l.pos < len(l.input) && (l.input[l.pos] == '+' || l.input[l.pos] == '-') {
			l.pos++
		}
		digitsStart := l.pos
		for l.pos < len(l.input) && unicode.IsDigit(l.input[l.pos]) {
			l.pos++
		}
		if l.pos == digitsStart {
			l.pos = save // false alarm — rewind to before the 'e'/'E'
		}
	}
	return token{kind: tokNumber, text: string(l.input[start:l.pos]), pos: start}, nil
}

// lexString reads a single-quoted SQL string literal, unescaping ” as an
// embedded single quote (the only escape form standard-conforming Postgres
// output uses for check_clause text).
func (l *lexer) lexString(start int) (token, error) {
	l.pos++ // skip opening quote
	var sb strings.Builder
	for {
		r, ok := l.peekRune()
		if !ok {
			return token{}, &ParseError{Pos: start, Msg: "unterminated string literal"}
		}
		if r == '\'' {
			l.pos++
			if next, ok := l.peekRune(); ok && next == '\'' {
				sb.WriteRune('\'')
				l.pos++
				continue
			}
			break
		}
		sb.WriteRune(r)
		l.pos++
	}
	return token{kind: tokString, text: sb.String(), pos: start}, nil
}

// lexQuotedIdent reads a double-quoted identifier (preserves case, allows
// otherwise-reserved characters). Postgres escapes an embedded `"` as `""`.
func (l *lexer) lexQuotedIdent(start int) (token, error) {
	l.pos++ // skip opening quote
	var sb strings.Builder
	for {
		r, ok := l.peekRune()
		if !ok {
			return token{}, &ParseError{Pos: start, Msg: "unterminated quoted identifier"}
		}
		if r == '"' {
			l.pos++
			if next, ok := l.peekRune(); ok && next == '"' {
				sb.WriteRune('"')
				l.pos++
				continue
			}
			break
		}
		sb.WriteRune(r)
		l.pos++
	}
	return token{kind: tokIdent, text: sb.String(), pos: start}, nil
}
