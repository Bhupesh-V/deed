package resolver

import (
	"github.com/Bhupesh-V/deed/internal/models"
	"testing"
)

func pkColumn(name, baseType string) models.Column {
	return models.Column{
		Name:         name,
		IsPrimaryKey: true,
		Type:         models.DataType{BaseType: baseType},
	}
}

func fkColumn(name, parentTable string) models.Column {
	return models.Column{
		Name: name,
		Constraint: []models.Constraint{
			{Type: models.ForeignKey.String(), ReferencedTable: new(parentTable)},
		},
	}
}

// warehouseRouteShipmentSchema builds the canonical example from
// docs/algorithms.md: shipments references both warehouses and routes
// directly, and routes itself references warehouses — so
// (shipments.warehouse_id, shipments.route_id) should be detected as
// correlated via routes.warehouse_id.
func warehouseRouteShipmentSchema() map[string]*models.Entity {
	warehouses := &models.Entity{
		Name:    "warehouses",
		Columns: []models.Column{pkColumn("id", "int4")},
	}
	routes := &models.Entity{
		Name: "routes",
		Columns: []models.Column{
			pkColumn("id", "int4"),
			fkColumn("warehouse_id", "warehouses"),
		},
	}
	shipments := &models.Entity{
		Name: "shipments",
		Columns: []models.Column{
			pkColumn("id", "int4"),
			fkColumn("warehouse_id", "warehouses"),
			fkColumn("route_id", "routes"),
		},
	}

	return map[string]*models.Entity{
		"warehouses": warehouses,
		"routes":     routes,
		"shipments":  shipments,
	}
}

func TestFindCorrelatedFKGroups_DetectsBridgedPair(t *testing.T) {
	entities := warehouseRouteShipmentSchema()

	groups := FindCorrelatedFKGroups(entities["shipments"], entities)

	if len(groups) != 1 {
		t.Fatalf("expected 1 correlated group, got %d: %+v", len(groups), groups)
	}

	want := CorrelatedFKGroup{
		KeyColumn:        "warehouse_id",
		KeyParent:        "warehouses",
		CorrelatedColumn: "route_id",
		CorrelatedParent: "routes",
		BridgeColumn:     "warehouse_id",
	}
	if groups[0] != want {
		t.Errorf("got %+v, want %+v", groups[0], want)
	}
}

func TestFindCorrelatedFKGroups_NoBridgeColumn(t *testing.T) {
	entities := warehouseRouteShipmentSchema()
	// Remove the bridge: routes no longer references warehouses.
	entities["routes"].Columns = []models.Column{pkColumn("id", "int4")}

	groups := FindCorrelatedFKGroups(entities["shipments"], entities)
	if len(groups) != 0 {
		t.Errorf("expected no groups without a bridge column, got %+v", groups)
	}
}

func TestFindCorrelatedFKGroups_NonOrderedPKSkipped(t *testing.T) {
	entities := warehouseRouteShipmentSchema()
	// routes now has a uuid PK, outside v1 scope.
	entities["routes"].Columns[0] = pkColumn("id", "uuid")

	groups := FindCorrelatedFKGroups(entities["shipments"], entities)
	if len(groups) != 0 {
		t.Errorf("expected no groups when correlated parent's PK isn't ordered, got %+v", groups)
	}
}

func TestFindCorrelatedFKGroups_SingleFKColumn(t *testing.T) {
	entities := warehouseRouteShipmentSchema()
	entity := &models.Entity{
		Name: "profiles",
		Columns: []models.Column{
			pkColumn("id", "int4"),
			fkColumn("warehouse_id", "warehouses"),
		},
	}
	entities["profiles"] = entity

	groups := FindCorrelatedFKGroups(entity, entities)
	if len(groups) != 0 {
		t.Errorf("expected no groups with only one FK column, got %+v", groups)
	}
}

func TestFindCorrelatedFKGroups_SelfReferencingFKIgnored(t *testing.T) {
	entities := warehouseRouteShipmentSchema()
	entity := &models.Entity{
		Name: "categories",
		Columns: []models.Column{
			pkColumn("id", "int4"),
			fkColumn("parent_category_id", "categories"),
			fkColumn("warehouse_id", "warehouses"),
		},
	}
	entities["categories"] = entity

	groups := FindCorrelatedFKGroups(entity, entities)
	if len(groups) != 0 {
		t.Errorf("expected no groups when the only other FK is self-referencing, got %+v", groups)
	}
}

func TestFindCorrelatedFKGroups_NoSharedParentNoGroup(t *testing.T) {
	entities := warehouseRouteShipmentSchema()
	// carriers has no relation to warehouses or routes at all.
	entities["carriers"] = &models.Entity{
		Name:    "carriers",
		Columns: []models.Column{pkColumn("id", "int4")},
	}
	entity := &models.Entity{
		Name: "unrelated_shipments",
		Columns: []models.Column{
			pkColumn("id", "int4"),
			fkColumn("warehouse_id", "warehouses"),
			fkColumn("carrier_id", "carriers"),
		},
	}
	entities["unrelated_shipments"] = entity

	groups := FindCorrelatedFKGroups(entity, entities)
	if len(groups) != 0 {
		t.Errorf("expected no groups when neither parent bridges to the other, got %+v", groups)
	}
}
