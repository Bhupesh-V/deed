package stream

import (
	"context"
	"encoding/json"
	"github.com/Bhupesh-V/deed/internal/config"
	"github.com/Bhupesh-V/deed/internal/models"
	"slices"
	"strings"
	"sync"
	"testing"
)

// newTestStream builds a Stream with totalRows=0 so its background worker
// pool finishes immediately with no batches produced, leaving st.generate
// safe to call directly and in isolation for dispatch tests.
func newTestStream(t *testing.T, entity *models.Entity, entities map[string]*models.Entity, cfg *config.Config) *Stream {
	t.Helper()
	if entities == nil {
		entities = map[string]*models.Entity{}
	}
	entities[entity.Name] = entity
	if cfg == nil {
		cfg = config.New()
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	return New(ctx, 0, 500, entity.Columns, entity, entities, &sync.Map{}, cfg, nil, nil)
}

func cfgWithColumnRule(table, column string, rule config.ColumnRule) *config.Config {
	return &config.Config{Rules: config.FileConfig{
		Tables: map[string]config.TableRule{
			table: {Columns: map[string]config.ColumnRule{column: rule}},
		},
	}}
}

func TestGenerate_NullPercentage(t *testing.T) {
	entity := &models.Entity{Name: "users", Columns: []models.Column{
		{Name: "nickname", Type: models.DataType{BaseType: "varchar"}, Nullable: true},
	}}

	t.Run("100% always NULL", func(t *testing.T) {
		cfg := cfgWithColumnRule("users", "nickname", config.ColumnRule{NullPercentage: 100})
		st := newTestStream(t, entity, nil, cfg)
		for i := int64(1); i <= 20; i++ {
			if got := st.generate(0, entity.Columns[0], i); got != nil {
				t.Errorf("row %d: generate() = %v, want nil (NullPercentage: 100)", i, got)
			}
		}
	})

	t.Run("no rule never NULL", func(t *testing.T) {
		st := newTestStream(t, entity, nil, nil)
		for i := int64(1); i <= 20; i++ {
			if got := st.generate(0, entity.Columns[0], i); got == nil {
				t.Errorf("row %d: generate() = nil, want a value (no NullPercentage configured)", i)
			}
		}
	})
}

func TestGenerate_Weights(t *testing.T) {
	entity := &models.Entity{Name: "orders", Columns: []models.Column{
		{Name: "status", Type: models.DataType{BaseType: "varchar"}},
	}}
	cfg := cfgWithColumnRule("orders", "status", config.ColumnRule{Weights: map[string]float64{"ONLY_OPTION": 100}})
	st := newTestStream(t, entity, nil, cfg)

	for i := int64(1); i <= 10; i++ {
		got := st.generate(0, entity.Columns[0], i)
		if got != "ONLY_OPTION" {
			t.Errorf("row %d: generate() = %v, want ONLY_OPTION (single-option weights)", i, got)
		}
	}
}

func TestGenerate_Pattern(t *testing.T) {
	t.Run("non-unique literal pattern", func(t *testing.T) {
		entity := &models.Entity{Name: "orders", Columns: []models.Column{
			{Name: "code", Type: models.DataType{BaseType: "varchar"}},
		}}
		cfg := cfgWithColumnRule("orders", "code", config.ColumnRule{Pattern: "^FIXED$"})
		st := newTestStream(t, entity, nil, cfg)

		if got := st.generate(0, entity.Columns[0], 1); got != "FIXED" {
			t.Errorf("generate() = %v, want FIXED", got)
		}
	})

	t.Run("unique literal pattern", func(t *testing.T) {
		entity := &models.Entity{Name: "orders", Columns: []models.Column{
			{
				Name:       "code",
				Type:       models.DataType{BaseType: "varchar"},
				Constraint: []models.Constraint{{Type: models.Unique.String()}},
			},
		}}
		cfg := cfgWithColumnRule("orders", "code", config.ColumnRule{Pattern: "^FIXED$"})
		st := newTestStream(t, entity, nil, cfg)

		if got := st.generate(0, entity.Columns[0], 1); got != "FIXED" {
			t.Errorf("generate() = %v, want FIXED", got)
		}
	})

	t.Run("invalid pattern records an error", func(t *testing.T) {
		entity := &models.Entity{Name: "orders", Columns: []models.Column{
			{Name: "code", Type: models.DataType{BaseType: "varchar"}},
		}}
		cfg := cfgWithColumnRule("orders", "code", config.ColumnRule{Pattern: "[unterminated"})
		st := newTestStream(t, entity, nil, cfg)

		st.generate(0, entity.Columns[0], 1)
		if err := st.Err(); err == nil {
			t.Error("Err() = nil, want an error for an invalid regex pattern")
		}
	})
}

func TestGenerate_ForeignKey(t *testing.T) {
	t.Run("ordered integer PK", func(t *testing.T) {
		countries := &models.Entity{Name: "countries", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true, Type: models.DataType{BaseType: "int4"}},
		}}
		orders := &models.Entity{Name: "orders", Columns: []models.Column{
			{Name: "country_id", Constraint: []models.Constraint{{Type: models.ForeignKey.String(), ReferencedTable: new(string)}}},
		}}
		*orders.Columns[0].Constraint[0].ReferencedTable = "countries"

		entities := map[string]*models.Entity{"countries": countries}
		st := newTestStream(t, orders, entities, nil)
		st.bounds.Store("countries", &models.Bound{Lower: 1, Upper: 10})

		for i := int64(1); i <= 20; i++ {
			got, ok := st.generate(0, orders.Columns[0], i).(int64)
			if !ok {
				t.Fatalf("row %d: generate() did not return an int64", i)
			}
			if got < 1 || got > 10 {
				t.Errorf("row %d: generate() = %d, want a value in [1,10]", i, got)
			}
		}
	})

	t.Run("missing bounds records an error", func(t *testing.T) {
		countries := &models.Entity{Name: "countries", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true, Type: models.DataType{BaseType: "int4"}},
		}}
		orders := &models.Entity{Name: "orders", Columns: []models.Column{
			{Name: "country_id", Constraint: []models.Constraint{{Type: models.ForeignKey.String(), ReferencedTable: new(string)}}},
		}}
		*orders.Columns[0].Constraint[0].ReferencedTable = "countries"

		entities := map[string]*models.Entity{"countries": countries}
		st := newTestStream(t, orders, entities, nil)
		// Deliberately not storing bounds for "countries".

		st.generate(0, orders.Columns[0], 1)
		if err := st.Err(); err == nil {
			t.Error("Err() = nil, want an error when a FK parent's bounds were never loaded")
		}
	})

	t.Run("uuid PK", func(t *testing.T) {
		accounts := &models.Entity{Name: "accounts", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true, Type: models.DataType{BaseType: "uuid"}},
		}}
		sessions := &models.Entity{Name: "sessions", Columns: []models.Column{
			{Name: "account_id", Constraint: []models.Constraint{{Type: models.ForeignKey.String(), ReferencedTable: new(string)}}},
		}}
		*sessions.Columns[0].Constraint[0].ReferencedTable = "accounts"

		entities := map[string]*models.Entity{"accounts": accounts}
		st := newTestStream(t, sessions, entities, nil)
		st.bounds.Store("accounts", &models.Bound{Lower: 1, Upper: 5})

		got, ok := st.generate(0, sessions.Columns[0], 1).(string)
		if !ok || len(got) != 36 {
			t.Errorf("generate() = %v, want a 36-character UUID string", got)
		}
	})

	t.Run("string PK", func(t *testing.T) {
		length := int32(6)
		tags := &models.Entity{Name: "tags", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true, Type: models.DataType{BaseType: "varchar", Length: &length}},
		}}
		posts := &models.Entity{Name: "posts", Columns: []models.Column{
			{Name: "tag_id", Constraint: []models.Constraint{{Type: models.ForeignKey.String(), ReferencedTable: new(string)}}},
		}}
		*posts.Columns[0].Constraint[0].ReferencedTable = "tags"

		entities := map[string]*models.Entity{"tags": tags}
		st := newTestStream(t, posts, entities, nil)
		st.bounds.Store("tags", &models.Bound{Lower: 1, Upper: 100})

		got, ok := st.generate(0, posts.Columns[0], 1).(string)
		if !ok || len(got) != 6 {
			t.Errorf("generate() = %v, want a 6-character string", got)
		}
	})

	t.Run("self-referencing nullable FK returns nil without error", func(t *testing.T) {
		categories := &models.Entity{Name: "categories", Columns: []models.Column{
			{
				Name:       "parent_id",
				Nullable:   true,
				Constraint: []models.Constraint{{Type: models.ForeignKey.String(), ReferencedTable: new(string)}},
			},
		}}
		*categories.Columns[0].Constraint[0].ReferencedTable = "categories"

		st := newTestStream(t, categories, nil, nil)
		if got := st.generate(0, categories.Columns[0], 1); got != nil {
			t.Errorf("generate() = %v, want nil", got)
		}
		if err := st.Err(); err != nil {
			t.Errorf("Err() = %v, want nil for a nullable self-referencing FK", err)
		}
	})

	t.Run("self-referencing NOT NULL FK returns nil and records an error", func(t *testing.T) {
		categories := &models.Entity{Name: "categories", Columns: []models.Column{
			{
				Name:       "parent_id",
				Nullable:   false,
				Constraint: []models.Constraint{{Type: models.ForeignKey.String(), ReferencedTable: new(string)}},
			},
		}}
		*categories.Columns[0].Constraint[0].ReferencedTable = "categories"

		st := newTestStream(t, categories, nil, nil)
		if got := st.generate(0, categories.Columns[0], 1); got != nil {
			t.Errorf("generate() = %v, want nil", got)
		}
		if err := st.Err(); err == nil || !strings.Contains(err.Error(), "self-referencing") {
			t.Errorf("Err() = %v, want an error mentioning the self-referencing FK", err)
		}
	})
}

