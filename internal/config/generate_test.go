package config

import (
	"github.com/Bhupesh-V/deed/internal/models"
	"testing"
)

func TestGenerateFromEntities_AutoIgnoresSchemaMigrations(t *testing.T) {
	entities := []models.Entity{
		{Name: "schema_migrations", Columns: []models.Column{{Name: "version"}}},
		{Name: "users", Columns: []models.Column{{Name: "id", IsPrimaryKey: true}}},
	}

	cfg := GenerateFromEntities(entities)

	if len(cfg.Ignore) != 1 || cfg.Ignore[0] != "schema_migrations" {
		t.Errorf("Ignore = %v, want [schema_migrations]", cfg.Ignore)
	}
	if _, ok := cfg.Tables["schema_migrations"]; ok {
		t.Error("expected schema_migrations to be excluded from Tables entirely")
	}
	if cfg.Version != "1" {
		t.Errorf("Version = %q, want \"1\"", cfg.Version)
	}
}

func TestGenerateFromEntities_NullableColumnGetsDefaultNullPercentage(t *testing.T) {
	entities := []models.Entity{
		{Name: "users", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true},
			{Name: "nickname", Nullable: true, Type: models.DataType{BaseType: "varchar"}},
		}},
	}

	cfg := GenerateFromEntities(entities)

	rule, ok := cfg.Tables["users"].Columns["nickname"]
	if !ok {
		t.Fatal("expected a scaffolded rule for the nullable nickname column")
	}
	if rule.NullPercentage != defaultNullPercentage {
		t.Errorf("nickname.NullPercentage = %v, want %v", rule.NullPercentage, defaultNullPercentage)
	}
}

func TestGenerateFromEntities_BoolColumnGetsTrueFalseDefaults(t *testing.T) {
	entities := []models.Entity{
		{Name: "users", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true},
			{Name: "is_active", Type: models.DataType{BaseType: "bool"}},
		}},
	}

	cfg := GenerateFromEntities(entities)

	rule, ok := cfg.Tables["users"].Columns["is_active"]
	if !ok {
		t.Fatal("expected a scaffolded rule for the bool column")
	}
	if rule.TruePercentage != defaultTruePercentage || rule.FalsePercentage != defaultFalsePercentage {
		t.Errorf("is_active rule = %+v, want True/False = %v/%v", rule, defaultTruePercentage, defaultFalsePercentage)
	}
}

func TestGenerateFromEntities_JSONColumnGetsEmptySpec(t *testing.T) {
	entities := []models.Entity{
		{Name: "products", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true},
			{Name: "attributes", Type: models.DataType{BaseType: "jsonb"}},
		}},
	}

	cfg := GenerateFromEntities(entities)

	rule, ok := cfg.Tables["products"].Columns["attributes"]
	if !ok {
		t.Fatal("expected a scaffolded rule for the jsonb column")
	}
	if string(rule.Spec) != "{}" {
		t.Errorf("attributes.Spec = %s, want {}", rule.Spec)
	}
}

func TestGenerateFromEntities_PlainColumnGetsNoRule(t *testing.T) {
	entities := []models.Entity{
		{Name: "users", Columns: []models.Column{
			{Name: "id", IsPrimaryKey: true},
			{Name: "username", Type: models.DataType{BaseType: "varchar"}}, // not nullable, not bool/json
		}},
	}

	cfg := GenerateFromEntities(entities)

	if _, ok := cfg.Tables["users"].Columns["username"]; ok {
		t.Error("expected no scaffolded rule for a plain non-nullable, non-special-type column")
	}
}
