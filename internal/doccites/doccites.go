// Package doccites checks that the Go symbols docs/ cites still exist. A doc cites code by symbol, `package.Func`,
// `package.Type.Method` or `package.Type.Field`, or with a command's path, `cmd/orreryd.startSessions`, and a rename
// that leaves the doc behind makes the cite point at nothing. Check reads the declarations of every Go package under
// the repository's internal and cmd directories and reports each cite whose package is one of them and whose symbol is
// not declared there.
package doccites

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// cite matches a backquoted span that is all one cite: a package, by its name or by a path under cmd or internal, then a
// symbol and an optional member, each a Go identifier.
var cite = regexp.MustCompile("`((?:cmd|internal)/[a-z0-9_/]+|[a-z][a-z0-9]*)" +
	"\\.([A-Za-z_][A-Za-z0-9_]*)(?:\\.([A-Za-z_][A-Za-z0-9_]*))?`")

// history matches the heading of a doc's history, such as contract.md's `## 13. Freeze`, whose paragraphs name what a
// change removed or renamed on purpose, so its cites are history and are not checked.
var history = regexp.MustCompile(`^#{1,3} (?:\d+\. )?Freeze$`)

// fileExtensions are the names after a dot that end a file's name, so `store.go` or `pools.toml` names a file, not a
// symbol of a package.
func fileExtensions() []string {
	return []string{
		"go",
		"md",
		"sql",
		"toml",
		"json",
		"yaml",
		"yml",
		"ts",
		"tsx",
		"js",
		"mjs",
		"sh",
		"kt",
		"kts",
		"proto",
		"nix",
		"txt",
		"css",
		"html",
		"golden",
		"ndjson",
		"lock",
		"gradle",
		"properties",
		"log",
		"db",
		"sock",
		"pid",
		"lck",
		"tmp",
	}
}

// Package is the declarations of one Go package: the names it declares at top level, and the members, methods,
// fields and interface methods, each of its types declares, with the types each type embeds.
type Package struct {
	Names   map[string]bool
	Members map[string]map[string]bool
	Embeds  map[string][]string
}

// Broken is a cite that names no declaration: the doc's path and line, and the cite as written.
type Broken struct {
	File string
	Line int
	Cite string
}

// String writes the broken cite as path:line: cite.
func (b Broken) String() string {
	return fmt.Sprintf("%s:%d: %s", b.File, b.Line, b.Cite)
}

// Load reads the Go packages under root's internal and cmd directories, test files included, since a doc may cite a
// test. Each package is keyed by its name and, for a package under cmd, by its path too, so `cmd/orreryd.x` resolves;
// packages that share a name are read as one.
func Load(root string) (map[string]*Package, error) {
	packages := map[string]*Package{}
	fset := token.NewFileSet()
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() && entry.Name() == "testdata" {
				return filepath.SkipDir
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			return loadFile(fset, root, path, packages)
		})
		if err != nil {
			return nil, fmt.Errorf("read the Go packages under %s: %w", top, err)
		}
	}
	return packages, nil
}

// loadFile parses the Go file at path and records its declarations in packages, under its package's name and, for a
// file under root's cmd directory, its directory's path too.
func loadFile(fset *token.FileSet, root, path string, packages map[string]*Package) error {
	file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	keys := []string{strings.TrimSuffix(file.Name.Name, "_test")}
	if rel, relErr := filepath.Rel(root, filepath.Dir(path)); relErr == nil && strings.HasPrefix(rel, "cmd/") {
		keys = append(keys, filepath.ToSlash(rel))
	}
	for _, key := range keys {
		pkg := packages[key]
		if pkg == nil {
			pkg = &Package{
				Names:   map[string]bool{},
				Members: map[string]map[string]bool{},
				Embeds:  map[string][]string{},
			}
			packages[key] = pkg
		}
		pkg.add(file)
	}
	return nil
}

// add records the declarations of file in p.
func (p *Package) add(file *ast.File) {
	for _, decl := range file.Decls {
		switch declared := decl.(type) {
		case *ast.FuncDecl:
			if declared.Recv == nil || len(declared.Recv.List) == 0 {
				p.Names[declared.Name.Name] = true
				continue
			}
			p.member(receiverName(declared.Recv.List[0].Type), declared.Name.Name)
		case *ast.GenDecl:
			p.addGen(declared)
		}
	}
}

