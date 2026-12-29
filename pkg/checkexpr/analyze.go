package checkexpr

import (
	"sort"
	"strconv"
	"strings"
)

// Kind classifies what Analyze could derive for a single column.
type Kind int

const (
	// KindUnsupported means no safe rule could be derived for this column —
	// some leaf referencing it used a shape Analyze doesn't understand
	// (arithmetic-combined operands, <>, NOT IN, NOT BETWEEN, an
	// unrecognized top-level OR, ...). Callers should fall back to deed's
	// existing un-ruled column generation for it, exactly as if no CHECK
	// constraint existed at all.
	KindUnsupported Kind = iota
	// KindBound means the column must fall within Bound (see also
	// NullableEscape, which may additionally allow NULL).
	KindBound
	// KindDiscreteSet means the column must be one of DiscreteSet's values
	// (from an IN-list, Postgres's `= ANY (ARRAY[...])` rewrite of IN, or an
	// OR-chain of equalities on the same column).
	KindDiscreteSet
	// KindRelative means the column must stay in a fixed relation (>, >=,
	// <, <=, =) to one or more other columns — see Analysis.Groups for the
	// full co-step group it belongs to. A KindRelative column may also carry
	// its own Bound from separate literal comparisons in the same clause.
	KindRelative
)

// Bound is the tightest known [Lower, Upper] interval for a column, derived
// structurally from `column OP literal` leaves — it says nothing about any
// particular generated value, just what the clause's literals allow.
type Bound struct {
	HasLower, HasUpper             bool
	Lower, Upper                   float64
	LowerInclusive, UpperInclusive bool
}

func (b *Bound) tightenLower(v float64, inclusive bool) {
	if !b.HasLower || v > b.Lower || (v == b.Lower && !inclusive) {
		b.HasLower, b.Lower, b.LowerInclusive = true, v, inclusive
	}
}

func (b *Bound) tightenUpper(v float64, inclusive bool) {
	if !b.HasUpper || v < b.Upper || (v == b.Upper && !inclusive) {
		b.HasUpper, b.Upper, b.UpperInclusive = true, v, inclusive
	}
}

// ColumnPlan is what Analyze derived for one column referenced in a clause.
type ColumnPlan struct {
	Kind Kind

	Bound       *Bound // set for KindBound, and optionally for KindRelative
	DiscreteSet []Expr // set for KindDiscreteSet; each element is *NumberLit, *StringLit, or *BoolLit

	// NullableEscape is true when the clause has the shape
	// `col IS NULL OR <rule about col>` — generation should defer to the
	// column's existing null-percentage roll and only apply this plan on
	// the non-null branch.
	NullableEscape bool
}

// RelEdge is one `A OP B` leaf between two columns (e.g. `end_time >
// start_time` is RelEdge{A: "end_time", Op: ">", B: "start_time"}) —
// Groups' union-find membership only says which columns must move
// together; generation needs these edges too, to know which member of a
// group must come out bigger than which other.
type RelEdge struct {
	A, Op, B string
}

// RelativeGroup is a set of columns tied together by `column OP column`
// leaves (a "co-step group" in the originating POC's terms): moving every
// member by the same delta preserves every relation between them, which is
// what makes it possible to derive the other members once one is generated.
// Columns is sorted for a deterministic "driving" column (Columns[0]). Edges
// holds the original leaves between members of this group, for callers that
// need to reconstruct direction (see RelEdge).
type RelativeGroup struct {
	Columns []string
	Edges   []RelEdge
}

// Analysis is the result of analyzing one parsed CHECK clause.
type Analysis struct {
	// Supported is true only if every top-level AND-combined leaf was fully
	// understood. It's rarely needed directly — prefer checking individual
	// ColumnPlan.Kind, since Columns still contains whatever could be
	// derived even when Supported is false (e.g. one arithmetic-blended
	// leaf doesn't prevent deriving a clean bound for an unrelated column
	// in the same clause).
	Supported bool
	Columns   map[string]*ColumnPlan
	Groups    []*RelativeGroup
}

