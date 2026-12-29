package models

import (
	"slices"
	"strings"
)

type Entity struct {
	Schema  string
	Name    string
	Columns []Column
	// Constraints holds table-level constraints that aren't naturally
	// scoped to a single column — currently just CHECK constraints, since a
	// CHECK can reference multiple columns at once (e.g. `end_time >
	// start_time`). See internal/resolver.FindCheckPlans.
	Constraints []Constraint
}

type Column struct {
	Name         string
	Type         DataType
	Constraint   []Constraint
	Nullable     bool
	Default      *string
	HasIdentity  bool
	IsPrimaryKey bool
	EnumValues   []string
}

// DataType captures the full PostgreSQL type signature.
type DataType struct {
	BaseType  string // e.g., "VARCHAR", "NUMERIC", "INT"
	DBType    string
	Precision *int // e.g., 10 for NUMERIC(10,2) or 255 for VARCHAR(255)
	Scale     *int // e.g., 2 for NUMERIC(10,2)
	Radix     *int
	Length    *int32
}

type Constraint struct {
	Name             string
	Type             string
	CheckClause      *string // populated when Type == string(Check)
	ReferencedTable  *string
	ReferencedColumn *string
}

// FK returns Foreign Key (FK) relationship details directly from a column's constraints
// TODO: handle composite FKs
func (c *Column) FK() (parentTable string, ok bool) {
	for _, ctr := range c.Constraint {
		if ctr.Type == ForeignKey.String() && ctr.ReferencedTable != nil && *ctr.ReferencedTable != "" {
			return *ctr.ReferencedTable, true
		}
	}
	return "", false
}

func (c *Column) IsAutoIncrement() bool {
	dt := strings.ToLower(c.Type.BaseType)

	if c.IsPrimaryKey && c.Default != nil && c.Type.BaseType != "uuid" {
		return true
	} else if c.HasIdentity {
		return true
	} else {
		strings.Contains(dt, "serial")
	}
	return false
}

func (c *Column) HasUniqueConstraint() bool {
	for _, c := range c.Constraint {
		if c.Type == Unique.String() {
			return true
		}
	}
	return false
}

// PK returns Primary Key column for an Entity
func (e *Entity) PK() *Column {
	for _, c := range e.Columns {
		if c.IsPrimaryKey {
			return &c
		}
	}
	return nil
}

// IsOrdered validates whether the column can be sorted (i.e ordered) based on its data type.
func (c *Column) IsOrdered() bool {
	return slices.Contains([]string{"int", "int8", "int4", "serial"}, c.Type.BaseType)
}

func (e *Entity) DirectDependencies() []string {
	seen := make(map[string]bool)
	var deps []string

	for _, col := range e.Columns {
		parent, isFK := col.FK()
		// Ignore self-referencing foreign keys and duplicates
		if isFK && parent != e.Name && !seen[parent] {
			seen[parent] = true
			deps = append(deps, parent)
		}
	}

	return deps
}

type Bound struct {
	Lower int
	Upper int
}
