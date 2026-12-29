package resolver

import (
	"fmt"
	"github.com/Bhupesh-V/deed/internal/models"
	"strings"
	"testing"
	"time"
)

func fkCol(name, parent string) models.Column {
	return models.Column{
		Name: name,
		Constraint: []models.Constraint{
			{Type: models.ForeignKey.String(), ReferencedTable: new(parent)},
		},
	}
}

func uniqueFkCol(name, parent string) models.Column {
	col := fkCol(name, parent)
	col.Constraint = append(col.Constraint, models.Constraint{Type: models.Unique.String()})
	return col
}

// chainSchema builds orders -> users -> countries, a straightforward
// three-level dependency chain.
func chainSchema() map[string]*models.Entity {
	return map[string]*models.Entity{
		"countries": {Name: "countries", Columns: []models.Column{{Name: "id", IsPrimaryKey: true}}},
		"users": {Name: "users", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true},
			fkCol("country_id", "countries"),
		}},
		"orders": {Name: "orders", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true},
			fkCol("user_id", "users"),
		}},
	}
}

func TestGetDependencyTreeUI_TransitiveChain(t *testing.T) {
	r := New()
	tree := r.GetDependencyTreeUI("orders", chainSchema(), nil)
	if tree == nil {
		t.Fatal("GetDependencyTreeUI returned nil")
	}

	deps := r.Dependencies["orders"]
	for _, want := range []string{"users", "countries"} {
		if _, ok := deps[want]; !ok {
			t.Errorf("Dependencies[orders] = %v, want it to include %q (transitive)", deps, want)
		}
	}
}

func TestGetDependencyTreeUI_DirectCycleDoesNotHang(t *testing.T) {
	// a references b, b references a: a direct two-table cycle.
	entities := map[string]*models.Entity{
		"a": {Name: "a", Columns: []models.Column{{Name: "id", IsPrimaryKey: true}, fkCol("b_id", "b")}},
		"b": {Name: "b", Columns: []models.Column{{Name: "id", IsPrimaryKey: true}, fkCol("a_id", "a")}},
	}

	done := make(chan struct{})
	go func() {
		r := New()
		tree := r.GetDependencyTreeUI("a", entities, nil)
		// Rendering should not panic even with a circular-reference branch.
		_ = fmt.Sprint(tree)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("GetDependencyTreeUI did not return — likely an infinite loop on a cycle")
	}
}

func TestGetDependencyTreeUI_SelfReferencingFKIgnored(t *testing.T) {
	entities := map[string]*models.Entity{
		"categories": {Name: "categories", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true},
			fkCol("parent_category_id", "categories"),
		}},
	}

	r := New()
	r.GetDependencyTreeUI("categories", entities, nil)

	if deps := r.Dependencies["categories"]; len(deps) != 0 {
		t.Errorf("Dependencies[categories] = %v, want empty (self-reference should be ignored)", deps)
	}
}

func TestGetDependencyTreeUI_DiamondDependencyShared(t *testing.T) {
	// shipments depends on both warehouses and routes; routes also depends
	// on warehouses. warehouses should appear exactly once in the set,
	// reached via two different paths.
	entities := map[string]*models.Entity{
		"warehouses": {Name: "warehouses", Columns: []models.Column{{Name: "id", IsPrimaryKey: true}}},
		"routes": {Name: "routes", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true},
			fkCol("warehouse_id", "warehouses"),
		}},
		"shipments": {Name: "shipments", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true},
			fkCol("warehouse_id", "warehouses"),
			fkCol("route_id", "routes"),
		}},
	}

	r := New()
	r.GetDependencyTreeUI("shipments", entities, nil)

	deps := r.Dependencies["shipments"]
	if _, ok := deps["warehouses"]; !ok {
		t.Errorf("Dependencies[shipments] = %v, want it to include warehouses", deps)
	}
	if _, ok := deps["routes"]; !ok {
		t.Errorf("Dependencies[shipments] = %v, want it to include routes", deps)
	}
}

