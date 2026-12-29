// Package checkexpr parses and analyzes Postgres CHECK-constraint clause
// text (the kind returned by information_schema.check_constraints.check_clause,
// deparsed the same way as pg_get_constraintdef — e.g.
// "((rate_percentage >= (0)::numeric) AND (rate_percentage <= (1)::numeric))").
//
// This is a purpose-built parser scoped to exactly that grammar: a plain
// boolean/comparison expression language, no subqueries, no function calls,
// no joins. It exists so deed stays free of cgo — a general-purpose parser
// (e.g. pganalyze/pg_query_go) wraps the real Postgres C parser via cgo,
// which breaks deed's CGO_ENABLED=0 cross-compilation story. See
// docs/algorithms.md for the full writeup, including why an SMT solver (the
// natural tool for arbitrary constraint satisfaction) was deliberately left
// out.
package checkexpr

import "fmt"

// Expr is any parsed node in a CHECK clause's expression tree.
type Expr interface {
	fmt.Stringer
	isExpr()
}

// BinaryExpr covers boolean combinators (AND, OR) and comparison/arithmetic
// operators (=, <>, <, <=, >, >=, +, -, *, /).
type BinaryExpr struct {
	Op    string
	Left  Expr
	Right Expr
}

func (*BinaryExpr) isExpr() {}
func (b *BinaryExpr) String() string {
	return fmt.Sprintf("(%s %s %s)", b.Left, b.Op, b.Right)
}

// UnaryExpr covers NOT and unary minus.
type UnaryExpr struct {
	Op string
	X  Expr
}

func (*UnaryExpr) isExpr()          {}
func (u *UnaryExpr) String() string { return fmt.Sprintf("(%s %s)", u.Op, u.X) }

// InExpr is `X [NOT] IN (Values...)`.
type InExpr struct {
	X      Expr
	Not    bool
	Values []Expr
}

func (*InExpr) isExpr() {}
func (n *InExpr) String() string {
	op := "IN"
	if n.Not {
		op = "NOT IN"
	}
	return fmt.Sprintf("(%s %s %v)", n.X, op, n.Values)
}

// BetweenExpr is `X [NOT] BETWEEN Low AND High`.
type BetweenExpr struct {
	X    Expr
	Not  bool
	Low  Expr
	High Expr
}

func (*BetweenExpr) isExpr() {}
func (b *BetweenExpr) String() string {
	op := "BETWEEN"
	if b.Not {
		op = "NOT BETWEEN"
	}
	return fmt.Sprintf("(%s %s %s AND %s)", b.X, op, b.Low, b.High)
}

// IsNullExpr is `X IS [NOT] NULL`.
type IsNullExpr struct {
	X   Expr
	Not bool
}

func (*IsNullExpr) isExpr() {}
func (i *IsNullExpr) String() string {
	if i.Not {
		return fmt.Sprintf("(%s IS NOT NULL)", i.X)
	}
	return fmt.Sprintf("(%s IS NULL)", i.X)
}

// Ident is a bare or double-quoted column reference.
type Ident struct {
	Name string
}

func (*Ident) isExpr()          {}
func (i *Ident) String() string { return i.Name }

// NumberLit is an integer or decimal literal. Text preserves the original
// formatting (e.g. "100.00") so callers can decide precision; Analyze parses
// it with strconv when needed.
type NumberLit struct {
	Text string
}

func (*NumberLit) isExpr()          {}
func (n *NumberLit) String() string { return n.Text }

// StringLit is a single-quoted string literal, already unescaped (” -> ').
type StringLit struct {
	Value string
}

func (*StringLit) isExpr()          {}
func (s *StringLit) String() string { return "'" + s.Value + "'" }

// BoolLit is TRUE or FALSE.
type BoolLit struct {
	Value bool
}

func (*BoolLit) isExpr() {}
func (b *BoolLit) String() string {
	if b.Value {
		return "TRUE"
	}
	return "FALSE"
}

// Cast is a postfix `X::Type` cast. Type is kept only for readability/
// debugging — analysis never needs the target type, since the column's real
// Postgres type is already known from models.Column at the call site.
type Cast struct {
	X    Expr
	Type string
}

func (*Cast) isExpr()          {}
func (c *Cast) String() string { return fmt.Sprintf("%s::%s", c.X, c.Type) }

// ArrayLit is `ARRAY[v1, v2, ...]` — Postgres's deparser rewrites
// `col IN (v1, v2, ...)` as `col = ANY (ARRAY[v1, v2, ...])` in
// check_clause/pg_get_constraintdef output, so this shows up far more often
// in real schemas than a literal IN-list does.
type ArrayLit struct {
	Elements []Expr
}

func (*ArrayLit) isExpr()          {}
func (a *ArrayLit) String() string { return fmt.Sprintf("ARRAY%v", a.Elements) }

// AnyExpr is `ANY (Array)` / `SOME (Array)`, valid as the right-hand operand
// of a comparison (`col = ANY (ARRAY[...])`). Array is usually an *ArrayLit;
// analysis treats anything else as unsupported, declining to guess.
type AnyExpr struct {
	Array Expr
}

func (*AnyExpr) isExpr()          {}
func (a *AnyExpr) String() string { return fmt.Sprintf("ANY(%s)", a.Array) }
