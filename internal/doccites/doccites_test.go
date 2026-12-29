package doccites

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// writeTree writes files, by path relative to root, under root.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for path, text := range files {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("make %s: %v", filepath.Dir(full), err)
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
}

func TestCheckReportsCitesThatNameNoDeclaration(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"internal/store/store.go": `package store

type Store struct{ inner }
type inner struct{ Path string }
type Host interface{ Git() }
func (s *Store) SaveRow() {}
func (inner) Close() {}
func CapTurnText() {}
const Limit = 1
`,
		"internal/store/store_test.go": "package store\n\nfunc TestStore() {}\n",
		"cmd/vadad/main.go":            "package main\n\nfunc startSessions() {}\n",
		"docs/spec.md": "Cites `store.Store.SaveRow`, `store.SaveRow`, `store.Store.Close`, `store.Store.Path`, " +
			"`store.Host.Git`, `store.CapTurnText`, `store.Limit` and `store.TestStore`. " +
			"The `vadad` command starts sessions in `cmd/vadad.startSessions`.\n" +
			"Names files `store.go` and `hosts.toml`, an unknown package `other.Thing`, and a span `store.X == y`.\n" +
			"Broken: `store.capTurnText`, `store.Store.Gone` and `cmd/vadad.startNodeChecks`.\n" +
			"## 13. Freeze\n\n" +
			"History names `store.ParkNodeMetAtBase`, which is gone.\n",
	})
	packages, err := Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got, err := Check(root, "docs", packages)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	want := []Broken{
		{File: "docs/spec.md", Line: 3, Cite: "store.capTurnText"},
		{File: "docs/spec.md", Line: 3, Cite: "store.Store.Gone"},
		{File: "docs/spec.md", Line: 3, Cite: "cmd/vadad.startNodeChecks"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Check = %+v, want %+v", got, want)
	}
}

func TestTheRepositorysDocsCiteOnlyDeclaredSymbols(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	packages, err := Load(root)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	broken, err := Check(root, "docs", packages)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	for _, cite := range broken {
		t.Errorf("%s names a symbol no package declares", cite)
	}
}
