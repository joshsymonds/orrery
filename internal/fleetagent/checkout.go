package fleetagent

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/node"
)

// Persist directory hints and previously verified self mappings. Never
// restore a mapping from one directory to another without a live check.
type checkoutHints struct {
	PaneRoots   []string `json:"pane_roots,omitempty"`
	Dirs        []string `json:"dirs"`
	Independent []string `json:"independent"`
}

func sessionDirsPath(cfg Config) string {
	return filepath.Join(cfg.StateDir, "fleet", "session-dirs")
}

func loadSessionDirs(cfg Config) checkoutHints {
	if cfg.StateDir == "" {
		return checkoutHints{}
	}
	var hints checkoutHints
	data, err := os.ReadFile(sessionDirsPath(cfg))
	if err == nil {
		err = json.Unmarshal(data, &hints)
	}
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			cfg.Logger.Warn("fleetagent: cannot load session directories", "error", err)
		}
		return checkoutHints{}
	}
	return hints
}

func (r *reporter) rememberSessionDirs(dirs []string, checkouts map[string]string) {
	var independent []string
	for _, dir := range dirs {
		if dir != "" && checkouts[dir] == dir {
			independent = append(independent, dir)
		}
	}
	if !r.dirsUnsaved && slices.Equal(dirs, r.hints.Dirs) && slices.Equal(independent, r.hints.Independent) {
		return
	}
	r.hints.Dirs, r.hints.Independent = dirs, independent
	r.saveHints()
}

// A pane can disappear before the controller returns any session directory
// for its checkout. Save its identity before the controller can use it.
// Revalidate retained roots on each scan, just like session directories.
func (r *reporter) rememberPaneRoots(hb *fleetv1.Heartbeat) bool {
	var roots []string
	for _, dir := range r.hints.PaneRoots {
		if hb.Checkouts[dir] == dir {
			roots = append(roots, dir)
		}
	}
	for _, pane := range hb.Panes {
		for dir := pane.GetPane().GetCwd(); filepath.IsAbs(dir); dir = filepath.Dir(dir) {
			if root := hb.Checkouts[dir]; root != "" {
				if hb.Checkouts[root] == root {
					roots = append(roots, root)
				}
				break
			}
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	slices.Sort(roots)
	roots = slices.Compact(roots)
	if !r.dirsUnsaved && slices.Equal(roots, r.hints.PaneRoots) {
		return true
	}
	r.hints.PaneRoots = roots
	return r.saveHints()
}

func (r *reporter) saveHints() bool {
	if r.cfg.StateDir == "" {
		return true
	}
	data, err := json.Marshal(r.hints)
	if err == nil {
		err = writeDone(sessionDirsPath(r.cfg), data)
	}
	r.dirsUnsaved = err != nil
	if err != nil {
		r.cfg.Logger.Warn("fleetagent: cannot save session directories", "error", err)
	}
	return err == nil
}

// A missing repository must not hand its history to a surviving parent.
// Keep only an identity boundary below an admitted physical ancestor. An
// existing directory (including one whose .git was removed) uses live data.
func (r *reporter) preserveMissing(checkouts map[string]string) {
	for _, dir := range slices.Concat(r.hints.Independent, r.hints.PaneRoots) {
		if checkouts[dir] != "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
			continue
		}
		parent := dir
		for {
			_, err := os.Lstat(parent)
			if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(parent) == parent {
				break
			}
			parent = filepath.Dir(parent)
		}
		if parent != dir {
			if resolved, err := node.CheckFolder(r.cfg.Roots, parent); err == nil && resolved == parent {
				checkouts[dir] = dir
			}
		}
	}
}