// Analyze derives, per column referenced in expr, what values would satisfy
// the clause. It never errors — an unrecognized shape just means the
// affected column(s) end up KindUnsupported.
func Analyze(expr Expr) *Analysis {
	a := &analyzer{
		uf:      map[string]string{},
		bounds:  map[string]*Bound{},
		discSet: map[string][]Expr{},
		escape:  map[string]bool{},
		touched: map[string]bool{},
		tainted: map[string]bool{},
	}
	a.supported = true
	a.walk(expr)
	return a.result()
}

type analyzer struct {
	supported bool

	uf      map[string]string // union-find parent pointers, for RelativeGroup columns
	edges   []RelEdge
	bounds  map[string]*Bound
	discSet map[string][]Expr
	escape  map[string]bool

	touched map[string]bool // every column ever referenced, so unmentioned columns aren't reported
	tainted map[string]bool // columns involved in ANY unsupported leaf — forces KindUnsupported even if another leaf looked clean
}

func (a *analyzer) find(col string) string {
	if _, ok := a.uf[col]; !ok {
		a.uf[col] = col
		return col
	}
	if a.uf[col] != col {
		a.uf[col] = a.find(a.uf[col])
	}
	return a.uf[col]
}

func (a *analyzer) union(x, y string) {
	rx, ry := a.find(x), a.find(y)
	if rx != ry {
		a.uf[rx] = ry
	}
}

func (a *analyzer) taint(cols ...string) {
	for _, c := range cols {
		a.touched[c] = true
		a.tainted[c] = true
	}
}

func (a *analyzer) walk(expr Expr) {
	switch n := expr.(type) {
	case *BinaryExpr:
		switch n.Op {
		case "AND":
			a.walk(n.Left)
			a.walk(n.Right)
			return
		case "OR":
			a.walkOr(n)
			return
		}
		a.walkLeaf(n)
		return

	case *InExpr:
		a.walkLeaf(n)
		return

	case *BetweenExpr:
		a.walkLeaf(n)
		return

	case *IsNullExpr:
		// A standalone `col IS NULL` — the `col IS NULL OR ...` escape shape
		// is handled separately in walkOr, before a leaf like this is ever
		// reached — has no bound to derive.
		if c, ok := identName(n.X); ok {
			a.taint(c)
		}
		a.supported = false
		return

	default:
		// Bare non-predicate leaf (e.g. a boolean column reference by
		// itself) — nothing to derive, and this AND-depth's support is now
		// in question.
		a.supported = false
	}
}

// walkOr handles a top-level (or nested) OR node. Two shapes are recognized
// without disabling the whole branch:
//
//  1. `col IS NULL OR <rule about col>` (either order) — a nullable escape.
//  2. A flat OR-chain of `col = literal` all on the same column — an
//     OR-decomposed enum/status check, equivalent to an IN-list.
//
// Anything else marks every column mentioned anywhere in the OR unsupported:
// a delta that keeps one disjunct satisfied can simultaneously move the
// generated row out of whichever disjunct was actually chosen, so no single
// generation rule is safe in general.
func (a *analyzer) walkOr(n *BinaryExpr) {
	leaves := flattenOr(n)

	// Shape 1: `col IS NULL OR <rule>` / `<rule> OR col IS NULL`.
	if len(leaves) == 2 {
		for i, j := 0, 1; i < 2; i, j = i+1, i {
			if isN, ok := leaves[i].(*IsNullExpr); ok && !isN.Not {
				if c, ok := identName(isN.X); ok {
					if other, ok := identName(leafSubject(leaves[j])); ok && other == c {
						a.walkLeaf(leaves[j])
						a.escape[c] = true
						return
					}
				}
			}
		}
	}

	// Shape 2: OR-chain of `col = literal` on the same column.
	if col, values, ok := equalityChain(leaves); ok {
		a.discSet[col] = append(a.discSet[col], values...)
		a.touched[col] = true
		return
	}

	// Unrecognized OR shape: nothing derivable, taint every column it touches.
	for _, leaf := range leaves {
		for _, c := range columnsIn(leaf) {
			a.taint(c)
		}
	}
	a.supported = false
}

