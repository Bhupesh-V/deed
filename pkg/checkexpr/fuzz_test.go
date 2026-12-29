package checkexpr

import (
	"strings"
	"testing"
)

// FuzzParse confirms Parse (and, for whatever parses, Analyze) never panics
// on arbitrary input — the parser only ever has to produce a clean
// *ParseError, since deed treats that identically to any other unsupported
// CHECK shape (fall back to today's un-ruled column generation).
func FuzzParse(f *testing.F) {
	seeds := []string{
		"",
		"(",
		")",
		"((",
		"))",
		"(a >= 0)",
		"((a >= 0) AND (a <= 1))",
		"(a > b)",
		"(a <> 5)",
		"(life*2 <= drop + 10)",
		"(rating BETWEEN 1 AND 5)",
		"(rating NOT BETWEEN 1 AND 5)",
		"(status IN ('PAID', 'SHIPPED'))",
		"(status NOT IN ('PAID', 'SHIPPED'))",
		"(a IS NULL)",
		"(a IS NOT NULL)",
		"(NOT (a > 0))",
		"((0)::numeric)",
		"((-5)::integer)",
		"('a'::character varying)",
		"((a)::numeric(10,2))",
		"(a = ANY (ARRAY['x', 'y']))",
		"(a = ANY (ARRAY['x'::text, 'y'::text]::text[]))",
		"((a > 0) OR (a < -10))",
		"((discount_value IS NULL) OR (discount_value > (0)::numeric))",
		"((status = 'A') OR (status = 'B') OR (status = 'C'))",
		`("Weird Col" > 0)`,
		"('it''s fine' = a)",
		"(lower(a) = 'x')",
		"(CASE WHEN a > 0 THEN 1 END)",
		"(SELECT 1)",
		"@#$%^&",
		"(((((((((",
		strings.Repeat("(a > 0) AND ", 500) + "(a > 0)",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, clause string) {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("Parse/Analyze panicked on clause %q: %v", clause, r)
			}
		}()

		expr, err := Parse(clause)
		if err != nil {
			return
		}
		_ = Analyze(expr)
	})
}
