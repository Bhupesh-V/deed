package config

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzLoadFromFile feeds arbitrary file content through LoadFromFile. A
// deed.json is user-edited, untrusted input — malformed or adversarial
// content should come back as an error, never a panic that crashes deed
// before it even connects to a database.
func FuzzLoadFromFile(f *testing.F) {
	seeds := []string{
		`{"version":"1","tables":{"users":{"count":10}}}`,
		`{"version":"1","ignore":["schema_migrations"],"tables":{}}`,
		`{"version":"1","tables":{"users":{"columns":{"email":{"pattern":"^a$"}}}}}`,
		`{"version":"1","tables":{"users":{"columns":{"status":{"weights":{"A":1}}}}}}`,
		`{}`,
		``,
		`not json`,
		`{"version":"1","database":{"name":"postgres"}}`, // legacy nested shape
		`{"tables":`,
		`null`,
		`[]`,
		`{"version":1}`, // version as a number, not a string
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, data string) {
		path := filepath.Join(t.TempDir(), "deed.json")
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatalf("failed to write fuzz input to a temp file: %v", err)
		}

		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("LoadFromFile panicked on input %q: %v", data, r)
			}
		}()

		c := New()
		_ = c.LoadFromFile(path)
	})
}
