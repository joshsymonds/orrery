package node

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"slices"
	"strings"
	"testing"
)

// TestFleetIsProtobufNodeLayerGone parses the package's non-test Go files and shows that none declares the node layer's types
// Request, Response, Op, Code, FileOp or FileErrno, and that Agent.Answer takes and returns the fleetv1 messages a Work and a
// Result are. The host work is the fleetv1 messages, so the node layer that carried it as JSON-shaped types is gone.
func TestFleetIsProtobufNodeLayerGone(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	gone := map[string]bool{
		"Request":   true,
		"Response":  true,
		"Op":        true,
		"Code":      true,
		"FileOp":    true,
		"FileErrno": true,
	}
	fset := token.NewFileSet()
	var answer *ast.FuncDecl
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					if typeSpec, ok := spec.(*ast.TypeSpec); ok && gone[typeSpec.Name.Name] {
						t.Errorf(
							"%s declares type %s, which the fleet protocol no longer has in internal/node",
							name,
							typeSpec.Name.Name,
						)
					}
				}
			case *ast.FuncDecl:
				if decl.Recv != nil && decl.Name.Name == "Answer" &&
					types.ExprString(decl.Recv.List[0].Type) == "*Agent" {
					answer = decl
				}
			}
		}
	}
	if answer == nil {
		t.Fatal("internal/node declares no (*Agent).Answer")
	}
	params := signatureTypes(answer.Type.Params)
	if !slices.Equal(params, []string{"context.Context", "*fleetv1.Work"}) {
		t.Errorf("Agent.Answer takes %v, want a context and the fleetv1 Work", params)
	}
	if results := signatureTypes(answer.Type.Results); !slices.Equal(results, []string{"*fleetv1.Result"}) {
		t.Errorf("Agent.Answer returns %v, want the fleetv1 Result", results)
	}
}

// signatureTypes returns the type of each parameter or result in fields, with a field that names several of one type
// repeated for each name.
func signatureTypes(fields *ast.FieldList) []string {
	var out []string
	for _, field := range fields.List {
		typ := types.ExprString(field.Type)
		for range max(1, len(field.Names)) {
			out = append(out, typ)
		}
	}
	return out
}