// flattenOr collects every leaf joined by a chain of top-level ORs, e.g.
// `a OR b OR c` (which parses right-associated) becomes [a, b, c].
func flattenOr(expr Expr) []Expr {
	if b, ok := expr.(*BinaryExpr); ok && b.Op == "OR" {
		return append(flattenOr(b.Left), flattenOr(b.Right)...)
	}
	return []Expr{expr}
}

// leafSubject returns the column side of a simple `col OP ...` leaf, used to
// confirm a nullable-escape's guarded expression is about the same column
// the IS NULL check is about.
func leafSubject(expr Expr) Expr {
	switch n := expr.(type) {
	case *BinaryExpr:
		if _, ok := identName(n.Left); ok {
			return n.Left
		}
		return n.Right
	case *BetweenExpr:
		return n.X
	case *InExpr:
		return n.X
	}
	return nil
}

// equalityChain checks whether every leaf is `col = literal` (or the
// ANY/ARRAY-rewritten equivalent) for a single shared column, returning that
// column and the collected literals.
func equalityChain(leaves []Expr) (string, []Expr, bool) {
	var col string
	var values []Expr
	for _, leaf := range leaves {
		b, ok := leaf.(*BinaryExpr)
		if !ok || b.Op != "=" {
			return "", nil, false
		}
		left, right := unwrapCast(b.Left), unwrapCast(b.Right)
		c, lIsCol := identName(left)
		v, isLit := asLiteral(right)
		if !lIsCol || !isLit {
			c, lIsCol = identName(right)
			v, isLit = asLiteral(left)
		}
		if !lIsCol || !isLit {
			return "", nil, false
		}
		if col == "" {
			col = c
		} else if col != c {
			return "", nil, false
		}
		values = append(values, v)
	}
	return col, values, col != ""
}

func (a *analyzer) walkLeaf(expr Expr) {
	switch n := expr.(type) {
	case *InExpr:
		a.walkIn(n)
	case *BetweenExpr:
		a.walkBetween(n)
	case *BinaryExpr:
		a.walkComparison(n)
	default:
		for _, c := range columnsIn(expr) {
			a.taint(c)
		}
		a.supported = false
	}
}

func (a *analyzer) walkIn(n *InExpr) {
	c, ok := identName(unwrapCast(n.X))
	if !ok || n.Not {
		a.taintAll(n)
		return
	}
	values, ok := literalsOf(n.Values)
	if !ok {
		a.taintAll(n)
		return
	}
	a.discSet[c] = append(a.discSet[c], values...)
	a.touched[c] = true
}

func (a *analyzer) walkBetween(n *BetweenExpr) {
	c, ok := identName(unwrapCast(n.X))
	if !ok || n.Not {
		a.taintAll(n)
		return
	}
	low, lok := foldNumber(n.Low)
	high, hok := foldNumber(n.High)
	if !lok || !hok {
		a.taintAll(n)
		return
	}
	b := a.boundFor(c)
	b.tightenLower(low, true)
	b.tightenUpper(high, true)
}

func (a *analyzer) walkComparison(n *BinaryExpr) {
	// `col = ANY (ARRAY[...])` is Postgres's deparse of an IN-list.
	if n.Op == "=" {
		if any, ok := unwrapCast(n.Right).(*AnyExpr); ok {
			c, cok := identName(unwrapCast(n.Left))
			arr, aok := unwrapCast(any.Array).(*ArrayLit)
			if cok && aok {
				if values, ok := literalsOf(arr.Elements); ok {
					a.discSet[c] = append(a.discSet[c], values...)
					a.touched[c] = true
					return
				}
			}
			a.taintAll(n)
			return
		}
	}

	if n.Op == "<>" || n.Op == "!=" {
		a.taintAll(n)
		return
	}

	left, right := unwrapCast(n.Left), unwrapCast(n.Right)
	lCol, lIsCol := identName(left)
	rCol, rIsCol := identName(right)
	lVal, lIsConst := foldNumber(left)
	rVal, rIsConst := foldNumber(right)

	switch {
	case lIsCol && rIsCol:
		a.union(lCol, rCol)
		a.edges = append(a.edges, RelEdge{A: lCol, Op: n.Op, B: rCol})
		a.touched[lCol] = true
		a.touched[rCol] = true

	case lIsCol && rIsConst:
		a.applyBound(lCol, n.Op, rVal)

	case rIsCol && lIsConst:
		a.applyBound(rCol, flipOp(n.Op), lVal)

	default:
		// Catches anything beyond a plain column-vs-column or
		// column-vs-constant comparison: an arithmetic-combined operand
		// (e.g. `life*2 <= drop+10`), a string comparison (the
		// discrete-set/equality shapes above already handle that case), or
		// some other shape this analyzer doesn't model.
		a.taintAll(n)
	}
}

