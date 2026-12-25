package workspace

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path"
	"slices"
	"strings"
)

// typeIndex resolves repository imports from retained blobs only. Planning
// never installs dependencies, evaluates build files or runs project code.
type typeIndex struct {
	fs         *token.FileSet
	packages   map[string][]*ast.File
	checked    map[string]*types.Package
	uses       map[*ast.Ident]types.Object
	incomplete bool
}

func (x *reviewIndex) goReferences(files snapshot) []reference {
	needed := false
	for name, d := range files {
		if strings.HasSuffix(name, ".go") && len(d.changed) > 0 {
			needed = true
			break
		}
	}
	if !needed {
		return nil
	}
	t := &typeIndex{
		fs:       token.NewFileSet(),
		packages: map[string][]*ast.File{},
		checked:  map[string]*types.Package{},
		uses:     map[*ast.Ident]types.Object{},
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if strings.HasSuffix(name, ".go") {
			t.parse(files, name)
		}
	}
	if len(t.packages) == 0 {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(t.packages)) {
		if _, err := t.Import(name); err != nil {
			t.incomplete = true
		}
	}
	if t.incomplete {
		x.gap("partial Go types, check external dependencies, build variants and unresolved references")
	}
	return t.references(files)
}

func (t *typeIndex) references(files snapshot) []reference {
	var refs []reference
	for id, obj := range t.uses {
		if !obj.Pos().IsValid() {
			continue
		}
		if _, ok := obj.(*types.PkgName); ok {
			continue
		}
		from, to := t.fs.PositionFor(id.Pos(), false), t.fs.PositionFor(obj.Pos(), false)
		if files[from.Filename] == nil || files[to.Filename] == nil {
			continue
		}
		refs = append(refs, reference{files[from.Filename], files[to.Filename], from.Offset, to.Offset, id.Name})
	}
	return refs
}

func modulePath(files snapshot, dir string) string {
	for root := dir; ; root = path.Dir(root) {
		if mod := files[path.Join(root, "go.mod")]; mod != nil {
			for line := range strings.SplitSeq(mod.body, "\n") {
				words := strings.Fields(line)
				if len(words) >= 2 && words[0] == "module" {
					return path.Join(strings.Trim(words[1], "\""), strings.TrimPrefix(dir, root))
				}
			}
		}
		if root == "." || root == "/" {
			return dir
		}
	}
}

func (t *typeIndex) parse(files snapshot, name string) {
	d := files[name]
	file, err := parser.ParseFile(t.fs, name, d.body, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		t.incomplete = true
		return
	}
	pkg := modulePath(files, path.Dir(name))
	if strings.HasSuffix(file.Name.Name, "_test") {
		pkg += "_test"
	}
	t.packages[pkg] = append(t.packages[pkg], file)
	for _, decl := range file.Decls {
		p := decl.Pos()
		switch a := decl.(type) {
		case *ast.FuncDecl:
			if a.Doc != nil {
				p = a.Doc.Pos()
			}
		case *ast.GenDecl:
			if a.Doc != nil {
				p = a.Doc.Pos()
			}
		}
		d.declarations = append(
			d.declarations,
			interval{t.fs.PositionFor(p, false).Offset, t.fs.PositionFor(decl.End(), false).Offset},
		)
	}
}

// Import implements types.Importer. Never guess a destination for an
// unresolved selector, including when two packages export identical names.
func (t *typeIndex) Import(name string) (*types.Package, error) {
	if pkg, ok := t.checked[name]; ok {
		if pkg == nil {
			return nil, fmt.Errorf("unavailable import %q", name)
		}
		return pkg, nil
	}
	t.checked[name] = nil
	files := t.packages[name]
	if len(files) == 0 {
		return nil, fmt.Errorf("external import %q", name)
	}
	cfg := types.Config{Importer: t, Error: func(error) { t.incomplete = true }}
	info := &types.Info{Uses: t.uses}
	pkg, err := cfg.Check(name, t.fs, files, info)
	if err != nil {
		t.incomplete = true
	}
	if pkg == nil {
		return nil, fmt.Errorf("check package %s: %w", name, err)
	}
	t.checked[name] = pkg
	return pkg, nil
}