func TestGenerate_BaseTypeDefaults(t *testing.T) {
	entity := func(baseType string, extra models.Column) *models.Entity {
		col := models.Column{Name: "col", Type: models.DataType{BaseType: baseType}}
		if extra.Name != "" {
			col = extra
			col.Type = models.DataType{BaseType: baseType}
		}
		return &models.Entity{Name: "t", Columns: []models.Column{col}}
	}

	t.Run("int", func(t *testing.T) {
		e := entity("int4", models.Column{})
		st := newTestStream(t, e, nil, nil)
		if got := st.generate(0, e.Columns[0], 41); got != int64(42) {
			t.Errorf("generate() = %v, want 42 (rowIndex+1)", got)
		}
	})

	t.Run("bool without rule alternates by row parity", func(t *testing.T) {
		e := entity("bool", models.Column{})
		st := newTestStream(t, e, nil, nil)
		if got := st.generate(0, e.Columns[0], 2); got != true {
			t.Errorf("generate() for even row = %v, want true", got)
		}
		if got := st.generate(0, e.Columns[0], 3); got != false {
			t.Errorf("generate() for odd row = %v, want false", got)
		}
	})

	t.Run("bool with 100% true rule", func(t *testing.T) {
		e := entity("bool", models.Column{Name: "flag"})
		cfg := cfgWithColumnRule("t", "flag", config.ColumnRule{TruePercentage: 100})
		st := newTestStream(t, e, nil, cfg)
		for i := int64(1); i <= 10; i++ {
			if got := st.generate(0, e.Columns[0], i); got != true {
				t.Errorf("row %d: generate() = %v, want true (TruePercentage: 100)", i, got)
			}
		}
	})

	t.Run("bytea nullable returns nil", func(t *testing.T) {
		e := entity("bytea", models.Column{Name: "blob", Nullable: true})
		st := newTestStream(t, e, nil, nil)
		if got := st.generate(0, e.Columns[0], 1); got != nil {
			t.Errorf("generate() = %v, want nil", got)
		}
	})

	t.Run("bytea not null returns a placeholder", func(t *testing.T) {
		e := entity("bytea", models.Column{Name: "blob"})
		st := newTestStream(t, e, nil, nil)
		got, ok := st.generate(0, e.Columns[0], 7).([]byte)
		if !ok || string(got) != "generated-7" {
			t.Errorf("generate() = %v, want \"generated-7\"", got)
		}
	})

	t.Run("jsonb with configured spec", func(t *testing.T) {
		e := entity("jsonb", models.Column{Name: "attrs"})
		cfg := cfgWithColumnRule("t", "attrs", config.ColumnRule{Spec: json.RawMessage(`{"a":1}`)})
		st := newTestStream(t, e, nil, cfg)
		got, ok := st.generate(0, e.Columns[0], 1).(json.RawMessage)
		if !ok || string(got) != `{"a":1}` {
			t.Errorf("generate() = %v, want the configured spec", got)
		}
	})

	t.Run("jsonb without spec returns the default placeholder", func(t *testing.T) {
		e := entity("jsonb", models.Column{Name: "attrs"})
		st := newTestStream(t, e, nil, nil)
		got, ok := st.generate(0, e.Columns[0], 1).(json.RawMessage)
		if !ok || string(got) != `{"generated": true}` {
			t.Errorf("generate() = %v, want the default placeholder", got)
		}
	})

	t.Run("varchar with length respects it", func(t *testing.T) {
		length := int32(10)
		e := entity("varchar", models.Column{Name: "name"})
		e.Columns[0].Type.Length = &length
		st := newTestStream(t, e, nil, nil)
		got, ok := st.generate(0, e.Columns[0], 1).(string)
		if !ok || len(got) != 10 {
			t.Errorf("generate() = %q, want a 10-character string", got)
		}
	})

	t.Run("numeric with precision and scale returns a float", func(t *testing.T) {
		precision, scale := 5, 2
		e := &models.Entity{Name: "t", Columns: []models.Column{{
			Name: "amount",
			Type: models.DataType{BaseType: "numeric", Precision: &precision, Scale: &scale},
		}}}
		st := newTestStream(t, e, nil, nil)
		if _, ok := st.generate(0, e.Columns[0], 1).(float64); !ok {
			t.Errorf("generate() did not return a float64 for a numeric column with precision/scale set")
		}
	})

	t.Run("numeric without precision or scale returns empty", func(t *testing.T) {
		e := entity("numeric", models.Column{})
		st := newTestStream(t, e, nil, nil)
		if got := st.generate(0, e.Columns[0], 1); got != "" {
			t.Errorf("generate() = %v, want \"\" when precision/scale aren't set", got)
		}
	})

	t.Run("inet returns a dotted IPv4 address", func(t *testing.T) {
		e := entity("inet", models.Column{})
		st := newTestStream(t, e, nil, nil)
		got, ok := st.generate(0, e.Columns[0], 1).(string)
		if !ok || strings.Count(got, ".") != 3 {
			t.Errorf("generate() = %q, want a dotted IPv4 address", got)
		}
	})

	t.Run("text array returns 7 letter-groups", func(t *testing.T) {
		e := entity("_varchar", models.Column{})
		st := newTestStream(t, e, nil, nil)
		got, ok := st.generate(0, e.Columns[0], 1).([]string)
		if !ok || len(got) != 7 {
			t.Errorf("generate() = %v, want a 7-element string slice", got)
		}
	})

	t.Run("int array returns 5 ints", func(t *testing.T) {
		e := entity("_int4", models.Column{})
		st := newTestStream(t, e, nil, nil)
		got, ok := st.generate(0, e.Columns[0], 1).([]int)
		if !ok || len(got) != 5 {
			t.Errorf("generate() = %v, want a 5-element int slice", got)
		}
	})

	t.Run("enum returns one of the declared values", func(t *testing.T) {
		e := &models.Entity{Name: "t", Columns: []models.Column{{
			Name:       "status",
			Type:       models.DataType{BaseType: "status_enum", DBType: "USER-DEFINED"},
			EnumValues: []string{"A", "B", "C"},
		}}}
		st := newTestStream(t, e, nil, nil)
		got, ok := st.generate(0, e.Columns[0], 1).(string)
		if !ok {
			t.Fatalf("generate() did not return a string")
		}
		valid := map[string]bool{"A": true, "B": true, "C": true}
		if !valid[got] {
			t.Errorf("generate() = %q, want one of A/B/C", got)
		}
	})
}