func (a *analyzer) applyBound(col, op string, v float64) {
	b := a.boundFor(col)
	switch op {
	case ">=":
		b.tightenLower(v, true)
	case ">":
		b.tightenLower(v, false)
	case "<=":
		b.tightenUpper(v, true)
	case "<":
		b.tightenUpper(v, false)
	case "=":
		b.tightenLower(v, true)
		b.tightenUpper(v, true)
	}
	a.touched[col] = true
}

func (a *analyzer) boundFor(col string) *Bound {
	if _, ok := a.bounds[col]; !ok {
		a.bounds[col] = &Bound{}
	}
	return a.bounds[col]
}

// taintAll marks every column referenced anywhere under expr as
// KindUnsupported and gives up on the enclosing clause as a whole — used
// for leaf shapes this analyzer doesn't understand well enough to derive a
// partial rule from safely.
func (a *analyzer) taintAll(expr Expr) {
	for _, c := range columnsIn(expr) {
		a.taint(c)
	}
	a.supported = false
}

func (a *analyzer) result() *Analysis {
	out := &Analysis{Supported: a.supported, Columns: map[string]*ColumnPlan{}}

	for col := range a.touched {
		if a.tainted[col] {
			out.Columns[col] = &ColumnPlan{Kind: KindUnsupported}
		}
	}

	// Discrete sets (never part of a relative group — a column constrained
	// to a fixed value set can't also need to track another column).
	for col, values := range a.discSet {
		if a.tainted[col] {
			continue
		}
		out.Columns[col] = &ColumnPlan{
			Kind:           KindDiscreteSet,
			DiscreteSet:    dedupeLiterals(values),
			NullableEscape: a.escape[col],
		}
	}

	// Relative (union-find) groups.
	byRoot := map[string][]string{}
	for col := range a.uf {
		if a.tainted[col] {
			continue
		}
		if _, isSet := a.discSet[col]; isSet {
			continue // a column can't be both a discrete set and relative
		}
		byRoot[a.find(col)] = append(byRoot[a.find(col)], col)
	}
	for _, cols := range byRoot {
		sort.Strings(cols)
		if len(cols) > 1 {
			inGroup := make(map[string]bool, len(cols))
			for _, c := range cols {
				inGroup[c] = true
			}
			var edges []RelEdge
			for _, e := range a.edges {
				if inGroup[e.A] && inGroup[e.B] {
					edges = append(edges, e)
				}
			}
			out.Groups = append(out.Groups, &RelativeGroup{Columns: cols, Edges: edges})
		}
		for _, c := range cols {
			kind := KindBound
			if len(cols) > 1 {
				kind = KindRelative
			}
			plan := &ColumnPlan{Kind: kind, NullableEscape: a.escape[c]}
			if b, ok := a.bounds[c]; ok {
				plan.Bound = b
			}
			out.Columns[c] = plan
		}
	}
	sort.Slice(out.Groups, func(i, j int) bool { return out.Groups[i].Columns[0] < out.Groups[j].Columns[0] })

	// Plain bounded columns that never joined a union-find group at all
	// (pure `col OP constant`, no `col OP col` leaf ever touched them).
	for col, b := range a.bounds {
		if a.tainted[col] {
			continue
		}
		if _, exists := out.Columns[col]; exists {
			continue
		}
		if _, isSet := a.discSet[col]; isSet {
			continue
		}
		out.Columns[col] = &ColumnPlan{Kind: KindBound, Bound: b, NullableEscape: a.escape[col]}
	}

	return out
}

