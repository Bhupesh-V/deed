package resolver

import (
	"github.com/Bhupesh-V/deed/internal/config"
	"github.com/Bhupesh-V/deed/internal/models"
	"github.com/Bhupesh-V/deed/pkg/checkexpr"
	"testing"
)

func columnOf(name, baseType string) models.Column {
	return models.Column{Name: name, Type: models.DataType{BaseType: baseType}}
}

func checkEntity(name string, columns []models.Column, clauses ...string) *models.Entity {
	var constraints []models.Constraint
	for _, clause := range clauses {
		constraints = append(constraints, models.Constraint{
			Name:        "chk_" + name,
			Type:        models.Check.String(),
			CheckClause: new(clause),
		})
	}
	return &models.Entity{Name: name, Columns: columns, Constraints: constraints}
}

func planFor(plans []CheckPlan, col string) *CheckPlan {
	for i := range plans {
		if plans[i].Column == col {
			return &plans[i]
		}
	}
	return nil
}

func TestFindCheckPlans_Bound(t *testing.T) {
	e := checkEntity("t", []models.Column{columnOf("rating", "int4")},
		"(rating BETWEEN 1 AND 5)")

	plans := FindCheckPlans(e, nil)
	p := planFor(plans, "rating")
	if p == nil || p.Plan.Kind != checkexpr.KindBound {
		t.Fatalf("got %+v, want a KindBound plan for rating", plans)
	}
}

func TestFindCheckPlans_DiscreteSet(t *testing.T) {
	e := checkEntity("t", []models.Column{columnOf("status", "varchar")},
		"((status)::text = ANY ((ARRAY['A'::character varying, 'B'::character varying])::text[]))")

	plans := FindCheckPlans(e, nil)
	p := planFor(plans, "status")
	if p == nil || p.Plan.Kind != checkexpr.KindDiscreteSet {
		t.Fatalf("got %+v, want a KindDiscreteSet plan for status", plans)
	}
	if len(p.Plan.DiscreteSet) != 2 {
		t.Errorf("expected 2 values, got %d", len(p.Plan.DiscreteSet))
	}
}

func TestFindCheckPlans_RelativeGroup(t *testing.T) {
	e := checkEntity("t", []models.Column{columnOf("start_time", "timestamp"), columnOf("end_time", "timestamp")},
		"(end_time > start_time)")

	plans := FindCheckPlans(e, nil)
	if planFor(plans, "start_time") == nil || planFor(plans, "end_time") == nil {
		t.Fatalf("expected both columns resolved, got %+v", plans)
	}
	if planFor(plans, "start_time").Plan.Kind != checkexpr.KindRelative {
		t.Errorf("expected KindRelative for start_time")
	}
}

func TestFindCheckPlans_MultipleConstraintsOnOneEntity(t *testing.T) {
	e := checkEntity("t",
		[]models.Column{columnOf("rating", "int4"), columnOf("status", "varchar")},
		"(rating BETWEEN 1 AND 5)",
		"(status IN ('A', 'B'))",
	)

	plans := FindCheckPlans(e, nil)
	if planFor(plans, "rating") == nil || planFor(plans, "status") == nil {
		t.Fatalf("expected both columns resolved from separate constraints, got %+v", plans)
	}
}

func TestFindCheckPlans_UnsupportedShapeOmitted(t *testing.T) {
	e := checkEntity("t", []models.Column{columnOf("life", "int4"), columnOf("drop", "int4")},
		"(life*2 <= drop + 10)")

	plans := FindCheckPlans(e, nil)
	if len(plans) != 0 {
		t.Fatalf("expected no plans for an arithmetic-combined clause, got %+v", plans)
	}
}

func TestFindCheckPlans_UnparseableClauseOmitted(t *testing.T) {
	e := checkEntity("t", []models.Column{columnOf("a", "int4")},
		"(lower(a) = 'x')") // function call — outside the supported grammar

	plans := FindCheckPlans(e, nil)
	if len(plans) != 0 {
		t.Fatalf("expected no plans for an unparseable clause, got %+v", plans)
	}
}

func TestFindCheckPlans_NoConstraints(t *testing.T) {
	e := &models.Entity{Name: "t", Columns: []models.Column{columnOf("a", "int4")}}
	if plans := FindCheckPlans(e, nil); len(plans) != 0 {
		t.Fatalf("expected no plans, got %+v", plans)
	}
}

func TestFindCheckPlans_UserPatternOverrideWins(t *testing.T) {
	e := checkEntity("t", []models.Column{columnOf("status", "varchar")},
		"(status IN ('A', 'B'))")

	tr := &config.TableRule{Columns: map[string]config.ColumnRule{
		"status": {Pattern: "^[A-Z]{3}$"},
	}}

	plans := FindCheckPlans(e, tr)
	if planFor(plans, "status") != nil {
		t.Fatalf("expected status to be skipped due to pattern override, got %+v", plans)
	}
}

func TestFindCheckPlans_UserWeightsOverrideWins(t *testing.T) {
	e := checkEntity("t", []models.Column{columnOf("status", "varchar")},
		"(status IN ('A', 'B'))")

	tr := &config.TableRule{Columns: map[string]config.ColumnRule{
		"status": {Weights: map[string]float64{"A": 1, "B": 1}},
	}}

	plans := FindCheckPlans(e, tr)
	if planFor(plans, "status") != nil {
		t.Fatalf("expected status to be skipped due to weights override, got %+v", plans)
	}
}

func TestFindCheckPlans_ColumnNotOnEntityIgnored(t *testing.T) {
	// A CHECK clause referencing a column that isn't actually on this
	// entity (shouldn't happen in practice, but mustn't crash or produce a
	// dangling plan).
	e := checkEntity("t", []models.Column{columnOf("a", "int4")},
		"(b > 0)")

	plans := FindCheckPlans(e, nil)
	if len(plans) != 0 {
		t.Fatalf("expected no plans for a column absent from the entity, got %+v", plans)
	}
}
