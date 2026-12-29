package stream

import (
	"context"
	"github.com/Bhupesh-V/deed/internal/config"
	"github.com/Bhupesh-V/deed/internal/models"
	"github.com/Bhupesh-V/deed/internal/resolver"
	"sync"
	"testing"
	"time"
)

// buildCheckEntity constructs an Entity with the given columns and CHECK
// clauses, runs them through the real resolver.FindCheckPlans (the same
// path feed.go uses in production), and returns both — so these tests
// exercise the full resolver -> stream boundary, not a hand-built fixture
// that might drift from what FindCheckPlans actually produces.
func buildCheckEntity(name string, columns []models.Column, clauses ...string) (*models.Entity, []CheckPlan) {
	var constraints []models.Constraint
	for _, clause := range clauses {
		constraints = append(constraints, models.Constraint{
			Name:        "chk_" + name,
			Type:        models.Check.String(),
			CheckClause: new(clause),
		})
	}
	entity := &models.Entity{Name: name, Columns: columns, Constraints: constraints}

	detected := resolver.FindCheckPlans(entity, nil)
	plans := make([]CheckPlan, 0, len(detected))
	for _, p := range detected {
		plans = append(plans, CheckPlan{Column: p.Column, Plan: p.Plan, Group: p.Group})
	}
	return entity, plans
}

func runStream(t *testing.T, entity *models.Entity, plans []CheckPlan, totalRows int64) [][]any {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	st := New(ctx, totalRows, 50, entity.Columns, entity,
		map[string]*models.Entity{entity.Name: entity}, &sync.Map{}, config.New(), nil, plans)

	var rows [][]any
	for st.Next() {
		vals, err := st.Values()
		if err != nil {
			t.Fatalf("Values() error: %v", err)
		}
		rows = append(rows, vals)
	}
	if err := st.Err(); err != nil {
		t.Fatalf("stream error: %v", err)
	}
	if int64(len(rows)) != totalRows {
		t.Fatalf("got %d rows, want %d", len(rows), totalRows)
	}
	return rows
}

func TestCheckPlan_Bound(t *testing.T) {
	entity, plans := buildCheckEntity("t",
		[]models.Column{{Name: "rating", Type: models.DataType{BaseType: "int4"}}},
		"(rating BETWEEN 1 AND 5)",
	)
	if len(plans) != 1 {
		t.Fatalf("expected 1 resolved plan, got %d", len(plans))
	}

	rows := runStream(t, entity, plans, 500)
	for i, row := range rows {
		rating, ok := row[0].(int64)
		if !ok {
			t.Fatalf("row %d: rating = %v (%T), want int64", i, row[0], row[0])
		}
		if rating < 1 || rating > 5 {
			t.Fatalf("row %d: rating = %d, want in [1,5]", i, rating)
		}
	}
}

func TestCheckPlan_BoundRespectsExclusivity(t *testing.T) {
	entity, plans := buildCheckEntity("t",
		[]models.Column{{Name: "amount", Type: models.DataType{BaseType: "numeric"}}},
		"((amount > 0.00) AND (amount < 100.00))",
	)
	rows := runStream(t, entity, plans, 500)
	for i, row := range rows {
		amount, ok := row[0].(float64)
		if !ok {
			t.Fatalf("row %d: amount = %v (%T), want float64", i, row[0], row[0])
		}
		if amount <= 0 || amount >= 100 {
			t.Fatalf("row %d: amount = %v, want strictly in (0,100)", i, amount)
		}
	}
}

