package main

import (
	"bytes"
	"errors"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
)

// Audit ordinary Go tests here, never during discovery. Parse only possible
// references. In particular, source embedded in a replay fixture describes
// readers in a different checkout.
func TestRepositoryFixtureReaders(t *testing.T) {
	t.Parallel()
	pin, _ := reviewedStages(t)
	scans := map[string]string{}
	for _, recipe := range pin.Effective.Recipes {
		if recipe.ID == scanRecipe {
			for _, member := range recipe.Members {
				if pkg, _, ok := scanSelector(member); ok {
					scans[member.ID] = pkg
				}
			}
		}
	}

	root := os.DirFS("../..")
	for _, dir := range []string{"cmd", "internal", "scripts"} {
		err := fs.WalkDir(root, dir, func(name string, entry fs.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(name, "_test.go") || !entry.Type().IsRegular() {
				return err
			}
			src, err := fs.ReadFile(root, name)
			if err != nil || !bytes.Contains(src, []byte("../")) &&
				!bytes.Contains(src, []byte(`".."`)) && !bytes.Contains(src, []byte("`..`")) {
				return err
			}
			pkg := path.Dir(name)
			active, err := build.Default.MatchFile("../../"+pkg, entry.Name())
			if err != nil || !active {
				return err
			}
			set := token.NewFileSet()
			file, err := parser.ParseFile(set, name, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for node := range ast.Preorder(file) {
				literal := fixtureLiteral(node)
				if !strings.HasPrefix(literal, "../") {
					continue
				}
				input := path.Join(pkg, literal)
				info, err := fs.Stat(root, input)
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return err
				}
				if !info.Mode().IsRegular() {
					continue
				}
				if !hasFixtureReader(input, "./"+pkg, scans) {
					t.Errorf("%s: %s does not select ./%s", set.Position(node.Pos()), input, pkg)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func fixtureLiteral(node ast.Node) string {
	switch expr := node.(type) {
	case *ast.BasicLit:
		if expr.Kind == token.STRING {
			value, _ := strconv.Unquote(expr.Value)
			return value
		}
	case *ast.CallExpr:
		sel, ok := expr.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Join" {
			return ""
		}
		parts := make([]string, len(expr.Args))
		for i, arg := range expr.Args {
			parts[i] = fixtureLiteral(arg)
			if parts[i] == "" {
				return ""
			}
		}
		return path.Join(parts...)
	}
	return ""
}

func hasFixtureReader(input, pkg string, scans map[string]string) bool {
	// A Go source with unknown ownership would force all packages and
	// conceal an absent direct reader.
	owners := map[string]bool{path.Dir(input): strings.HasSuffix(input, ".go")}
	scope := classify([]string{input}, owners)
	if scope.all || scope.fixtures[pkg] || scope.seeds[pkg] {
		return true
	}
	for member, reader := range scans {
		if pkg == reader && scope.hits[member] {
			return true
		}
	}
	return false
}
