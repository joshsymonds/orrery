package releasestep

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
)

// moduleFiles are the files of the main module that every build of its packages reads beside their own: the module's
// requirements and checksums, at the repository's root.
var moduleFiles = []string{"go.mod", "go.sum"}

// listedPackage is the part of one object of `go list -deps -json` the file set reads: the package's directory, its
// source files, and the module it belongs to.
type listedPackage struct {
	Dir        string
	GoFiles    []string
	CgoFiles   []string
	EmbedFiles []string
	Module     *listedModule
}

// listedModule is the module of a listed package, which is the main module when Main is set.
type listedModule struct {
	Main bool
}

// packageFileSet returns the files a build reads, as repository-relative slash paths, from listing: the output of
// `go list -deps -json` run at repo. Each package of the main module contributes its Go, cgo and embedded files, which
// go list gives relative to its directory. The module's go.mod and go.sum and every file in nix are added too, as a
// package's nix build reads them. A package of another module, or of the standard library, contributes none of its own.
func packageFileSet(repo string, listing []byte, nix []string) (map[string]bool, error) {
	files := map[string]bool{}
	decoder := json.NewDecoder(bytes.NewReader(listing))
	for {
		var pkg listedPackage
		if err := decoder.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("read the package listing: %w", err)
		}
		if pkg.Module == nil || !pkg.Module.Main {
			continue
		}
		for _, names := range [][]string{pkg.GoFiles, pkg.CgoFiles, pkg.EmbedFiles} {
			for _, name := range names {
				rel, err := filepath.Rel(repo, filepath.Join(pkg.Dir, name))
				if err != nil {
					return nil, fmt.Errorf("path of %s in %s: %w", name, pkg.Dir, err)
				}
				files[filepath.ToSlash(rel)] = true
			}
		}
	}
	for _, name := range slices.Concat(moduleFiles, nix) {
		files[filepath.ToSlash(filepath.Clean(name))] = true
	}
	return files, nil
}