func TestCheckPlan_DiscreteSet(t *testing.T) {
	entity, plans := buildCheckEntity("t",
		[]models.Column{{Name: "status", Type: models.DataType{BaseType: "varchar"}}},
		"((status)::text = ANY ((ARRAY['PAID'::character varying, 'SHIPPED'::character varying, 'PENDING'::character varying])::text[]))",
	)
	if len(plans) != 1 {
		t.Fatalf("expected 1 resolved plan, got %d", len(plans))
	}

	rows := runStream(t, entity, plans, 500)
	valid := map[string]bool{"PAID": true, "SHIPPED": true, "PENDING": true}
	seen := map[string]bool{}
	for i, row := range rows {
		status, ok := row[0].(string)
		if !ok || !valid[status] {
			t.Fatalf("row %d: status = %v, want one of PAID/SHIPPED/PENDING", i, row[0])
		}
		seen[status] = true
	}
	if len(seen) != 3 {
		t.Errorf("expected all 3 values to appear across 500 rows, saw %v", seen)
	}
}

func TestCheckPlan_RelativeGroup_Timestamp(t *testing.T) {
	entity, plans := buildCheckEntity("t",
		[]models.Column{
			{Name: "start_time", Type: models.DataType{BaseType: "timestamp"}},
			{Name: "end_time", Type: models.DataType{BaseType: "timestamp"}},
		},
		"(end_time > start_time)",
	)
	if len(plans) != 2 {
		t.Fatalf("expected 2 resolved plans (both group members), got %d", len(plans))
	}

	rows := runStream(t, entity, plans, 300)
	for i, row := range rows {
		start, ok1 := row[0].(time.Time)
		end, ok2 := row[1].(time.Time)
		if !ok1 || !ok2 {
			t.Fatalf("row %d: got %T/%T, want time.Time/time.Time", i, row[0], row[1])
		}
		if !end.After(start) {
			t.Fatalf("row %d: end_time %v is not after start_time %v", i, end, start)
		}
	}
}

func TestCheckPlan_RelativeGroup_Numeric(t *testing.T) {
	entity, plans := buildCheckEntity("t",
		[]models.Column{
			{Name: "low", Type: models.DataType{BaseType: "int4"}},
			{Name: "high", Type: models.DataType{BaseType: "int4"}},
		},
		"(high > low)",
	)
	rows := runStream(t, entity, plans, 300)
	for i, row := range rows {
		low := row[0].(int64)
		high := row[1].(int64)
		if high <= low {
			t.Fatalf("row %d: high=%d not > low=%d", i, high, low)
		}
	}
}

// TestCheckPlan_RelativeGroup_ThreeWayChain confirms a chain longer than a
// single pair (a > b > c) is generated consistently end to end, not just
// correct relative to one root.
func TestCheckPlan_RelativeGroup_ThreeWayChain(t *testing.T) {
	entity, plans := buildCheckEntity("t",
		[]models.Column{
			{Name: "a", Type: models.DataType{BaseType: "int4"}},
			{Name: "b", Type: models.DataType{BaseType: "int4"}},
			{Name: "c", Type: models.DataType{BaseType: "int4"}},
		},
		"((a > b) AND (b > c))",
	)
	rows := runStream(t, entity, plans, 300)
	for i, row := range rows {
		a, b, c := row[0].(int64), row[1].(int64), row[2].(int64)
		if !(a > b && b > c) {
			t.Fatalf("row %d: a=%d b=%d c=%d, want a > b > c", i, a, b, c)
		}
	}
}

// TestCheckPlan_UnsupportedFallsBackCleanly confirms an arithmetic-blended
// CHECK (outside this feature's scope) doesn't crash generation — the
// columns just fall back to ordinary type-based generation, same as if no
// CHECK existed, same as the originating POC's documented scope boundary.
func TestCheckPlan_UnsupportedFallsBackCleanly(t *testing.T) {
	entity, plans := buildCheckEntity("t",
		[]models.Column{
			{Name: "life", Type: models.DataType{BaseType: "int4"}},
			{Name: "drop", Type: models.DataType{BaseType: "int4"}},
		},
		"(life*2 <= drop + 10)",
	)
	if len(plans) != 0 {
		t.Fatalf("expected no resolved plans for an arithmetic-blended clause, got %+v", plans)
	}
	rows := runStream(t, entity, plans, 50)
	if len(rows) != 50 {
		t.Fatalf("expected generation to still complete normally, got %d rows", len(rows))
	}
}
