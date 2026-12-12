// Package rolestest writes role files for tests, so a test's roles are read from the file a role file test would read.
package rolestest

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/joshsymonds/orrery/internal/roles"
)

// Write writes the role file of configHome, <configHome>/orrery/role-definitions.toml, with one table per role in rs,
// keyed by the role's name, and returns its path. Each table holds the role's harness, always, and its model, effort
// and prompt only when set. Its tools table holds allow and deny only when Allow or Deny is non-nil, so a non-nil empty
// Allow writes allow = []. Description is not written: the role file never holds it. Write fails the test when a role
// has no name, when two roles share a name, or when the file cannot be written.
func Write(tb testing.TB, configHome string, rs ...roles.Role) string {
	tb.Helper()
	file := make(map[string]any, len(rs))
	for _, role := range rs {
		if role.Name == "" {
			tb.Fatal("rolestest.Write: a role has no name")
		}
		if _, dup := file[role.Name]; dup {
			tb.Fatalf("rolestest.Write: role %q is written twice", role.Name)
		}
		file[role.Name] = roleTable(role)
	}
	var text bytes.Buffer
	if err := toml.NewEncoder(&text).Encode(file); err != nil {
		tb.Fatalf("rolestest.Write: encode role file: %v", err)
	}
	dir := filepath.Join(configHome, "orrery")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		tb.Fatalf("rolestest.Write: create %s: %v", dir, err)
	}
	path := filepath.Join(dir, "role-definitions.toml")
	if err := os.WriteFile(path, text.Bytes(), 0o600); err != nil {
		tb.Fatalf("rolestest.Write: write %s: %v", path, err)
	}
	return path
}

// roleTable returns the table role is written as: its harness, its model, effort and prompt when set, and its tools
// table when Allow or Deny is non-nil.
func roleTable(role roles.Role) map[string]any {
	table := map[string]any{"harness": role.Harness}
	setIfSet(table, "model", role.Model)
	setIfSet(table, "effort", role.Effort)
	setIfSet(table, "prompt", role.Prompt)
	setIfSet(table, "writer_guide", role.WriterGuide)
	tools := make(map[string]any, 2)
	if role.Allow != nil {
		tools["allow"] = role.Allow
	}
	if role.Deny != nil {
		tools["deny"] = role.Deny
	}
	if len(tools) > 0 {
		table["tools"] = tools
	}
	return table
}

// setIfSet sets key in table to value when value is not empty.
func setIfSet(table map[string]any, key, value string) {
	if value != "" {
		table[key] = value
	}
}
