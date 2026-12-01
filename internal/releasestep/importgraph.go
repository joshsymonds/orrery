package releasestep

import (
	"errors"
	"fmt"
	"go/build"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// packageFileSet returns the files a build of pkg reads at repo, as repository-relative slash paths. pkg is a path
// relative to repo ("./cmd/orrery") or an import path of the repository's main module. The files are those of pkg and
// of each main-module package it imports, transitively, with the files its embed patterns match. They are read
// in-process with go/build from the packages' directories, so no go command runs. The module's go.mod and go.sum and
// every file in nix are added too, as a package's nix build reads them. A package of another module, or of the standard
// library, contributes none of its own.
func packageFileSet(repo, pkg string, nix []string) (map[string]bool, error) {
	modulePath, err := modulePathOf(repo)
	if err != nil {
		return nil, err
	}
	dir, err := packageDir(repo, modulePath, pkg)
	if err != nil {
		return nil, err
	}
	graph := &importGraph{
		repo:       repo,
		modulePath: modulePath,
		ctxt:       buildContext(),
		visited:    map[string]bool{},
		files:      map[string]bool{},
	}
	if readErr := graph.read(dir, pkg); readErr != nil {
		return nil, readErr
	}
	// The module's requirements and checksums sit at the repository's root, beside every build's own files.
	for _, name := range slices.Concat([]string{goModFile, "go.sum"}, nix) {
		graph.files[filepath.ToSlash(filepath.Clean(name))] = true
	}
	return graph.files, nil
}

// goModFile is the name of the module file at a repository's root.
const goModFile = "go.mod"

// moduleDirectiveFields is the number of fields of a go.mod module directive: the keyword and its path.
const moduleDirectiveFields = 2

// buildContext returns the build context packages are read with: go/build's default for this machine, with cgo enabled,
// so that a file importing "C" is a cgo file of its package, as it is in a build on a machine with a C toolchain.
func buildContext() *build.Context {
	ctxt := build.Default
	ctxt.CgoEnabled = true
	return &ctxt
}

// importGraph reads the main module's packages from the repository's directories into files, the repository-relative
// slash paths of the files a build reads. visited holds the directories already read, so each package is read once.
type importGraph struct {
	repo       string
	modulePath string
	ctxt       *build.Context
	visited    map[string]bool
	files      map[string]bool
}

// read adds the files of the package in dir, which pkg names, and then those of each main-module package it imports.
// The package's Go and cgo files and the files its embed patterns match are its files. Its test files are none:
// go/build lists a package's test files and test imports apart from the rest, and read does not follow them.
func (g *importGraph) read(dir, pkg string) error {
	if g.visited[dir] {
		return nil
	}
	g.visited[dir] = true
	bp, err := g.ctxt.ImportDir(dir, 0)
	if err != nil {
		return fmt.Errorf("read package %s: %w", pkg, err)
	}
	paths := make([]string, 0, len(bp.GoFiles)+len(bp.CgoFiles))
	for _, name := range slices.Concat(bp.GoFiles, bp.CgoFiles) {
		paths = append(paths, filepath.Join(dir, name))
	}
	for _, pattern := range bp.EmbedPatterns {
		matched, embedErr := embedFiles(dir, pattern)
		if embedErr != nil {
			return fmt.Errorf("read package %s: %w", pkg, embedErr)
		}
		paths = append(paths, matched...)
	}
	for _, path := range paths {
		rel, relErr := filepath.Rel(g.repo, path)
		if relErr != nil {
			return fmt.Errorf("read package %s: %w", pkg, relErr)
		}
		g.files[filepath.ToSlash(rel)] = true
	}
	for _, imp := range bp.Imports {
		sub, ok := moduleSubpath(g.modulePath, imp)
		if !ok {
			continue
		}
		depDir, dirErr := repoDir(g.repo, sub)
		if dirErr != nil {
			return fmt.Errorf("read package %s: %w", pkg, dirErr)
		}
		if readErr := g.read(depDir, imp); readErr != nil {
			return readErr
		}
	}
	return nil
}

// modulePathOf returns the path of the main module, from the module directive of the go.mod at repo. The path may be
// quoted or not.
func modulePathOf(repo string) (string, error) {
	data, err := fs.ReadFile(os.DirFS(repo), goModFile)
	if err != nil {
		return "", fmt.Errorf("read go.mod: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "module" {
			continue
		}
		if len(fields) != moduleDirectiveFields {
			return "", errors.New("go.mod: the module directive names no single path")
		}
		path := fields[1]
		if strings.HasPrefix(path, `"`) || strings.HasPrefix(path, "`") {
			unquoted, unquoteErr := strconv.Unquote(path)
			if unquoteErr != nil {
				return "", fmt.Errorf("go.mod: module path %s: %w", path, unquoteErr)
			}
			path = unquoted
		}
		return path, nil
	}
	return "", errors.New("go.mod: no module directive")
}

// packageDir returns the directory of the main module's package pkg. pkg is a path relative to repo, which is "." or
// starts with "./", or an import path that is the module's path or lies under it. Any other form, such as a pattern, is
// an error that names pkg.
func packageDir(repo, modulePath, pkg string) (string, error) {
	if strings.Contains(pkg, "...") {
		return "", fmt.Errorf("%s is a pattern, not one package", pkg)
	}
	if pkg == "." || strings.HasPrefix(pkg, "./") {
		return repoDir(repo, pkg)
	}
	sub, ok := moduleSubpath(modulePath, pkg)
	if !ok {
		return "", fmt.Errorf("%s is neither a path of the form ./dir nor a package of module %s", pkg, modulePath)
	}
	return repoDir(repo, sub)
}

// moduleSubpath returns the path, relative to the repository, of the main module's package with import path path, and
// whether path is the module's path or lies under it.
func moduleSubpath(modulePath, path string) (string, bool) {
	if path == modulePath {
		return ".", true
	}
	return strings.CutPrefix(path, modulePath+"/")
}

// repoDir returns the directory rel, a slash path relative to repo, names under repo. It is an error when rel leaves
// the repository.
func repoDir(repo, rel string) (string, error) {
	dir := filepath.Join(repo, filepath.FromSlash(rel))
	back, err := filepath.Rel(repo, dir)
	if err != nil {
		return "", fmt.Errorf("%s: %w", rel, err)
	}
	if back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s leaves the repository", rel)
	}
	return dir, nil
}