// addGen records the names a type, var or const declaration declares, and each type's members and embeds.
func (p *Package) addGen(d *ast.GenDecl) {
	for _, spec := range d.Specs {
		switch declared := spec.(type) {
		case *ast.ValueSpec:
			for _, name := range declared.Names {
				p.Names[name.Name] = true
			}
		case *ast.TypeSpec:
			p.Names[declared.Name.Name] = true
			p.addType(declared.Name.Name, declared.Type)
		}
	}
}

// addType records the fields or interface methods of type name, whose definition is expr, and the types it embeds.
func (p *Package) addType(name string, expr ast.Expr) {
	var fields *ast.FieldList
	switch typed := expr.(type) {
	case *ast.StructType:
		fields = typed.Fields
	case *ast.InterfaceType:
		fields = typed.Methods
	default:
		return
	}
	for _, field := range fields.List {
		if len(field.Names) == 0 {
			p.Embeds[name] = append(p.Embeds[name], receiverName(field.Type))
			continue
		}
		for _, fieldName := range field.Names {
			p.member(name, fieldName.Name)
		}
	}
}

// member records member of type typ.
func (p *Package) member(typ, member string) {
	if p.Members[typ] == nil {
		p.Members[typ] = map[string]bool{}
	}
	p.Members[typ][member] = true
}

// receiverName returns the name of the type expr names, without a pointer, a package or type arguments.
func receiverName(expr ast.Expr) string {
	switch typed := expr.(type) {
	case *ast.StarExpr:
		return receiverName(typed.X)
	case *ast.Ident:
		return typed.Name
	case *ast.SelectorExpr:
		return typed.Sel.Name
	case *ast.IndexExpr:
		return receiverName(typed.X)
	case *ast.IndexListExpr:
		return receiverName(typed.X)
	}
	return ""
}

// has reports whether type typ of p has member, its own or a type's it embeds, at any depth.
func (p *Package) has(typ, member string, seen map[string]bool) bool {
	if p.Members[typ][member] {
		return true
	}
	if seen[typ] {
		return false
	}
	seen[typ] = true
	return slices.ContainsFunc(p.Embeds[typ], func(embedded string) bool { return p.has(embedded, member, seen) })
}

// resolves reports whether the cite of name and member, member empty for none, names a declaration of p: a top-level
// name, or a member of one of its types when the cite names no receiver.
func (p *Package) resolves(name, member string) bool {
	if member == "" {
		return p.Names[name] || p.isMethod(name)
	}
	return p.has(name, member, map[string]bool{})
}

// isMethod reports whether name is a member of some type of p, as a cite that names a method without its receiver,
// such as `store.ParkEpic` for the Store's, reads it.
func (p *Package) isMethod(name string) bool {
	for _, members := range p.Members {
		if members[name] {
			return true
		}
	}
	return false
}

// Check reports each cite in the markdown files under docs, read through root, whose package Load read and whose
// symbol that package does not declare, in file and line order. A file's history section, from its Freeze heading on,
// is not checked.
func Check(root, docs string, packages map[string]*Package) ([]Broken, error) {
	var broken []Broken
	err := filepath.WalkDir(filepath.Join(root, docs), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return fmt.Errorf("place %s under %s: %w", path, root, relErr)
		}
		data, readErr := fs.ReadFile(os.DirFS(root), filepath.ToSlash(rel))
		if readErr != nil {
			return fmt.Errorf("read %s: %w", path, readErr)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if history.MatchString(line) {
				break
			}
			broken = append(broken, checkLine(filepath.ToSlash(rel), i+1, line, packages)...)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the docs under %s: %w", docs, err)
	}
	return broken, nil
}

// checkLine returns the broken cites of line, line number n of file.
func checkLine(file string, n int, line string, packages map[string]*Package) []Broken {
	var broken []Broken
	for _, match := range cite.FindAllStringSubmatch(line, -1) {
		pkgName, name, member := match[1], match[2], match[3]
		pkg := packages[pkgName]
		if pkg == nil || member == "" && slices.Contains(fileExtensions(), name) {
			continue
		}
		if !pkg.resolves(name, member) {
			broken = append(broken, Broken{File: file, Line: n, Cite: strings.Trim(match[0], "`")})
		}
	}
	return broken
}
