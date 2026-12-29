package checkexpr

import (
	"reflect"
	"sort"
	"testing"
)

func mustParse(t *testing.T, clause string) Expr {
	t.Helper()
	expr, err := Parse(clause)
	if err != nil {
		t.Fatalf("Parse(%q): %v", clause, err)
	}
	return expr
}

func literalTexts(values []Expr) []string {
	var out []string
	for _, v := range values {
		switch n := v.(type) {
		case *StringLit:
			out = append(out, n.Value)
		case *NumberLit:
			out = append(out, n.Text)
		case *BoolLit:
			out = append(out, n.String())
		}
	}
	sort.Strings(out)
	return out
}

func TestAnalyzeBound(t *testing.T) {
	a := Analyze(mustParse(t, "((rate_percentage >= (0)::numeric) AND (rate_percentage <= (1)::numeric))"))
	if !a.Supported {
		t.Fatalf("expected Supported=true")
	}
	p := a.Columns["rate_percentage"]
	if p == nil || p.Kind != KindBound {
		t.Fatalf("got %+v, want KindBound", p)
	}
	if !p.Bound.HasLower || p.Bound.Lower != 0 || !p.Bound.LowerInclusive {
		t.Errorf("lower bound wrong: %+v", p.Bound)
	}
	if !p.Bound.HasUpper || p.Bound.Upper != 1 || !p.Bound.UpperInclusive {
		t.Errorf("upper bound wrong: %+v", p.Bound)
	}
}

func TestAnalyzeBetween(t *testing.T) {
	a := Analyze(mustParse(t, "(rating BETWEEN 1 AND 5)"))
	p := a.Columns["rating"]
	if p == nil || p.Kind != KindBound {
		t.Fatalf("got %+v, want KindBound", p)
	}
	if p.Bound.Lower != 1 || p.Bound.Upper != 5 || !p.Bound.LowerInclusive || !p.Bound.UpperInclusive {
		t.Errorf("BETWEEN bound wrong: %+v", p.Bound)
	}
}

func TestAnalyzeDiscreteSet_InList(t *testing.T) {
	a := Analyze(mustParse(t, "(status IN ('PAID', 'SHIPPED', 'PENDING'))"))
	p := a.Columns["status"]
	if p == nil || p.Kind != KindDiscreteSet {
		t.Fatalf("got %+v, want KindDiscreteSet", p)
	}
	got := literalTexts(p.DiscreteSet)
	want := []string{"PAID", "PENDING", "SHIPPED"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DiscreteSet = %v, want %v", got, want)
	}
}

// TestAnalyzeDiscreteSet_AnyArray covers the real-world shape Postgres's
// deparser actually produces for `IN (...)` constraints.
func TestAnalyzeDiscreteSet_AnyArray(t *testing.T) {
	a := Analyze(mustParse(t, "((status)::text = ANY (ARRAY['PAID'::character varying, 'SHIPPED'::character varying]::text[]))"))
	p := a.Columns["status"]
	if p == nil || p.Kind != KindDiscreteSet {
		t.Fatalf("got %+v, want KindDiscreteSet", p)
	}
	got := literalTexts(p.DiscreteSet)
	want := []string{"PAID", "SHIPPED"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DiscreteSet = %v, want %v", got, want)
	}
}

func TestAnalyzeDiscreteSet_OrChain(t *testing.T) {
	a := Analyze(mustParse(t, "((status = 'A') OR (status = 'B') OR (status = 'C'))"))
	p := a.Columns["status"]
	if p == nil || p.Kind != KindDiscreteSet {
		t.Fatalf("got %+v, want KindDiscreteSet", p)
	}
	got := literalTexts(p.DiscreteSet)
	want := []string{"A", "B", "C"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DiscreteSet = %v, want %v", got, want)
	}
}

func TestAnalyzeDiscreteSet_Dedupes(t *testing.T) {
	a := Analyze(mustParse(t, "(status IN ('A', 'A', 'B'))"))
	p := a.Columns["status"]
	if len(p.DiscreteSet) != 2 {
		t.Errorf("expected dedup to 2 values, got %d: %v", len(p.DiscreteSet), p.DiscreteSet)
	}
}

func TestAnalyzeRelativeGroup(t *testing.T) {
	a := Analyze(mustParse(t, "(end_time > start_time)"))
	if len(a.Groups) != 1 {
		t.Fatalf("expected 1 group, got %d: %v", len(a.Groups), a.Groups)
	}
	want := []string{"end_time", "start_time"}
	if !reflect.DeepEqual(a.Groups[0].Columns, want) {
		t.Errorf("group columns = %v, want %v", a.Groups[0].Columns, want)
	}
	for _, c := range want {
		if a.Columns[c].Kind != KindRelative {
			t.Errorf("column %s: got Kind %v, want KindRelative", c, a.Columns[c].Kind)
		}
	}
	wantEdges := []RelEdge{{A: "end_time", Op: ">", B: "start_time"}}
	if !reflect.DeepEqual(a.Groups[0].Edges, wantEdges) {
		t.Errorf("group edges = %v, want %v", a.Groups[0].Edges, wantEdges)
	}
}

