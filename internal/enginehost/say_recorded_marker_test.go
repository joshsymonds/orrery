package enginehost

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestSaySucceedsWhenRecordedMarkerIsGone checks that the prompt-failure marker is gone from the tree. The fresh schema does
// not create its table, no Go or SQL file outside the migrations names it, and a migration drops the table in its Up. The
// table's name is built from pieces, so this file does not name it. The test reads the tree from the repository root, two
// directories up from this package.
func TestSaySucceedsWhenRecordedMarkerIsGone(t *testing.T) {
	t.Parallel()
	table := "engine" + "_prompt_" + "failed"
	root := filepath.Join("..", "..")
	migrations := filepath.Join(root, "internal", "store", "migrations")

	schema, err := os.ReadFile(filepath.Join(root, "internal", "store", "schema.sql"))
	if err != nil {
		t.Fatalf("read internal/store/schema.sql: %v", err)
	}
	if strings.Contains(string(schema), table) {
		t.Fatalf("internal/store/schema.sql names %s, want no such table", table)
	}
	t.Logf("internal/store/schema.sql holds no %s", table)

	var named []string
	scanned := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || path == migrations {
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(path); ext != ".go" && ext != ".sql" {
			return nil
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		if strings.Contains(string(text), table) {
			named = append(named, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk the tree from the repository root: %v", err)
	}
	if len(named) > 0 {
		t.Fatalf("files outside internal/store/migrations name %s: %v", table, named)
	}
	t.Logf("no .go or .sql file outside internal/store/migrations names %s (%d files checked)", table, scanned)

	dropped := regexp.MustCompile(`(?i)drop\s+table\s+(if\s+exists\s+)?` + regexp.QuoteMeta(table) + `\b`)
	entries, err := os.ReadDir(migrations)
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	var drops []string
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".sql" {
			continue
		}
		text, err := os.ReadFile(filepath.Join(migrations, entry.Name()))
		if err != nil {
			t.Fatalf("read migration %s: %v", entry.Name(), err)
		}
		_, up, found := strings.Cut(string(text), "-- +goose Up")
		if !found {
			continue
		}
		up, _, _ = strings.Cut(up, "-- +goose Down")
		if dropped.MatchString(up) {
			drops = append(drops, entry.Name())
		}
	}
	if len(drops) == 0 {
		t.Fatalf("no migration under internal/store/migrations drops %s in its Up", table)
	}
	for _, name := range drops {
		t.Logf("migration %s drops %s in its Up", name, table)
	}
}
