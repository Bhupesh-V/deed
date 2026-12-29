package feeder

import (
	"context"
	"errors"
	"github.com/Bhupesh-V/deed/internal/config"
	"github.com/Bhupesh-V/deed/internal/models"
	"github.com/Bhupesh-V/deed/internal/stream"
	"sync"
	"testing"
)

// fakeDB is a minimal database.Database test double. Only GetColumnPairs is
// exercised by the feeder logic under test here (validateSchema, GetRowCount,
// AutoCappedCounts never touch the database); the rest exist solely to
// satisfy the interface.
type fakeDB struct {
	columnPairs    map[int64][]int64
	columnPairsErr error
}

func (f *fakeDB) GetEntities(ctx context.Context) ([]models.Entity, error) { return nil, nil }
func (f *fakeDB) Ingest(ctx context.Context, entity string, columns []string, s stream.RowStream, onProgress func(int)) (int64, error) {
	return 0, nil
}
func (f *fakeDB) GetColumnPairs(ctx context.Context, table, keyCol, pkCol string) (map[int64][]int64, error) {
	if f.columnPairsErr != nil {
		return nil, f.columnPairsErr
	}
	return f.columnPairs, nil
}

func fkCol(name, parent string) models.Column {
	return models.Column{
		Name:       name,
		Constraint: []models.Constraint{{Type: models.ForeignKey.String(), ReferencedTable: new(parent)}},
	}
}

func uniqueFkCol(name, parent string) models.Column {
	col := fkCol(name, parent)
	col.Constraint = append(col.Constraint, models.Constraint{Type: models.Unique.String()})
	return col
}

func newFeeder(t *testing.T, entities map[string]*models.Entity, cfg *config.Config, count int64, db *fakeDB) *Feeder {
	t.Helper()
	if cfg == nil {
		cfg = config.New()
	}
	if db == nil {
		db = &fakeDB{}
	}
	return &Feeder{
		db:       db,
		config:   cfg,
		input:    &models.Input{Count: count},
		entities: entities,
	}
}

func TestGetRowCount(t *testing.T) {
	t.Run("unknown table falls back to global count", func(t *testing.T) {
		f := newFeeder(t, map[string]*models.Entity{}, nil, 100, nil)
		if got := f.GetRowCount("ghost"); got != 100 {
			t.Errorf("GetRowCount = %d, want 100 (global fallback)", got)
		}
	})

	t.Run("explicit config override wins outright", func(t *testing.T) {
		entities := map[string]*models.Entity{"users": {Name: "users"}}
		cfg := &config.Config{Rules: config.FileConfig{Tables: map[string]config.TableRule{"users": {Count: 5}}}}
		f := newFeeder(t, entities, cfg, 100, nil)
		if got := f.GetRowCount("users"); got != 5 {
			t.Errorf("GetRowCount = %d, want 5 (explicit override)", got)
		}
	})

	t.Run("result is memoized, not recomputed on later calls", func(t *testing.T) {
		entities := map[string]*models.Entity{"users": {Name: "users"}}
		cfg := &config.Config{Rules: config.FileConfig{Tables: map[string]config.TableRule{"users": {Count: 10}}}}
		f := newFeeder(t, entities, cfg, 100, nil)

		first := f.GetRowCount("users")
		if first != 10 {
			t.Fatalf("GetRowCount = %d, want 10", first)
		}

		// Mutate the config after the first call: if GetRowCount recomputed
		// from scratch, this would now return 999 instead of the original 10.
		cfg.Rules.Tables["users"] = config.TableRule{Count: 999}

		if second := f.GetRowCount("users"); second != first {
			t.Errorf("GetRowCount changed from %d to %d after a later config mutation — not memoized", first, second)
		}
	})

	t.Run("UNIQUE FK parent with fewer rows caps the child", func(t *testing.T) {
		entities := map[string]*models.Entity{
			"users":    {Name: "users"},
			"profiles": {Name: "profiles", Columns: []models.Column{uniqueFkCol("user_id", "users")}},
		}
		cfg := &config.Config{Rules: config.FileConfig{Tables: map[string]config.TableRule{"users": {Count: 20}}}}
		f := newFeeder(t, entities, cfg, 100, nil)

		if got := f.GetRowCount("profiles"); got != 20 {
			t.Errorf("GetRowCount(profiles) = %d, want 20 (capped by users)", got)
		}
	})

	t.Run("non-unique FK does not cap", func(t *testing.T) {
		entities := map[string]*models.Entity{
			"users":  {Name: "users"},
			"orders": {Name: "orders", Columns: []models.Column{fkCol("user_id", "users")}},
		}
		cfg := &config.Config{Rules: config.FileConfig{Tables: map[string]config.TableRule{"users": {Count: 20}}}}
		f := newFeeder(t, entities, cfg, 100, nil)

		if got := f.GetRowCount("orders"); got != 100 {
			t.Errorf("GetRowCount(orders) = %d, want 100 (not capped — FK isn't UNIQUE)", got)
		}
	})

	t.Run("self-referencing unique FK does not recurse or cap itself", func(t *testing.T) {
		entities := map[string]*models.Entity{
			"nodes": {Name: "nodes", Columns: []models.Column{uniqueFkCol("parent_id", "nodes")}},
		}
		f := newFeeder(t, entities, nil, 100, nil)
		if got := f.GetRowCount("nodes"); got != 100 {
			t.Errorf("GetRowCount(nodes) = %d, want 100 (self-reference should be ignored)", got)
		}
	})
}