// TestRowGeneration_CorrelatedGroups exercises the full public pipeline
// (New -> Next -> Values), not just generate() directly, since correlated
// groups are resolved in startWorkerPool before generate() runs. Confirms
// every row's two FK columns actually co-occur in the prebuilt index — the
// same property verified live against Postgres during development, now
// checked in-process on every test run.
func TestRowGeneration_CorrelatedGroups(t *testing.T) {
	warehouseFK := new(string)
	*warehouseFK = "warehouses"
	routeFK := new(string)
	*routeFK = "routes"

	shipments := &models.Entity{Name: "shipments", Columns: []models.Column{
		{Name: "warehouse_id", Constraint: []models.Constraint{{Type: models.ForeignKey.String(), ReferencedTable: warehouseFK}}},
		{Name: "route_id", Constraint: []models.Constraint{{Type: models.ForeignKey.String(), ReferencedTable: routeFK}}},
	}}

	index := map[int64][]int64{
		1: {101, 102},
		2: {201},
		3: {301, 302},
	}
	distinctKeys := []int64{1, 2, 3}
	groups := []CorrelatedGroup{{
		KeyColumn:        "warehouse_id",
		CorrelatedColumn: "route_id",
		Index:            index,
		DistinctKeys:     distinctKeys,
	}}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	const totalRows = 200
	st := New(ctx, totalRows, 50, shipments.Columns, shipments,
		map[string]*models.Entity{"shipments": shipments}, &sync.Map{}, config.New(), groups, nil)

	seenRoutes := map[int64]bool{}
	rows := 0
	for st.Next() {
		vals, err := st.Values()
		if err != nil {
			t.Fatalf("Values() error: %v", err)
		}
		warehouseID := vals[0].(int64)
		routeID := vals[1].(int64)

		valid := slices.Contains(index[warehouseID], routeID)
		if valid {
			seenRoutes[routeID] = true
		}
		if !valid {
			t.Fatalf("row with warehouse_id=%d, route_id=%d — route does not belong to that warehouse in the index", warehouseID, routeID)
		}
		rows++
	}
	if err := st.Err(); err != nil {
		t.Fatalf("stream error: %v", err)
	}
	if rows != totalRows {
		t.Fatalf("got %d rows, want %d", rows, totalRows)
	}

	// Real variety, not a degenerate always-same-pick pass (regression check
	// for the counter-periodicity bug found during development).
	if len(seenRoutes) < 4 {
		t.Errorf("only saw %d distinct route_ids across %d rows picked from %d total routes — expected more variety", len(seenRoutes), totalRows, 5)
	}
}