// embedFiles returns the files of dir that an embed pattern matches, resolved as cmd/go resolves them. The pattern is
// relative to dir and may begin with all:. A matched file is one file, and a matched directory contributes its regular
// files recursively, skipping names that begin with '.' or '_' unless the pattern begins with all:, and any
// subdirectory that holds its own go.mod. A pattern that matches nothing contributes no files.
func embedFiles(dir, pattern string) ([]string, error) {
	glob, all := strings.CutPrefix(pattern, "all:")
	if glob == "." || !fs.ValidPath(glob) {
		return nil, fmt.Errorf("embed pattern %s: invalid pattern syntax", pattern)
	}
	matches, err := fs.Glob(os.DirFS(dir), glob)
	if err != nil {
		return nil, fmt.Errorf("embed pattern %s: %w", pattern, err)
	}
	files := make([]string, 0, len(matches))
	for _, match := range matches {
		found, matchErr := embedMatch(dir, match, all)
		if matchErr != nil {
			return nil, fmt.Errorf("embed pattern %s: %w", pattern, matchErr)
		}
		files = append(files, found...)
	}
	return files, nil
}

// embedMatch returns the files one match of an embed pattern contributes, the match itself when it is a regular file,
// or the files under it when it is a directory, as walkEmbedDir gives them.
func embedMatch(dir, match string, all bool) ([]string, error) {
	root := filepath.Join(dir, filepath.FromSlash(match))
	info, err := os.Lstat(root)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", match, err)
	}
	switch {
	case info.Mode().IsRegular():
		return []string{root}, nil
	case info.IsDir():
		return walkEmbedDir(root, all)
	default:
		return nil, fmt.Errorf("%s is neither a regular file nor a directory", match)
	}
}

// walkEmbedDir returns the regular files under root, a directory an embed pattern matches. The walk leaves out the
// entries embedEntrySkipped names.
func walkEmbedDir(root string, all bool) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path != root && embedEntrySkipped(path, entry, all) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", root, err)
	}
	return files, nil
}

// embedEntrySkipped reports whether the walk of a matched directory leaves out the entry at path: a name that begins
// with '.' or '_' unless all is set, or a subdirectory that holds its own go.mod.
func embedEntrySkipped(path string, entry fs.DirEntry, all bool) bool {
	name := entry.Name()
	if !all && (name[0] == '.' || name[0] == '_') {
		return true
	}
	if !entry.IsDir() {
		return false
	}
	_, err := os.Stat(filepath.Join(path, goModFile))
	return err == nil
}
