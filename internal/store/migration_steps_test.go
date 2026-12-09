package store

import (
	"database/sql"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// rowsDone closes rows and returns the error that ended them, or the error of the close.
func rowsDone(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

// migrationNames returns the file name of each embedded migration without its extension, by version.
func migrationNames(t *testing.T) map[int64]string {
	t.Helper()
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		t.Fatalf("list migrations: %v", err)
	}
	names := map[int64]string{}
	for _, entry := range entries {
		name := strings.TrimSuffix(entry.Name(), ".sql")
		prefix, _, _ := strings.Cut(name, "_")
		version, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			t.Fatalf("migration %s has no version: %v", entry.Name(), err)
		}
		names[version] = name
	}
	return names
}

// newestMigration returns the version of the newest embedded migration, the version Open leaves a store at, so a test
// that opens a store need not name it and does not move with each new migration.
func newestMigration(t *testing.T) int64 {
	t.Helper()
	newest := int64(0)
	for version := range migrationNames(t) {
		newest = max(newest, version)
	}
	return newest
}

// closeDB closes db, failing the test when it cannot.
func closeDB(t *testing.T, db *sql.DB) {
	t.Helper()
	if err := db.Close(); err != nil {
		t.Errorf("close store: %v", err)
	}
}

// lineDiff returns the lines only got holds, marked +, and the lines only want holds, marked -.
func lineDiff(got, want []string) string {
	var out []string
	for _, line := range got {
		if !slices.Contains(want, line) {
			out = append(out, "+ "+line)
		}
	}
	for _, line := range want {
		if !slices.Contains(got, line) {
			out = append(out, "- "+line)
		}
	}
	return strings.Join(out, "\n")
}
