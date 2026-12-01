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

// listedPackage is the part of one object of `go list -deps -json` the file set reads: the package's directory, its
// source files, and the module it belongs to. Its keys are matched without regard to case, as go list writes them.
type listedPackage struct {
	Dir        string        `json:"dir"`
	GoFiles    []string      `json:"goFiles"`
	CgoFiles   []string      `json:"cgoFiles"`
	EmbedFiles []string      `json:"embedFiles"`
	Module     *listedModule `json:"module"`
}

// listedModule is the module of a listed package, which is the main module when Main is set.
type listedModule struct {
	Main bool `json:"main"`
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
	// The module's requirements and checksums sit at the repository's root, beside every build's own files.
	for _, name := range slices.Concat([]string{"go.mod", "go.sum"}, nix) {
		files[filepath.ToSlash(filepath.Clean(name))] = true
	}
	return files, nil
}
