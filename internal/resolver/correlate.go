package resolver

import "deed/internal/models"

// CorrelatedFKGroup describes two FK columns on the same entity that should
// be resolved together instead of independently, because one column's
// parent table itself has a foreign key pointing at the other column's
// parent table (e.g. a `routes` row already references a specific
// `warehouses` row, so a shipment's `warehouse_id` and `route_id` should
// agree with that same real relationship rather than being picked
// independently). See docs/algorithms.md for the hash-join technique used
// to resolve these together.
type CorrelatedFKGroup struct {
	KeyColumn        string // e.g. "warehouse_id" — the independent side
	KeyParent        string // e.g. "warehouses"
	CorrelatedColumn string // e.g. "route_id" — resolved from the bridge table
	CorrelatedParent string // e.g. "routes"
	BridgeColumn     string // the column on CorrelatedParent referencing KeyParent
}

// FindCorrelatedFKGroups finds pairs of FK columns on entity whose parent
// tables are themselves linked by a foreign key, so the pair should be
// generated together rather than independently. Limited to parents with
// ordered (integer) primary keys; other shapes fall back to independent
// generation. Each column participates in at most one group — if a column
// could ambiguously bridge in more than one way, the first found wins and
// the rest fall back to independent generation.
func FindCorrelatedFKGroups(entity *models.Entity, allEntities map[string]*models.Entity) []CorrelatedFKGroup {
	type fkCol struct {
		name   string
		parent string
	}

	var fkCols []fkCol
	for _, col := range entity.Columns {
		parent, ok := col.FK()
		if !ok || parent == entity.Name {
			continue
		}
		fkCols = append(fkCols, fkCol{name: col.Name, parent: parent})
	}

	var groups []CorrelatedFKGroup
	claimed := make(map[string]bool) // column name -> already part of a group

	for i := range fkCols {
		keyCol := fkCols[i]
		if claimed[keyCol.name] {
			continue
		}

		keyParentEntity, ok := allEntities[keyCol.parent]
		if !ok || !hasOrderedPK(keyParentEntity) {
			continue
		}

		for j := range fkCols {
			if i == j {
				continue
			}
			corrCol := fkCols[j]
			if claimed[corrCol.name] || corrCol.parent == keyCol.parent {
				continue
			}

			corrParentEntity, ok := allEntities[corrCol.parent]
			if !ok || !hasOrderedPK(corrParentEntity) {
				continue
			}

			bridgeCol := findBridgeColumn(corrParentEntity, keyCol.parent)
			if bridgeCol == "" {
				continue
			}

			groups = append(groups, CorrelatedFKGroup{
				KeyColumn:        keyCol.name,
				KeyParent:        keyCol.parent,
				CorrelatedColumn: corrCol.name,
				CorrelatedParent: corrCol.parent,
				BridgeColumn:     bridgeCol,
			})
			claimed[keyCol.name] = true
			claimed[corrCol.name] = true
			break
		}
	}

	return groups
}

func hasOrderedPK(e *models.Entity) bool {
	pk := e.PK()
	return pk != nil && pk.IsOrdered()
}

// findBridgeColumn returns the name of the column on entity whose FK points
// at targetParent, or "" if none exists.
func findBridgeColumn(entity *models.Entity, targetParent string) string {
	for _, col := range entity.Columns {
		parent, ok := col.FK()
		if ok && parent == targetParent {
			return col.Name
		}
	}
	return ""
}
