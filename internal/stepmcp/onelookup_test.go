package stepmcp

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// callByNameFunctions are the functions that each ran one family's tool by name. Table.Call replaced them, so no Go
// source of orrery's may declare one again.
var callByNameFunctions = []string{"CallStepTool", "CallEpicTool", "CallContractTool"}

// TestToolEntryOneLookup checks that a tool is run through one lookup: the Go sources of internal/stepmcp and
// cmd/orrery declare no function named CallStepTool, CallEpicTool or CallContractTool, so each caller calls the tool
// through Table.Call.
func TestToolEntryOneLookup(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	for _, dir := range []string{".", filepath.Join("..", "..", "cmd", "orrery")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read the Go sources of %s: %v", dir, err)
		}
		parsed := 0
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			file, err := parser.ParseFile(fset, filepath.Join(dir, entry.Name()), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parse %s: %v", filepath.Join(dir, entry.Name()), err)
			}
			parsed++
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if ok && slices.Contains(callByNameFunctions, fn.Name.Name) {
					t.Errorf("%s declares %s, want each tool run through Table.Call",
						fset.Position(fn.Pos()), fn.Name.Name)
				}
			}
		}
		if parsed == 0 {
			t.Fatalf("no Go source under %s", dir)
		}
	}
}