// --- literal/constant helpers ---

func unwrapCast(expr Expr) Expr {
	if c, ok := expr.(*Cast); ok {
		return unwrapCast(c.X)
	}
	return expr
}

func identName(expr Expr) (string, bool) {
	if id, ok := unwrapCast(expr).(*Ident); ok {
		return id.Name, true
	}
	return "", false
}

// asLiteral reports whether expr (after unwrapping casts) is a literal, and
// returns it as-is for storage in a DiscreteSet.
func asLiteral(expr Expr) (Expr, bool) {
	switch unwrapCast(expr).(type) {
	case *NumberLit, *StringLit, *BoolLit:
		return unwrapCast(expr), true
	}
	if u, ok := unwrapCast(expr).(*UnaryExpr); ok && u.Op == "-" {
		if n, ok := unwrapCast(u.X).(*NumberLit); ok {
			return &NumberLit{Text: "-" + n.Text}, true
		}
	}
	return nil, false
}

func literalsOf(exprs []Expr) ([]Expr, bool) {
	out := make([]Expr, 0, len(exprs))
	for _, e := range exprs {
		v, ok := asLiteral(e)
		if !ok {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

// foldNumber evaluates a constant numeric expression: a bare (optionally
// cast, optionally unary-minus) number literal, or a +/-/*// combination of
// such — covers the rare case of a literal arithmetic expression in a
// clause (e.g. a bound written as `10 * 2`) without attempting anything
// involving a column.
func foldNumber(expr Expr) (float64, bool) {
	switch n := unwrapCast(expr).(type) {
	case *NumberLit:
		f, err := strconv.ParseFloat(n.Text, 64)
		return f, err == nil
	case *UnaryExpr:
		if n.Op != "-" {
			return 0, false
		}
		v, ok := foldNumber(n.X)
		return -v, ok
	case *BinaryExpr:
		l, lok := foldNumber(n.Left)
		r, rok := foldNumber(n.Right)
		if !lok || !rok {
			return 0, false
		}
		switch n.Op {
		case "+":
			return l + r, true
		case "-":
			return l - r, true
		case "*":
			return l * r, true
		case "/":
			if r == 0 {
				return 0, false
			}
			return l / r, true
		}
	}
	return 0, false
}

func flipOp(op string) string {
	switch op {
	case ">=":
		return "<="
	case "<=":
		return ">="
	case ">":
		return "<"
	case "<":
		return ">"
	default:
		return op // "="
	}
}

// columnsIn collects every distinct column identifier anywhere under expr —
// used to taint every column touched by a leaf this analyzer declines to
// derive a rule from, so a different, understood leaf elsewhere in the
// clause can't silently generate a value that violates the declined one.
func columnsIn(expr Expr) []string {
	seen := map[string]bool{}
	var walk func(Expr)
	walk = func(e Expr) {
		switch n := e.(type) {
		case nil:
			return
		case *Ident:
			seen[n.Name] = true
		case *BinaryExpr:
			walk(n.Left)
			walk(n.Right)
		case *UnaryExpr:
			walk(n.X)
		case *InExpr:
			walk(n.X)
			for _, v := range n.Values {
				walk(v)
			}
		case *BetweenExpr:
			walk(n.X)
			walk(n.Low)
			walk(n.High)
		case *IsNullExpr:
			walk(n.X)
		case *Cast:
			walk(n.X)
		case *AnyExpr:
			walk(n.Array)
		case *ArrayLit:
			for _, v := range n.Elements {
				walk(v)
			}
		}
	}
	walk(expr)
	out := make([]string, 0, len(seen))
	for c := range seen {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func dedupeLiterals(values []Expr) []Expr {
	seen := map[string]bool{}
	out := make([]Expr, 0, len(values))
	for _, v := range values {
		key := literalKey(v)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, v)
	}
	return out
}

func literalKey(v Expr) string {
	switch n := v.(type) {
	case *NumberLit:
		return "n:" + n.Text
	case *StringLit:
		return "s:" + n.Value
	case *BoolLit:
		if n.Value {
			return "b:true"
		}
		return "b:false"
	}
	return strings.ToUpper(v.String())
}
