package checkexpr

import "strings"

// Parse parses a single Postgres CHECK-constraint clause (as returned by
// information_schema.check_constraints.check_clause) into an Expr tree.
//
// The grammar is intentionally narrow — only what that deparsed text
// actually contains: boolean AND/OR/NOT, the five comparison operators,
// IN (...), BETWEEN ... AND ..., IS [NOT] NULL, +-*/ arithmetic, ::casts,
// and identifier/number/string/boolean literals. Anything else (function
// calls, CASE, subqueries) returns a *ParseError, a clean refusal to guess —
// callers treat a parse error exactly like any other unsupported shape and
// fall back to deed's existing un-ruled column generation.
func Parse(clause string) (Expr, error) {
	p := &parser{lex: newLexer(clause)}
	if err := p.advance(); err != nil {
		return nil, err
	}
	expr, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.tok.kind != tokEOF {
		return nil, &ParseError{Pos: p.tok.pos, Msg: "unexpected trailing input"}
	}
	return expr, nil
}

type parser struct {
	lex *lexer
	tok token
}

func (p *parser) advance() error {
	tok, err := p.lex.next()
	if err != nil {
		return err
	}
	p.tok = tok
	return nil
}

// isKeyword reports whether the current token is an identifier matching kw
// (case-insensitive), the usual way SQL keywords show up in this grammar —
// there's no separate keyword lexer state.
func (p *parser) isKeyword(kw string) bool {
	return p.tok.kind == tokIdent && strings.EqualFold(p.tok.text, kw)
}

func (p *parser) expect(k tokenKind, msg string) error {
	if p.tok.kind != k {
		return &ParseError{Pos: p.tok.pos, Msg: msg}
	}
	return p.advance()
}

