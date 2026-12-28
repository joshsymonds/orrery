package node

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// FoldersUnder returns the folders that rootFolders lists under each of roots, sorted by path. It is the listing of an
// agent's folders op, and the listing that a host reports to the controller.
func FoldersUnder(roots []string) []string {
	listings := make([][]string, 0, len(roots))
	for _, root := range roots {
		listings = append(listings, rootFolders(root))
	}
	folders := slices.Concat(listings...)
	slices.Sort(folders)
	return folders
}

// rootFolders returns the directories of root at levels 1 and 2 below root, sorted by path. A name beginning with "." is
// left out with everything under it, as is a symlink and any directory os.ReadDir cannot read.
func rootFolders(root string) []string {
	level1 := childFolders(root)
	folders := slices.Clone(level1)
	for _, dir := range level1 {
		folders = append(folders, childFolders(dir)...)
	}
	slices.Sort(folders)
	return folders
}

// childFolders returns the visible, readable directories directly inside parent, in the order os.ReadDir gives them. A
// parent that os.ReadDir cannot read contributes none.
func childFolders(parent string) []string {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil
	}
	var children []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		child := filepath.Join(parent, entry.Name())
		if _, readErr := os.ReadDir(child); readErr != nil {
			continue
		}
		children = append(children, child)
	}
	return children
}

// CheckFolder returns the resolved path of dir, when dir is an absolute path to an existing directory that is one of
// roots or lies under one of them. A dir that no root admits is refused with the reason the first root gives, and with
// an error that names no root when roots is empty.
func CheckFolder(roots []string, dir string) (string, error) {
	var refusal error
	for _, root := range roots {
		resolved, err := checkFolder(root, dir)
		if err == nil {
			return resolved, nil
		}
		if refusal == nil {
			refusal = err
		}
	}
	if refusal == nil {
		return "", fmt.Errorf("node: folder %s is under no root", dir)
	}
	return "", refusal
}

// checkFolder returns the resolved path of dir, when dir is an absolute path to an existing directory that is root or lies
// under it. Both are resolved with their symlinks followed, so a symlink that leads out of root is refused. Any other dir is
// refused with the reason it fails.
func checkFolder(root, dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("node: folder %s is not an absolute path", dir)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("node: resolve the agent's root %s: %w", root, err)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("node: resolve folder %s: %w", dir, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("node: inspect folder %s: %w", dir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("node: folder %s is not a directory", dir)
	}
	if !within(realRoot, resolved) {
		return "", fmt.Errorf("node: folder %s is not under the agent's root %s", dir, root)
	}
	return resolved, nil
}

// VisitFolders calls visit for each existing directory admitted by CheckFolder,
// passing its original path, resolved path and first admitting physical root.
// Resolve the roots once for this batch only. A later heartbeat must see changes
// to symlinks as well as directories that have appeared or disappeared.
func VisitFolders(roots, dirs []string, visit func(dir, resolved, boundary string)) {
	if len(dirs) == 0 {
		return
	}
	order := make(map[string]int, len(roots))
	for i, root := range roots {
		if path, err := filepath.EvalSymlinks(root); err == nil {
			if _, found := order[path]; !found {
				order[path] = i
			}
		}
	}
	if len(order) == 0 {
		return
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		boundary := admittingRoot(order, resolved)
		if boundary != "" {
			if info, statErr := os.Stat(resolved); statErr == nil && info.IsDir() {
				visit(dir, resolved, boundary)
			}
		}
	}
}

// Walk ancestors instead of testing every root against every path.
func admittingRoot(order map[string]int, resolved string) string {
	boundary, first := "", -1
	for at := resolved; ; at = filepath.Dir(at) {
		if i, ok := order[at]; ok && (first < 0 || i < first) {
			boundary, first = at, i
		}
		if first == 0 || filepath.Dir(at) == at {
			return boundary
		}
	}
}

// within reports whether path is root or lies under it. Both are absolute paths that are clean, as EvalSymlinks returns them.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
