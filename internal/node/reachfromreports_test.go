package node

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// TestReachFromReportsNodeSourcesHaveNoPingLoop scans the sources of this package for a ping loop and for a Client.Reach.
// The controller reads a host's reachability from the reports the host sends (see fleetctl.Keeper.Reach), so the Client
// neither pings the agent nor reports reachability of its own.
func TestReachFromReportsNodeSourcesHaveNoPingLoop(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read the sources of package node: %v", err)
	}
	fset := token.NewFileSet()
	scanned := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		scanned++
		checkNoPings(t, name, file)
	}
	if scanned == 0 {
		t.Fatal("no sources of package node were found to scan")
	}
}

// checkNoPings reports each ping declaration of file, which is named name, and each method Client.Reach that file declares.
func checkNoPings(t *testing.T, name string, file *ast.File) {
	t.Helper()
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if isPingDecl(d.Name.Name) {
				t.Errorf("%s: func %s is a ping of the Client, which reachability no longer comes from",
					name, d.Name.Name)
			}
			if d.Recv != nil && d.Name.Name == "Reach" && receiverIsClient(d.Recv) {
				t.Errorf("%s: method Client.Reach is declared, which reachability no longer comes from", name)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				value, isValue := spec.(*ast.ValueSpec)
				if !isValue {
					continue
				}
				for _, ident := range value.Names {
					if isPingDecl(ident.Name) {
						t.Errorf("%s: %s is a ping timing of the Client", name, ident.Name)
					}
				}
			}
		}
	}
}

// isPingDecl reports whether name is a declaration that a Client's ping loop was made of, before reachability came from
// the reports a host sends.
func isPingDecl(name string) bool {
	switch name {
	case "pingLoop", "startPings", "ping", "setUnreachable", "pingsPerBound":
		return true
	}
	return false
}

// receiverIsClient reports whether recv is the receiver Client or *Client.
func receiverIsClient(recv *ast.FieldList) bool {
	for _, field := range recv.List {
		expr := field.Type
		if star, isPointer := expr.(*ast.StarExpr); isPointer {
			expr = star.X
		}
		if ident, isIdent := expr.(*ast.Ident); isIdent && ident.Name == "Client" {
			return true
		}
	}
	return false
}
