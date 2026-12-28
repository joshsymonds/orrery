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
	PaneRoots   []string `json:"paneRoots,omitempty"`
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

// A session can start below the checkout and lose just that subdirectory.
// Keep the nearest verified root as a separate hint, never a link to follow.
func independentRoots(dirs []string, checkouts map[string]string) []string {
	var roots []string
	for _, dir := range dirs {
		for filepath.IsAbs(dir) {
			if root := checkouts[dir]; root != "" {
				if checkouts[root] == root {
					roots = append(roots, root)
				}
				break
			}
			if filepath.Dir(dir) == dir {
				break
			}
			dir = filepath.Dir(dir)
		}
	}
	slices.Sort(roots)
	return slices.Compact(roots)
}

func (r *reporter) rememberSessionDirs(dirs []string, checkouts map[string]string) {
	if slices.Equal(dirs, r.hints.Dirs) {
		return
	}
	r.hints.Dirs = dirs
	r.hints.Independent = independentRoots(dirs, checkouts)
	r.saveHints()
}

// Persist both kinds of root before the controller can use the heartbeat.
// Revalidate them on each scan, even if the original pane or path is gone.
func (r *reporter) rememberRoots(hb *fleetv1.Heartbeat) bool {
	dirs := make([]string, 0, len(r.hints.PaneRoots)+len(hb.Panes))
	for _, dir := range r.hints.PaneRoots {
		if hb.Checkouts[dir] == dir {
			dirs = append(dirs, dir)
		}
	}
	for _, pane := range hb.Panes {
		dirs = append(dirs, pane.GetPane().GetCwd())
	}
	panes := independentRoots(dirs, hb.Checkouts)
	sessions := independentRoots(r.hints.Dirs, hb.Checkouts)
	if !r.dirsUnsaved && slices.Equal(panes, r.hints.PaneRoots) && slices.Equal(sessions, r.hints.Independent) {
		return true
	}
	r.hints.PaneRoots, r.hints.Independent = panes, sessions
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
