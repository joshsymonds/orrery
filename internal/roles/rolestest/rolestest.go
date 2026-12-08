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
	for _, r := range rs {
		if r.Name == "" {
			tb.Fatal("rolestest.Write: a role has no name")
		}
		if _, dup := file[r.Name]; dup {
			tb.Fatalf("rolestest.Write: role %q is written twice", r.Name)
		}
		table := map[string]any{"harness": r.Harness}
		if r.Model != "" {
			table["model"] = r.Model
		}
		if r.Effort != "" {
			table["effort"] = r.Effort
		}
		if r.Prompt != "" {
			table["prompt"] = r.Prompt
		}
		tools := make(map[string]any, 2)
		if r.Allow != nil {
			tools["allow"] = r.Allow
		}
		if r.Deny != nil {
			tools["deny"] = r.Deny
		}
		if len(tools) > 0 {
			table["tools"] = tools
		}
		file[r.Name] = table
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