func TestAnalyzeRelativeGroup_ThreeWay(t *testing.T) {
	a := Analyze(mustParse(t, "((a > b) AND (b > c))"))
	if len(a.Groups) != 1 {
		t.Fatalf("expected 1 group, got %d: %v", len(a.Groups), a.Groups)
	}
	want := []string{"a", "b", "c"}
	if !reflect.DeepEqual(a.Groups[0].Columns, want) {
		t.Errorf("group columns = %v, want %v", a.Groups[0].Columns, want)
	}
	if len(a.Groups[0].Edges) != 2 {
		t.Errorf("expected 2 edges for a 3-way chain, got %v", a.Groups[0].Edges)
	}
}

func TestAnalyzeRelativeGroup_WithOwnBound(t *testing.T) {
	a := Analyze(mustParse(t, "(discount_value > 0.00 AND discount_value < min_order_value)"))
	p := a.Columns["discount_value"]
	if p == nil || p.Kind != KindRelative {
		t.Fatalf("got %+v, want KindRelative", p)
	}
	if !p.Bound.HasLower || p.Bound.Lower != 0 {
		t.Errorf("expected discount_value to also carry its own lower bound, got %+v", p.Bound)
	}
}

func TestAnalyzeNullableEscape(t *testing.T) {
	a := Analyze(mustParse(t, "((discount_value IS NULL) OR (discount_value > (0)::numeric))"))
	p := a.Columns["discount_value"]
	if p == nil || p.Kind != KindBound {
		t.Fatalf("got %+v, want KindBound", p)
	}
	if !p.NullableEscape {
		t.Error("expected NullableEscape=true")
	}
	if !p.Bound.HasLower || p.Bound.Lower != 0 || p.Bound.LowerInclusive {
		t.Errorf("bound wrong: %+v", p.Bound)
	}
}

func TestAnalyzeNullableEscape_ReverseOrder(t *testing.T) {
	a := Analyze(mustParse(t, "((discount_value > (0)::numeric) OR (discount_value IS NULL))"))
	p := a.Columns["discount_value"]
	if p == nil || !p.NullableEscape {
		t.Fatalf("got %+v, want NullableEscape=true", p)
	}
}

// TestAnalyzeTaintPropagation is the key robustness property beyond the
// originating POC: a column touched by one *understood* leaf and one
// *unsupported* leaf in the same clause must end up KindUnsupported overall
// — using only the understood leaf's bound would risk generating a value
// that violates the leaf analysis declined to model.
func TestAnalyzeTaintPropagation(t *testing.T) {
	a := Analyze(mustParse(t, "((a >= 0) AND (a * 2 <= b))"))
	if a.Supported {
		t.Error("expected Supported=false")
	}
	if a.Columns["a"].Kind != KindUnsupported {
		t.Errorf("a: got %+v, want KindUnsupported", a.Columns["a"])
	}
	if a.Columns["b"].Kind != KindUnsupported {
		t.Errorf("b: got %+v, want KindUnsupported", a.Columns["b"])
	}
}

func TestAnalyzeNotEquals_Unsupported(t *testing.T) {
	a := Analyze(mustParse(t, "(a <> 5)"))
	if a.Columns["a"].Kind != KindUnsupported {
		t.Errorf("got %+v, want KindUnsupported", a.Columns["a"])
	}
}

func TestAnalyzeNotIn_Unsupported(t *testing.T) {
	a := Analyze(mustParse(t, "(status NOT IN ('A', 'B'))"))
	if a.Columns["status"].Kind != KindUnsupported {
		t.Errorf("got %+v, want KindUnsupported", a.Columns["status"])
	}
}

func TestAnalyzeArbitraryOr_Unsupported(t *testing.T) {
	a := Analyze(mustParse(t, "((a > 0) OR (b > 0))"))
	if a.Supported {
		t.Error("expected Supported=false for an OR across different columns")
	}
	if a.Columns["a"].Kind != KindUnsupported || a.Columns["b"].Kind != KindUnsupported {
		t.Errorf("expected both columns unsupported, got a=%+v b=%+v", a.Columns["a"], a.Columns["b"])
	}
}

func TestAnalyzeUnmentionedColumnsAbsent(t *testing.T) {
	a := Analyze(mustParse(t, "(a >= 0)"))
	if _, ok := a.Columns["b"]; ok {
		t.Error("column never referenced in the clause should not appear in Columns")
	}
}
