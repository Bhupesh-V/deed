package checkexpr

import "testing"

func TestParseValid(t *testing.T) {
	cases := []struct {
		clause string
		want   string
	}{
		{"(a >= 0)", "(a >= 0)"},
		{"((a >= 0) AND (a <= 1))", "((a >= 0) AND (a <= 1))"},
		{"(a > b)", "(a > b)"},
		{"(a <> 5)", "(a <> 5)"},
		{"(a != 5)", "(a <> 5)"},
		{"(life*2 <= drop + 10)", "((life * 2) <= (drop + 10))"},
		{"(rating BETWEEN 1 AND 5)", "(rating BETWEEN 1 AND 5)"},
		{"(rating NOT BETWEEN 1 AND 5)", "(rating NOT BETWEEN 1 AND 5)"},
		{"(status IN ('PAID', 'SHIPPED'))", "(status IN ['PAID' 'SHIPPED'])"},
		{"(status NOT IN ('PAID', 'SHIPPED'))", "(status NOT IN ['PAID' 'SHIPPED'])"},
		{"(a IS NULL)", "(a IS NULL)"},
		{"(a IS NOT NULL)", "(a IS NOT NULL)"},
		{"(NOT (a > 0))", "(NOT (a > 0))"},
		{"((0)::numeric)", "0::numeric"},
		{"((-5)::integer)", "(- 5)::integer"},
		{"('a'::character varying)", "'a'::character varying"},
		{"((a)::numeric(10,2))", "a::numeric(10,2)"},
		{"(a = ANY (ARRAY['x', 'y']))", "(a = ANY(ARRAY['x' 'y']))"},
		{"(a = ANY (ARRAY['x'::text, 'y'::text]::text[]))", "(a = ANY(ARRAY['x'::text 'y'::text]::text[]))"},
		{"((a > 0) OR (a < -10))", "((a > 0) OR (a < (- 10)))"},
		{"TRUE", "TRUE"},
		{"FALSE", "FALSE"},
		{`("Weird Col" > 0)`, "(Weird Col > 0)"},
		{"('it''s fine' = a)", "('it's fine' = a)"},
	}

	for _, tc := range cases {
		t.Run(tc.clause, func(t *testing.T) {
			expr, err := Parse(tc.clause)
			if err != nil {
				t.Fatalf("Parse(%q) returned error: %v", tc.clause, err)
			}
			if got := expr.String(); got != tc.want {
				t.Errorf("Parse(%q).String() = %q, want %q", tc.clause, got, tc.want)
			}
		})
	}
}

// TestParseInvalid confirms every unrecognized construct returns a clean
// *ParseError, never a panic — this is the specific bug class documented in
// the originating POC's ALGORITHM.md ("Case A: crash (panic)"), where an
// unhandled node type nested inside a larger expression dereferenced a nil
// pointer instead of failing gracefully.
func TestParseInvalid(t *testing.T) {
	cases := []string{
		"",
		"(",
		")",
		"(a >",
		"(a IN (1, 2)",
		"a IN 1, 2)",
		"(a BETWEEN 1)",
		"(a IS)",
		"(a IS NOT)",
		"('unterminated string)",
		`("unterminated ident)`,
		"(lower(a) = 'x')",             // function call — not in scope
		"(CASE WHEN a > 0 THEN 1 END)", // CASE — not in scope
		"(SELECT 1)",                   // subquery — not in scope
		"(a <> 5 AND lower(b) = 'x')",  // unsupported construct nested inside AND
		"(a > (CASE WHEN b THEN 1 ELSE 0 END))",
		"@#$%^&",
		"(a ? b)",
		"(a::)",
		"(ARRAY[1, 2)",
	}

	for _, clause := range cases {
		t.Run(clause, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("Parse(%q) panicked: %v", clause, r)
				}
			}()
			_, err := Parse(clause)
			if err == nil {
				t.Fatalf("Parse(%q) succeeded, expected an error", clause)
			}
			if _, ok := err.(*ParseError); !ok {
				t.Fatalf("Parse(%q) returned %T, want *ParseError", clause, err)
			}
		})
	}
}