func TestRollsNull(t *testing.T) {
	tests := []struct {
		name    string
		rule    *config.ColumnRule
		rowIdx  int64
		colKey  string
		wantAny bool // we only assert it's deterministic + bounded, see below
	}{
		{"nil rule never rolls null", nil, 1, "t:c", false},
		{"zero percentage never rolls null", &config.ColumnRule{NullPercentage: 0}, 1, "t:c", false},
		{"negative percentage never rolls null", &config.ColumnRule{NullPercentage: -5}, 1, "t:c", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rollsNull(tt.rule, tt.rowIdx, tt.colKey); got != tt.wantAny {
				t.Errorf("rollsNull() = %v, want %v", got, tt.wantAny)
			}
		})
	}

	t.Run("100% always rolls null regardless of row", func(t *testing.T) {
		rule := &config.ColumnRule{NullPercentage: 100}
		for i := int64(1); i <= 50; i++ {
			if !rollsNull(rule, i, "t:c") {
				t.Errorf("row %d: rollsNull() = false, want true (100%%)", i)
			}
		}
	})

	t.Run("over-100 percentage is clamped to 100", func(t *testing.T) {
		rule := &config.ColumnRule{NullPercentage: 250}
		for i := int64(1); i <= 20; i++ {
			if !rollsNull(rule, i, "t:c") {
				t.Errorf("row %d: rollsNull() = false, want true (clamped to 100%%)", i)
			}
		}
	})

	t.Run("is deterministic for the same row and column key", func(t *testing.T) {
		rule := &config.ColumnRule{NullPercentage: 50}
		first := rollsNull(rule, 42, "t:c")
		second := rollsNull(rule, 42, "t:c")
		if first != second {
			t.Errorf("rollsNull is not deterministic: got %v then %v for the same inputs", first, second)
		}
	})
}
