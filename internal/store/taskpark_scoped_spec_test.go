package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// scopeSpecContract is the contract, read by its path relative to this package, and scopeSpecSource is the file that
// declares the ParkClass constants.
const (
	scopeSpecContract = "../../docs/contract.md"
	scopeSpecSource   = "park.go"
)

// scopeSpecFrom and scopeSpecTo bound the Park classes section of the contract: it runs from the lead-in of Park classes
// to the lead-in of Park chain, which follows it.
const (
	scopeSpecFrom = "**Park classes.**"
	scopeSpecTo   = "**Park chain.**"
)

// scopeSpecIsParkClass reports whether the type expression of a constant declaration is the name ParkClass.
func scopeSpecIsParkClass(typ ast.Expr) bool {
	ident, ok := typ.(*ast.Ident)
	return ok && ident.Name == "ParkClass"
}

// scopeSpecClasses returns the value of every ParkClass constant the file at path declares, in the order it declares them.
func scopeSpecClasses(t *testing.T, path string) []ParkClass {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var classes []ParkClass
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok || !scopeSpecIsParkClass(value.Type) {
				continue
			}
			for _, expr := range value.Values {
				lit, ok := expr.(*ast.BasicLit)
				if !ok {
					t.Fatalf("a ParkClass constant in %s is not a string literal", path)
				}
				class, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("unquote %s in %s: %v", lit.Value, path, err)
				}
				classes = append(classes, ParkClass(class))
			}
		}
	}
	return classes
}

// scopeSpecSection returns the Park classes section of the contract text: from its lead-in up to the lead-in of Park chain.
func scopeSpecSection(t *testing.T, text string) string {
	t.Helper()
	from := strings.Index(text, scopeSpecFrom)
	if from < 0 {
		t.Fatalf("%s has no %s section", scopeSpecContract, scopeSpecFrom)
	}
	to := strings.Index(text[from:], scopeSpecTo)
	if to < 0 {
		t.Fatalf("%s has no %s after %s", scopeSpecContract, scopeSpecTo, scopeSpecFrom)
	}
	return text[from : from+to]
}

// scopeSpecBullet returns the line of section that begins with the class's name in a code span, which is the bullet that
// names the class, or "" when no line does.
func scopeSpecBullet(section string, class ParkClass) string {
	prefix := "- `" + string(class) + "`"
	for _, line := range strings.Split(section, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}

// TestTaskParkScopedSpecNamesEachClassScope reads the Park classes section of docs/contract.md and, for every ParkClass
// constant park.go declares, checks that the section's bullet for the class states the scope ParkClass.HoldsTask gives it:
// a class that holds a task says it holds its task, and every other class says it holds the change. The constants are read
// from park.go, so a class added without its scope in the contract fails here.
func TestTaskParkScopedSpecNamesEachClassScope(t *testing.T) {
	t.Parallel()
	classes := scopeSpecClasses(t, scopeSpecSource)
	if len(classes) == 0 {
		t.Fatalf("%s declares no ParkClass constant", scopeSpecSource)
	}
	raw, err := os.ReadFile(scopeSpecContract)
	if err != nil {
		t.Fatalf("read %s: %v", scopeSpecContract, err)
	}
	section := scopeSpecSection(t, string(raw))
	for _, class := range classes {
		scope := "holds the change"
		if class.HoldsTask() {
			scope = "holds its task"
		}
		want := "- `" + string(class) + "` " + scope
		bullet := scopeSpecBullet(section, class)
		switch {
		case bullet == "":
			t.Errorf("Park classes names no bullet for class %q, want one that begins %q", class, want)
		case !strings.HasPrefix(bullet, want):
			t.Errorf("Park classes gives class %q the wrong scope: want its bullet to begin %q, got %q",
				class, want, bullet)
		}
	}
}