func TestGetDependencyTreeUI_CardinalityMarksUniqueFK(t *testing.T) {
	entities := map[string]*models.Entity{
		"users": {Name: "users", Columns: []models.Column{{Name: "id", IsPrimaryKey: true}}},
		"profiles": {Name: "profiles", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true},
			uniqueFkCol("user_id", "users"),
		}},
	}

	r := New()
	tree := r.GetDependencyTreeUI("profiles", entities, nil)
	rendered := fmt.Sprint(tree)
	if !strings.Contains(rendered, "1:1") {
		t.Errorf("rendered tree = %q, want it to mark the UNIQUE FK as 1:1", rendered)
	}
}

func TestGetDependenciesForTables_AggregatesAcrossLookups(t *testing.T) {
	r := New()
	schema := chainSchema()
	r.GetDependencyTreeUI("orders", schema, nil)
	r.GetDependencyTreeUI("users", schema, nil)

	got := r.GetDependenciesForTables([]string{"orders", "users"})
	for _, want := range []string{"users", "countries"} {
		if _, ok := got[want]; !ok {
			t.Errorf("GetDependenciesForTables = %v, want it to include %q", got, want)
		}
	}
}

func TestGetRequiredTables_EmptyLookupsReturnsEverything(t *testing.T) {
	r := New()
	schema := chainSchema()

	got := r.GetRequiredTables(nil, schema)
	if len(got) != len(schema) {
		t.Errorf("GetRequiredTables(nil, ...) returned %d tables, want %d (all of them)", len(got), len(schema))
	}
}

func TestGetRequiredTables_IncludesLookupsAndTheirDependencies(t *testing.T) {
	r := New()
	schema := chainSchema()
	r.GetDependencyTreeUI("orders", schema, nil)

	got := r.GetRequiredTables([]string{"orders"}, schema)
	want := map[string]bool{"orders": true, "users": true, "countries": true}

	if len(got) != len(want) {
		t.Fatalf("GetRequiredTables = %v, want exactly %v", got, want)
	}
	for _, table := range got {
		if !want[table] {
			t.Errorf("GetRequiredTables returned unexpected table %q", table)
		}
	}
}

// TestGetDependencyTreeUI_MemoizationAvoidsExponentialBlowup builds a
// layered-diamond schema where, without memoization, the number of
// recursive calls doubles at every layer (t_i depends on a_i and b_i, both
// of which depend on the same t_{i-1} — classic overlapping subproblems,
// same shape as naive recursive Fibonacci). With 30 layers that's roughly
// 2^30 unmemoized calls — this test only has ~91 tables total, so it only
// finishes instantly if each table is actually resolved once.
func TestGetDependencyTreeUI_MemoizationAvoidsExponentialBlowup(t *testing.T) {
	const layers = 30

	entities := map[string]*models.Entity{
		"t0": {Name: "t0", Columns: []models.Column{{Name: "id", IsPrimaryKey: true}}},
	}
	for i := 1; i <= layers; i++ {
		prev := fmt.Sprintf("t%d", i-1)
		a, b, t := fmt.Sprintf("a%d", i), fmt.Sprintf("b%d", i), fmt.Sprintf("t%d", i)

		entities[a] = &models.Entity{Name: a, Columns: []models.Column{{Name: "id", IsPrimaryKey: true}, fkCol("parent_id", prev)}}
		entities[b] = &models.Entity{Name: b, Columns: []models.Column{{Name: "id", IsPrimaryKey: true}, fkCol("parent_id", prev)}}
		entities[t] = &models.Entity{Name: t, Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true},
			fkCol("a_id", a),
			fkCol("b_id", b),
		}}
	}

	done := make(chan struct{})
	go func() {
		r := New()
		root := fmt.Sprintf("t%d", layers)
		tree := r.GetDependencyTreeUI(root, entities, nil)
		_ = fmt.Sprint(tree) // also exercise rendering, not just Dependencies population

		deps := r.Dependencies[root]
		if _, ok := deps["t0"]; !ok {
			t.Errorf("Dependencies[%s] = %v, want it to include t0 (transitively, through every layer)", root, deps)
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("GetDependencyTreeUI did not return within 5s on a 30-layer diamond — memoization appears to not be working (would need ~2^30 calls unmemoized)")
	}
}