func (p *parser) parseOr() (Expr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.isKeyword("OR") {
		if err := p.advance(); err != nil {
			return nil, err
		}
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: "OR", Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseAnd() (Expr, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.isKeyword("AND") {
		if err := p.advance(); err != nil {
			return nil, err
		}
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: "AND", Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseNot() (Expr, error) {
	if p.isKeyword("NOT") {
		if err := p.advance(); err != nil {
			return nil, err
		}
		x, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: "NOT", X: x}, nil
	}
	return p.parsePredicate()
}

// parsePredicate parses one Additive operand, then optionally one of:
// a comparison operator + another Additive, `[NOT] IN (...)`,
// `[NOT] BETWEEN ... AND ...`, or `IS [NOT] NULL`.
func (p *parser) parsePredicate() (Expr, error) {
	x, err := p.parseAdditive()
	if err != nil {
		return nil, err
	}

	switch {
	case p.tok.kind == tokEq, p.tok.kind == tokNeq, p.tok.kind == tokGe,
		p.tok.kind == tokLe, p.tok.kind == tokGt, p.tok.kind == tokLt:
		op := compOpText(p.tok.kind)
		if err := p.advance(); err != nil {
			return nil, err
		}
		right, err := p.parseComparisonRHS()
		if err != nil {
			return nil, err
		}
		return &BinaryExpr{Op: op, Left: x, Right: right}, nil

	case p.isKeyword("IN"):
		return p.parseIn(x, false)

	case p.isKeyword("BETWEEN"):
		return p.parseBetween(x, false)

	case p.isKeyword("NOT"):
		// Lookahead for "NOT IN"/"NOT BETWEEN" — a bare trailing NOT here
		// (e.g. "x NOT") is always a syntax error.
		save := *p.lex
		saveTok := p.tok
		if err := p.advance(); err != nil {
			return nil, err
		}
		switch {
		case p.isKeyword("IN"):
			return p.parseIn(x, true)
		case p.isKeyword("BETWEEN"):
			return p.parseBetween(x, true)
		default:
			*p.lex = save
			p.tok = saveTok
			return x, nil
		}

	case p.isKeyword("IS"):
		if err := p.advance(); err != nil {
			return nil, err
		}
		not := false
		if p.isKeyword("NOT") {
			not = true
			if err := p.advance(); err != nil {
				return nil, err
			}
		}
		if !p.isKeyword("NULL") {
			return nil, &ParseError{Pos: p.tok.pos, Msg: "expected NULL after IS [NOT]"}
		}
		if err := p.advance(); err != nil {
			return nil, err
		}
		return &IsNullExpr{X: x, Not: not}, nil
	}

	return x, nil
}

// parseComparisonRHS parses the right-hand side of a comparison operator.
// Normally that's just another Additive expression, but Postgres's deparser
// rewrites `col IN (...)` as `col = ANY (ARRAY[...])`, so this special-cases
// `ANY (...)` / `SOME (...)` here, ahead of the plain parseAdditive path
// (which has no notion of ANY/SOME).
func (p *parser) parseComparisonRHS() (Expr, error) {
	if p.isKeyword("ANY") || p.isKeyword("SOME") {
		if err := p.advance(); err != nil {
			return nil, err
		}
		if err := p.expect(tokLParen, "expected '(' after ANY/SOME"); err != nil {
			return nil, err
		}
		inner, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		if err := p.expect(tokRParen, "expected ')' to close ANY/SOME"); err != nil {
			return nil, err
		}
		return &AnyExpr{Array: inner}, nil
	}
	return p.parseAdditive()
}

func compOpText(k tokenKind) string {
	switch k {
	case tokEq:
		return "="
	case tokNeq:
		return "<>"
	case tokGe:
		return ">="
	case tokLe:
		return "<="
	case tokGt:
		return ">"
	case tokLt:
		return "<"
	default:
		return ""
	}
}

func (p *parser) parseIn(x Expr, not bool) (Expr, error) {
	if err := p.advance(); err != nil { // consume IN
		return nil, err
	}
	if err := p.expect(tokLParen, "expected '(' after IN"); err != nil {
		return nil, err
	}
	var values []Expr
	for {
		v, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		values = append(values, v)
		if p.tok.kind == tokComma {
			if err := p.advance(); err != nil {
				return nil, err
			}
			continue
		}
		break
	}
	if err := p.expect(tokRParen, "expected ')' to close IN list"); err != nil {
		return nil, err
	}
	return &InExpr{X: x, Not: not, Values: values}, nil
}

func (p *parser) parseBetween(x Expr, not bool) (Expr, error) {
	if err := p.advance(); err != nil { // consume BETWEEN
		return nil, err
	}
	low, err := p.parseAdditive()
	if err != nil {
		return nil, err
	}
	if !p.isKeyword("AND") {
		return nil, &ParseError{Pos: p.tok.pos, Msg: "expected AND in BETWEEN"}
	}
	if err := p.advance(); err != nil {
		return nil, err
	}
	high, err := p.parseAdditive()
	if err != nil {
		return nil, err
	}
	return &BetweenExpr{X: x, Not: not, Low: low, High: high}, nil
}

func (p *parser) parseAdditive() (Expr, error) {
	left, err := p.parseMultiplicative()
	if err != nil {
		return nil, err
	}
	for p.tok.kind == tokPlus || p.tok.kind == tokMinus {
		op := "+"
		if p.tok.kind == tokMinus {
			op = "-"
		}
		if err := p.advance(); err != nil {
			return nil, err
		}
		right, err := p.parseMultiplicative()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseMultiplicative() (Expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.tok.kind == tokStar || p.tok.kind == tokSlash {
		op := "*"
		if p.tok.kind == tokSlash {
			op = "/"
		}
		if err := p.advance(); err != nil {
			return nil, err
		}
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseUnary() (Expr, error) {
	if p.tok.kind == tokMinus {
		if err := p.advance(); err != nil {
			return nil, err
		}
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: "-", X: x}, nil
	}
	return p.parseCast()
}

func (p *parser) parseCast() (Expr, error) {
	x, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for p.tok.kind == tokDoubleColon {
		if err := p.advance(); err != nil {
			return nil, err
		}
		typeName, err := p.parseTypeName()
		if err != nil {
			return nil, err
		}
		x = &Cast{X: x, Type: typeName}
	}
	return x, nil
}

// typeNameStop is the set of identifier-shaped keywords that can legally
// follow a cast's type name — hitting one of these ends the type name
// (matters for multi-word types like `character varying`, which would
// otherwise be ambiguous with e.g. `x::boolean and y`).
var typeNameStop = map[string]bool{
	"AND": true, "OR": true, "NOT": true, "IN": true, "BETWEEN": true,
	"IS": true, "ANY": true, "SOME": true, "NULL": true, "TRUE": true, "FALSE": true,
}

// parseTypeName consumes a cast's target type, including multi-word forms
// (`character varying`), parenthesized type parameters (`numeric(10,2)`),
// and trailing array brackets (`text[]`). The type text itself is discarded
// by analysis — the column's real Postgres type is already known from
// models.Column — so this only needs to consume the right tokens cleanly
// for realistic cast forms, with no need to validate or interpret them.
func (p *parser) parseTypeName() (string, error) {
	if p.tok.kind != tokIdent {
		return "", &ParseError{Pos: p.tok.pos, Msg: "expected type name after '::'"}
	}
	var sb strings.Builder
	sb.WriteString(p.tok.text)
	if err := p.advance(); err != nil {
		return "", err
	}
	for p.tok.kind == tokIdent && !typeNameStop[strings.ToUpper(p.tok.text)] {
		sb.WriteByte(' ')
		sb.WriteString(p.tok.text)
		if err := p.advance(); err != nil {
			return "", err
		}
	}
	if p.tok.kind == tokLParen {
		depth := 0
		for {
			switch p.tok.kind {
			case tokLParen:
				depth++
				sb.WriteByte('(')
			case tokRParen:
				depth--
				sb.WriteByte(')')
			case tokComma:
				sb.WriteByte(',')
			case tokEOF:
				return "", &ParseError{Pos: p.tok.pos, Msg: "unterminated type parameters"}
			default:
				sb.WriteString(p.tok.text)
			}
			if err := p.advance(); err != nil {
				return "", err
			}
			if depth == 0 {
				break
			}
		}
	}
	for p.tok.kind == tokLBracket {
		if err := p.advance(); err != nil {
			return "", err
		}
		if err := p.expect(tokRBracket, "expected ']' in array type"); err != nil {
			return "", err
		}
		sb.WriteString("[]")
	}
	return sb.String(), nil
}

func (p *parser) parsePrimary() (Expr, error) {
	switch {
	case p.tok.kind == tokLParen:
		if err := p.advance(); err != nil {
			return nil, err
		}
		x, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if err := p.expect(tokRParen, "expected ')'"); err != nil {
			return nil, err
		}
		return x, nil

	case p.tok.kind == tokNumber:
		n := &NumberLit{Text: p.tok.text}
		if err := p.advance(); err != nil {
			return nil, err
		}
		return n, nil

	case p.tok.kind == tokString:
		s := &StringLit{Value: p.tok.text}
		if err := p.advance(); err != nil {
			return nil, err
		}
		return s, nil

	case p.isKeyword("TRUE"):
		if err := p.advance(); err != nil {
			return nil, err
		}
		return &BoolLit{Value: true}, nil

	case p.isKeyword("FALSE"):
		if err := p.advance(); err != nil {
			return nil, err
		}
		return &BoolLit{Value: false}, nil

	case p.isKeyword("ARRAY"):
		return p.parseArrayLit()

	case p.tok.kind == tokIdent:
		id := &Ident{Name: p.tok.text}
		if err := p.advance(); err != nil {
			return nil, err
		}
		return id, nil

	default:
		return nil, &ParseError{Pos: p.tok.pos, Msg: "expected an expression"}
	}
}

// parseArrayLit parses `ARRAY[v1, v2, ...]`, including the degenerate empty
// `ARRAY[]` form.
func (p *parser) parseArrayLit() (Expr, error) {
	if err := p.advance(); err != nil { // consume ARRAY
		return nil, err
	}
	if err := p.expect(tokLBracket, "expected '[' after ARRAY"); err != nil {
		return nil, err
	}
	var elements []Expr
	if p.tok.kind != tokRBracket {
		for {
			v, err := p.parseAdditive()
			if err != nil {
				return nil, err
			}
			elements = append(elements, v)
			if p.tok.kind == tokComma {
				if err := p.advance(); err != nil {
					return nil, err
				}
				continue
			}
			break
		}
	}
	if err := p.expect(tokRBracket, "expected ']' to close ARRAY literal"); err != nil {
		return nil, err
	}
	return &ArrayLit{Elements: elements}, nil
}
