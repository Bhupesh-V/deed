package models

import (
	"reflect"
	"testing"
)

func TestColumn_FK(t *testing.T) {
	tests := []struct {
		name       string
		col        Column
		wantParent string
		wantOK     bool
	}{
		{
			name:       "no constraints",
			col:        Column{},
			wantParent: "",
			wantOK:     false,
		},
		{
			name: "non-FK constraint ignored",
			col: Column{
				Constraint: []Constraint{{Type: Unique.String()}},
			},
			wantParent: "",
			wantOK:     false,
		},
		{
			name: "FK constraint with nil ReferencedTable ignored",
			col: Column{
				Constraint: []Constraint{{Type: ForeignKey.String(), ReferencedTable: nil}},
			},
			wantParent: "",
			wantOK:     false,
		},
		{
			name: "FK constraint with empty ReferencedTable ignored",
			col: Column{
				Constraint: []Constraint{{Type: ForeignKey.String(), ReferencedTable: new(string)}},
			},
			wantParent: "",
			wantOK:     false,
		},
		{
			name: "valid FK constraint",
			col: Column{
				Constraint: []Constraint{{Type: ForeignKey.String(), ReferencedTable: new("users")}},
			},
			wantParent: "users",
			wantOK:     true,
		},
		{
			name: "first FK constraint wins when more than one is present",
			col: Column{
				Constraint: []Constraint{
					{Type: ForeignKey.String(), ReferencedTable: new("users")},
					{Type: ForeignKey.String(), ReferencedTable: new("accounts")},
				},
			},
			wantParent: "users",
			wantOK:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotParent, gotOK := tt.col.FK()
			if gotParent != tt.wantParent || gotOK != tt.wantOK {
				t.Errorf("FK() = (%q, %v), want (%q, %v)", gotParent, gotOK, tt.wantParent, tt.wantOK)
			}
		})
	}
}

func TestColumn_IsAutoIncrement(t *testing.T) {
	tests := []struct {
		name string
		col  Column
		want bool
	}{
		{
			name: "primary key with a default, non-uuid",
			col:  Column{IsPrimaryKey: true, Default: new("nextval(...)"), Type: DataType{BaseType: "int4"}},
			want: true,
		},
		{
			name: "primary key with a default, but uuid type is excluded",
			col:  Column{IsPrimaryKey: true, Default: new("gen_random_uuid()"), Type: DataType{BaseType: "uuid"}},
			want: false,
		},
		{
			name: "primary key with no default",
			col:  Column{IsPrimaryKey: true, Type: DataType{BaseType: "int4"}},
			want: false,
		},
		{
			name: "identity column",
			col:  Column{HasIdentity: true},
			want: true,
		},
		{
			name: "plain serial base type with no identity and no PK default",
			// NOTE: this documents current behavior, not necessarily intended
			// behavior — the "serial" branch in IsAutoIncrement computes
			// strings.Contains(dt, "serial") but never returns or uses the
			// result, so a plain serial-typed column that isn't flagged
			// IsPrimaryKey+Default or HasIdentity is NOT detected as
			// auto-increment here. Worth a look upstream.
			col:  Column{Type: DataType{BaseType: "serial"}},
			want: false,
		},
		{
			name: "ordinary column",
			col:  Column{Type: DataType{BaseType: "varchar"}},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.col.IsAutoIncrement(); got != tt.want {
				t.Errorf("IsAutoIncrement() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestColumn_HasUniqueConstraint(t *testing.T) {
	tests := []struct {
		name string
		col  Column
		want bool
	}{
		{name: "no constraints", col: Column{}, want: false},
		{name: "unique constraint present", col: Column{Constraint: []Constraint{{Type: Unique.String()}}}, want: true},
		{name: "other constraint types don't count", col: Column{Constraint: []Constraint{{Type: ForeignKey.String()}, {Type: Check.String()}}}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.col.HasUniqueConstraint(); got != tt.want {
				t.Errorf("HasUniqueConstraint() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEntity_PK(t *testing.T) {
	t.Run("returns the primary key column", func(t *testing.T) {
		e := Entity{Columns: []Column{
			{Name: "name"},
			{Name: "id", IsPrimaryKey: true},
			{Name: "created_at"},
		}}
		pk := e.PK()
		if pk == nil || pk.Name != "id" {
			t.Fatalf("PK() = %+v, want column named id", pk)
		}
	})

	t.Run("returns nil when no column is a primary key", func(t *testing.T) {
		e := Entity{Columns: []Column{{Name: "name"}}}
		if pk := e.PK(); pk != nil {
			t.Errorf("PK() = %+v, want nil", pk)
		}
	})
}

func TestColumn_IsOrdered(t *testing.T) {
	tests := []struct {
		baseType string
		want     bool
	}{
		{"int", true},
		{"int4", true},
		{"int8", true},
		{"serial", true},
		{"uuid", false},
		{"varchar", false},
		{"text", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.baseType, func(t *testing.T) {
			col := Column{Type: DataType{BaseType: tt.baseType}}
			if got := col.IsOrdered(); got != tt.want {
				t.Errorf("IsOrdered() for base type %q = %v, want %v", tt.baseType, got, tt.want)
			}
		})
	}
}

func TestEntity_DirectDependencies(t *testing.T) {
	t.Run("collects distinct non-self-referencing FK parents in column order", func(t *testing.T) {
		e := Entity{
			Name: "orders",
			Columns: []Column{
				{Name: "id", IsPrimaryKey: true},
				{Name: "user_id", Constraint: []Constraint{{Type: ForeignKey.String(), ReferencedTable: new("users")}}},
				{Name: "warehouse_id", Constraint: []Constraint{{Type: ForeignKey.String(), ReferencedTable: new("warehouses")}}},
				{Name: "backup_user_id", Constraint: []Constraint{{Type: ForeignKey.String(), ReferencedTable: new("users")}}},
			},
		}

		got := e.DirectDependencies()
		want := []string{"users", "warehouses"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("DirectDependencies() = %v, want %v", got, want)
		}
	})

	t.Run("excludes self-referencing FKs", func(t *testing.T) {
		e := Entity{
			Name: "categories",
			Columns: []Column{
				{Name: "id", IsPrimaryKey: true},
				{Name: "parent_category_id", Constraint: []Constraint{{Type: ForeignKey.String(), ReferencedTable: new("categories")}}},
			},
		}

		if got := e.DirectDependencies(); len(got) != 0 {
			t.Errorf("DirectDependencies() = %v, want empty (self-reference excluded)", got)
		}
	})

	t.Run("no FK columns returns empty", func(t *testing.T) {
		e := Entity{Name: "countries", Columns: []Column{{Name: "id", IsPrimaryKey: true}}}
		if got := e.DirectDependencies(); len(got) != 0 {
			t.Errorf("DirectDependencies() = %v, want empty", got)
		}
	})
}