func TestAutoCappedCounts(t *testing.T) {
	entities := map[string]*models.Entity{
		"users":    {Name: "users"},
		"profiles": {Name: "profiles", Columns: []models.Column{uniqueFkCol("user_id", "users")}},
		"orders":   {Name: "orders"},
	}
	cfg := &config.Config{Rules: config.FileConfig{Tables: map[string]config.TableRule{"users": {Count: 20}}}}
	f := newFeeder(t, entities, cfg, 100, nil)

	caps := f.AutoCappedCounts([]string{"users", "profiles", "orders"})

	if len(caps) != 1 {
		t.Fatalf("AutoCappedCounts = %+v, want exactly one capped entry", caps)
	}
	got := caps[0]
	if got.Table != "profiles" || got.ParentTable != "users" || got.Requested != 100 || got.Capped != 20 {
		t.Errorf("AutoCappedCounts[0] = %+v, want {profiles users 100 20}", got)
	}
}

func TestValidateSchema(t *testing.T) {
	t.Run("valid schema produces no error", func(t *testing.T) {
		entities := map[string]*models.Entity{
			"users": {Name: "users", Columns: []models.Column{{Name: "id", IsPrimaryKey: true}}},
		}
		f := newFeeder(t, entities, nil, 10, nil)
		if err := f.validateSchema([]string{"users"}); err != nil {
			t.Errorf("validateSchema = %v, want nil", err)
		}
	})

	t.Run("pattern and weights on the same column are rejected", func(t *testing.T) {
		entities := map[string]*models.Entity{
			"orders": {Name: "orders", Columns: []models.Column{{Name: "status"}}},
		}
		cfg := cfgWithColumnRule("orders", "status", config.ColumnRule{Pattern: "^A$", Weights: map[string]float64{"A": 1}})
		f := newFeeder(t, entities, cfg, 10, nil)

		if err := f.validateSchema([]string{"orders"}); err == nil {
			t.Error("validateSchema = nil, want an error for pattern+weights on the same column")
		}
	})

	t.Run("UNIQUE FK column requesting more rows than its parent has is rejected", func(t *testing.T) {
		entities := map[string]*models.Entity{
			"users":    {Name: "users"},
			"profiles": {Name: "profiles", Columns: []models.Column{uniqueFkCol("user_id", "users")}},
		}
		cfg := &config.Config{Rules: config.FileConfig{Tables: map[string]config.TableRule{
			"users":    {Count: 5},
			"profiles": {Count: 10}, // explicit override bypasses GetRowCount's own capping
		}}}
		f := newFeeder(t, entities, cfg, 100, nil)

		if err := f.validateSchema([]string{"profiles"}); err == nil {
			t.Error("validateSchema = nil, want an error — profiles requests more rows than users has")
		}
	})

	t.Run("UNIQUE char column too small for the requested row count is rejected", func(t *testing.T) {
		length := int32(1) // 52 possible single-letter values
		entities := map[string]*models.Entity{
			"codes": {Name: "codes", Columns: []models.Column{
				{Name: "letter", Type: models.DataType{BaseType: "varchar", Length: &length}, Constraint: []models.Constraint{{Type: models.Unique.String()}}},
			}},
		}
		f := newFeeder(t, entities, nil, 100, nil) // 100 > 52 possible values
		if err := f.validateSchema([]string{"codes"}); err == nil {
			t.Error("validateSchema = nil, want an error — only 52 distinct single-letter values exist")
		}
	})

	t.Run("UNIQUE column with an invalid pattern is rejected", func(t *testing.T) {
		entities := map[string]*models.Entity{
			"codes": {Name: "codes", Columns: []models.Column{
				{Name: "code", Constraint: []models.Constraint{{Type: models.Unique.String()}}},
			}},
		}
		cfg := cfgWithColumnRule("codes", "code", config.ColumnRule{Pattern: "[unterminated"})
		f := newFeeder(t, entities, cfg, 10, nil)

		if err := f.validateSchema([]string{"codes"}); err == nil {
			t.Error("validateSchema = nil, want an error for an invalid regex pattern")
		}
	})

	t.Run("tables outside tablesToIngest are not checked", func(t *testing.T) {
		length := int32(1)
		entities := map[string]*models.Entity{
			"codes": {Name: "codes", Columns: []models.Column{
				{Name: "letter", Type: models.DataType{BaseType: "varchar", Length: &length}, Constraint: []models.Constraint{{Type: models.Unique.String()}}},
			}},
			"other": {Name: "other", Columns: []models.Column{{Name: "id", IsPrimaryKey: true}}},
		}
		f := newFeeder(t, entities, nil, 100, nil) // 100 rows would fail codes' check if it ran
		if err := f.validateSchema([]string{"other"}); err != nil {
			t.Errorf("validateSchema([other]) = %v, want nil — codes isn't in tablesToIngest so its violation shouldn't surface", err)
		}
	})
}

