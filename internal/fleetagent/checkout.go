package fleetagent

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/joshsymonds/orrery/internal/node"
)

// Persist directory hints and previously verified self mappings. Never
// restore a mapping from one directory to another without a live check.
type checkoutHints struct {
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
	r.hints = checkoutHints{Dirs: dirs, Independent: independent}
	if r.cfg.StateDir == "" {
		return
	}
	data, err := json.Marshal(r.hints)
	if err == nil {
		err = writeDone(sessionDirsPath(r.cfg), data)
	}
	r.dirsUnsaved = err != nil
	if err != nil {
		r.cfg.Logger.Warn("fleetagent: cannot save session directories", "error", err)
	}
}

// A missing repository must not hand its history to a surviving parent.
// Keep only an identity boundary below an admitted physical ancestor. An
// existing directory (including one whose .git was removed) uses live data.
func (r *reporter) preserveMissing(checkouts map[string]string) {
	for _, dir := range r.hints.Independent {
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
