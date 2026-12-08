package store

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// schemaLines returns the schema of db, one line for each table, index, view and trigger in name order: its kind, name,
// table and the SQL that made it, with its spacing normalized, and for a table each of its columns with their type, NOT
// NULL flag, default and key position. goose's version table and SQLite's own tables are left out. It reads the schema
// in two queries, whatever the number of tables, since each query costs the walk of the migrations its time.
func schemaLines(t *testing.T, db *sql.DB) []string {
	t.Helper()
	ctx := context.Background()
	objects, err := db.QueryContext(ctx, `SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master
		WHERE name NOT LIKE 'sqlite_%' AND name != 'goose_db_version' ORDER BY type, name`)
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var lines []string
	for objects.Next() {
		var kind, name, table, text string
		if err = objects.Scan(&kind, &name, &table, &text); err != nil {
			t.Fatalf("scan schema: %v", err)
		}
		lines = append(lines, kind+" "+name+" on "+table+": "+normalizedSQL(text))
	}
	if err = rowsDone(objects); err != nil {
		t.Fatalf("read schema: %v", err)
	}
	return append(lines, columnLines(t, db)...)
}

// normalizedSQL returns text with its runs of white space made one space, and a space on each side of each parenthesis
// and comma, so SQL that differs only in its spacing reads the same.
func normalizedSQL(text string) string {
	spaced := strings.NewReplacer("(", " ( ", ")", " ) ", ",", " , ").Replace(text)
	return strings.Join(strings.Fields(spaced), " ")
}

// rowsDone closes rows and returns the error that ended them, or the error of the close.
func rowsDone(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

// columnLines returns one line for each column of each table schemaLines lists, sorted, so a table's columns follow
// one another in name order.
func columnLines(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(),
		`SELECT m.name, p.name, p.type, p."notnull", COALESCE(p.dflt_value, ''), p.pk
		FROM sqlite_master AS m JOIN pragma_table_info(m.name) AS p
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' AND m.name != 'goose_db_version'`)
	if err != nil {
		t.Fatalf("read columns: %v", err)
	}
	var lines []string
	for rows.Next() {
		var table, name, typ, dflt string
		var notNull, pk int
		if err = rows.Scan(&table, &name, &typ, &notNull, &dflt, &pk); err != nil {
			t.Fatalf("scan columns: %v", err)
		}
		lines = append(lines, fmt.Sprintf("column %s.%s %s notnull=%d default=%q pk=%d", table, name, typ, notNull,
			dflt, pk))
	}
	if err = rowsDone(rows); err != nil {
		t.Fatalf("read columns: %v", err)
	}
	slices.Sort(lines)
	return lines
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