func TestResolveCorrelatedGroups(t *testing.T) {
	warehouseParent := "warehouses"
	routeParent := "routes"

	orderedPK := models.Column{Name: "id", IsPrimaryKey: true, Type: models.DataType{BaseType: "int4"}}

	entities := map[string]*models.Entity{
		"warehouses": {Name: "warehouses", Columns: []models.Column{orderedPK}},
		"routes": {Name: "routes", Columns: []models.Column{
			orderedPK,
			fkCol("warehouse_id", warehouseParent),
		}},
		"shipments": {Name: "shipments", Columns: []models.Column{
			fkCol("warehouse_id", warehouseParent),
			fkCol("route_id", routeParent),
		}},
	}

	t.Run("builds a correlation index when a correlated pair is detected", func(t *testing.T) {
		db := &fakeDB{columnPairs: map[int64][]int64{1: {101, 102}, 2: {201}}}
		f := newFeeder(t, entities, nil, 100, db)

		groups, err := f.resolveCorrelatedGroups(context.Background(), entities["shipments"], entities)
		if err != nil {
			t.Fatalf("resolveCorrelatedGroups returned an error: %v", err)
		}
		if len(groups) != 1 {
			t.Fatalf("got %d groups, want 1", len(groups))
		}

		g := groups[0]
		if g.KeyColumn != "warehouse_id" || g.CorrelatedColumn != "route_id" {
			t.Errorf("group = %+v, want KeyColumn=warehouse_id, CorrelatedColumn=route_id", g)
		}
		wantKeys := []int64{1, 2}
		if len(g.DistinctKeys) != len(wantKeys) || g.DistinctKeys[0] != 1 || g.DistinctKeys[1] != 2 {
			t.Errorf("DistinctKeys = %v, want %v (sorted)", g.DistinctKeys, wantKeys)
		}
	})

	t.Run("no correlated columns returns nil without touching the database", func(t *testing.T) {
		entities := map[string]*models.Entity{
			"users":  {Name: "users", Columns: []models.Column{{Name: "id", IsPrimaryKey: true}}},
			"orders": {Name: "orders", Columns: []models.Column{fkCol("user_id", "users")}},
		}
		f := newFeeder(t, entities, nil, 100, &fakeDB{columnPairsErr: errors.New("should never be called")})

		groups, err := f.resolveCorrelatedGroups(context.Background(), entities["orders"], entities)
		if err != nil || groups != nil {
			t.Errorf("resolveCorrelatedGroups = (%v, %v), want (nil, nil)", groups, err)
		}
	})

	t.Run("database error is wrapped and returned", func(t *testing.T) {
		db := &fakeDB{columnPairsErr: errors.New("connection refused")}
		f := newFeeder(t, entities, nil, 100, db)

		_, err := f.resolveCorrelatedGroups(context.Background(), entities["shipments"], entities)
		if err == nil {
			t.Fatal("expected an error to propagate from GetColumnPairs")
		}
	})
}

func cfgWithColumnRule(table, column string, rule config.ColumnRule) *config.Config {
	return &config.Config{Rules: config.FileConfig{
		Tables: map[string]config.TableRule{
			table: {Columns: map[string]config.ColumnRule{column: rule}},
		},
	}}
}

