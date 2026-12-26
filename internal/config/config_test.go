package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTempConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "deed.json")
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("failed to write temp config: %v", err)
	}
	return path
}

func TestLoadFromFile_ValidFlatConfig(t *testing.T) {
	path := writeTempConfig(t, `{
		"version": "1",
		"ignore": ["schema_migrations"],
		"tables": {
			"users": {
				"count": 200,
				"columns": {
					"email": {"pattern": "^[a-z]+@example.com$"},
					"status": {"weights": {"ACTIVE": 80, "INACTIVE": 20}}
				}
			}
		}
	}`)

	c := New()
	if err := c.LoadFromFile(path); err != nil {
		t.Fatalf("LoadFromFile returned an error for a valid config: %v", err)
	}

	if c.Rules.Version != "1" {
		t.Errorf("Version = %q, want \"1\"", c.Rules.Version)
	}
	if len(c.Rules.Ignore) != 1 || c.Rules.Ignore[0] != "schema_migrations" {
		t.Errorf("Ignore = %v, want [schema_migrations]", c.Rules.Ignore)
	}

	usersRule, ok := c.Rules.Tables["users"]
	if !ok {
		t.Fatal("expected a users table rule")
	}
	if usersRule.Count != 200 {
		t.Errorf("users.count = %d, want 200", usersRule.Count)
	}
	if usersRule.Columns["email"].Pattern != "^[a-z]+@example.com$" {
		t.Errorf("users.email.pattern = %q, want the configured regex", usersRule.Columns["email"].Pattern)
	}
	if got := usersRule.Columns["status"].Weights["ACTIVE"]; got != 80 {
		t.Errorf("users.status.weights[ACTIVE] = %v, want 80", got)
	}
}

func TestLoadFromFile_MissingFile(t *testing.T) {
	c := New()
	err := c.LoadFromFile(filepath.Join(t.TempDir(), "does-not-exist.json"))
	if err == nil {
		t.Fatal("expected an error loading a nonexistent file, got nil")
	}
}

func TestLoadFromFile_InvalidJSON(t *testing.T) {
	path := writeTempConfig(t, `{ not valid json`)

	c := New()
	if err := c.LoadFromFile(path); err == nil {
		t.Fatal("expected an error loading malformed JSON, got nil")
	}
}

// TestLoadFromFile_RejectsLegacyNestedShape guards against a real regression:
// deed's config schema used to be nested ({"database": {...}, "rules": {...}}),
// and LoadFromFile previously accepted it silently (unknown fields were just
// dropped), producing an empty, silently-wrong config. DisallowUnknownFields
// turns that into a loud parse error instead.
func TestLoadFromFile_RejectsLegacyNestedShape(t *testing.T) {
	path := writeTempConfig(t, `{
		"version": "1",
		"database": {"name": "postgres"},
		"rules": {"ignore_tables": []}
	}`)

	c := New()
	if err := c.LoadFromFile(path); err == nil {
		t.Fatal("expected the legacy nested config shape to be rejected, got nil error")
	}
}

func TestLoadFromFile_RejectsUnknownColumnRuleField(t *testing.T) {
	path := writeTempConfig(t, `{
		"version": "1",
		"tables": {
			"users": {"columns": {"email": {"type": "regex", "pattern": "x"}}}
		}
	}`)

	c := New()
	if err := c.LoadFromFile(path); err == nil {
		t.Fatal("expected an unknown column-rule field (\"type\") to be rejected, got nil error")
	}
}

func TestConfig_TableRule(t *testing.T) {
	c := &Config{Rules: FileConfig{
		Tables: map[string]TableRule{
			"users": {Count: 50},
		},
	}}

	t.Run("empty table name returns nil", func(t *testing.T) {
		if got := c.TableRule(""); got != nil {
			t.Errorf("TableRule(\"\") = %+v, want nil", got)
		}
	})

	t.Run("known table returns its rule", func(t *testing.T) {
		got := c.TableRule("users")
		if got == nil || got.Count != 50 {
			t.Errorf("TableRule(users) = %+v, want Count=50", got)
		}
	})

	t.Run("unknown table returns a zero-value rule, not nil", func(t *testing.T) {
		got := c.TableRule("ghost_table")
		if got == nil {
			t.Fatal("TableRule(ghost_table) = nil, want a zero-value *TableRule")
		}
		if got.Count != 0 {
			t.Errorf("TableRule(ghost_table).Count = %d, want 0", got.Count)
		}
	})
}
