package resolver

import (
	"github.com/Bhupesh-V/deed/internal/config"
	"github.com/Bhupesh-V/deed/internal/models"
	"github.com/Bhupesh-V/deed/pkg/checkexpr"
)

// CheckPlan pairs a resolved pkg/checkexpr.ColumnPlan with the name of the
// real models.Column it applies to, so stream generation can pick values
// that respect the column's actual Postgres type (int vs numeric) rather
// than checkexpr's untyped literals. Group is non-nil exactly when
// Plan.Kind == checkexpr.KindRelative — every CheckPlan belonging to the
// same relative group shares the same *checkexpr.RelativeGroup pointer, so
// callers can tell which CheckPlans need to be generated together.
type CheckPlan struct {
	Column string
	Plan   *checkexpr.ColumnPlan
	Group  *checkexpr.RelativeGroup
}

// FindCheckPlans extracts every CHECK constraint on entity (entity.
// Constraints — see models.Entity's doc comment for why CHECK constraints
// live at the table level), parses and analyzes each clause (see
// pkg/checkexpr), and returns a resolved plan per column.
//
// Columns the user has already configured a `pattern` or `weights`
// override for are skipped — user config always wins over auto-detected
// CHECK handling, the same precedence rule useDBDefault already follows in
// internal/feeder/feed.go. Columns a CHECK references but this analysis
// can't fully understand (arithmetic-combined operands, NOT IN/BETWEEN,
// <>, an unrecognized OR shape — see docs/algorithms.md) are left out
// entirely; callers should treat an absent column exactly like having no
// CHECK constraint at all.
func FindCheckPlans(entity *models.Entity, tr *config.TableRule) []CheckPlan {
	hasOverride := func(col string) bool {
		if tr == nil {
			return false
		}
		rule, ok := tr.Columns[col]
		return ok && (rule.Pattern != "" || len(rule.Weights) > 0)
	}

	colExists := make(map[string]bool, len(entity.Columns))
	for _, col := range entity.Columns {
		colExists[col.Name] = true
	}

	var plans []CheckPlan
	resolved := make(map[string]bool) // column already given a plan by an earlier CHECK on this entity

	for _, ctr := range entity.Constraints {
		if ctr.Type != models.Check.String() || ctr.CheckClause == nil {
			continue
		}

		expr, err := checkexpr.Parse(*ctr.CheckClause)
		if err != nil {
			continue // unparseable clause — treated identically to no CHECK at all
		}

		analysis := checkexpr.Analyze(expr)

		colToGroup := make(map[string]*checkexpr.RelativeGroup, len(analysis.Groups))
		for _, g := range analysis.Groups {
			for _, c := range g.Columns {
				colToGroup[c] = g
			}
		}

		for colName, plan := range analysis.Columns {
			if resolved[colName] || hasOverride(colName) || !colExists[colName] {
				continue
			}
			if plan.Kind == checkexpr.KindUnsupported {
				continue
			}
			resolved[colName] = true
			plans = append(plans, CheckPlan{Column: colName, Plan: plan, Group: colToGroup[colName]})
		}
	}

	return plans
}