func TestNew(t *testing.T) {
	t.Run("wires fields and runs validateSchema", func(t *testing.T) {
		entities := map[string]*models.Entity{
			"users": {Name: "users", Columns: []models.Column{{Name: "id", IsPrimaryKey: true}}},
		}
		f, err := New(&fakeDB{}, config.New(), &models.Input{Count: 10}, entities, []string{"users"})
		if err != nil {
			t.Fatalf("New returned an error for a valid schema: %v", err)
		}
		if f.batchSize != 500 {
			t.Errorf("batchSize = %d, want 500", f.batchSize)
		}
	})

	t.Run("propagates a validateSchema error", func(t *testing.T) {
		length := int32(1)
		entities := map[string]*models.Entity{
			"codes": {Name: "codes", Columns: []models.Column{
				{Name: "letter", Type: models.DataType{BaseType: "varchar", Length: &length}, Constraint: []models.Constraint{{Type: models.Unique.String()}}},
			}},
		}
		_, err := New(&fakeDB{}, config.New(), &models.Input{Count: 100}, entities, []string{"codes"})
		if err == nil {
			t.Fatal("New = nil error, want validateSchema's cardinality error to propagate")
		}
	})
}

func TestUseDBDefault(t *testing.T) {
	boolCol := func(nullable bool, hasDefault bool) models.Column {
		col := models.Column{Name: "is_active", Type: models.DataType{BaseType: "bool"}, Nullable: nullable}
		if hasDefault {
			col.Default = new("false")
		}
		return col
	}

	t.Run("no default means deed must generate a value", func(t *testing.T) {
		if useDBDefault(boolCol(false, false), &config.TableRule{}) {
			t.Error("useDBDefault = true, want false (no schema default to fall back to)")
		}
	})

	t.Run("nullable column with a default still gets generated", func(t *testing.T) {
		if useDBDefault(boolCol(true, true), &config.TableRule{}) {
			t.Error("useDBDefault = true, want false (nullable columns are handled by NullPercentage, not left to the DB default)")
		}
	})

	t.Run("non-bool column is never left to the DB default", func(t *testing.T) {
		col := models.Column{Name: "amount", Type: models.DataType{BaseType: "numeric"}, Default: new("0")}
		if useDBDefault(col, &config.TableRule{}) {
			t.Error("useDBDefault = true, want false (only bool columns are eligible)")
		}
	})

	t.Run("not-null bool with a default and no configured split defers to the DB", func(t *testing.T) {
		if !useDBDefault(boolCol(false, true), &config.TableRule{}) {
			t.Error("useDBDefault = false, want true (NOT NULL bool, has a default, no true/false rule configured)")
		}
	})

	t.Run("not-null bool with a configured true/false split is still generated", func(t *testing.T) {
		tr := &config.TableRule{Columns: map[string]config.ColumnRule{"is_active": {TruePercentage: 70}}}
		if useDBDefault(boolCol(false, true), tr) {
			t.Error("useDBDefault = true, want false — an explicit true/false split should override the DB default")
		}
	})
}

func TestPrepare(t *testing.T) {
	entities := map[string]*models.Entity{
		"users": {Name: "users", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true, HasIdentity: true, Type: models.DataType{BaseType: "int4"}},
			{Name: "is_verified", Type: models.DataType{BaseType: "bool"}, Default: new("false")},
			{Name: "email", Type: models.DataType{BaseType: "varchar"}},
		}},
	}
	f := newFeeder(t, entities, nil, 10, nil)

	colNames, st, err := f.Prepare(context.Background(), "users", entities, &sync.Map{}, f.config)
	if err != nil {
		t.Fatalf("Prepare returned an error: %v", err)
	}
	if st == nil {
		t.Fatal("Prepare returned a nil stream")
	}

	// "id" is an identity column (skipped), "is_verified" has a schema
	// default and no configured true/false split (deferred to the DB
	// default, skipped) — only "email" should be left to generate.
	want := []string{"email"}
	if len(colNames) != len(want) || colNames[0] != want[0] {
		t.Errorf("Prepare colNames = %v, want %v", colNames, want)
	}
}

func TestPrepare_UnknownTable(t *testing.T) {
	f := newFeeder(t, map[string]*models.Entity{}, nil, 10, nil)
	_, _, err := f.Prepare(context.Background(), "ghost", map[string]*models.Entity{}, &sync.Map{}, f.config)
	if err == nil {
		t.Error("Prepare = nil error, want an error for an unknown table")
	}
}
