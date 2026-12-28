package fleetagent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// The first heartbeat replaces the controller's previous checkout map before
// the reply can tell us which deep directories to inspect. Keep only those
// hints across restarts. Admission and checkout discovery run afresh.
func sessionDirsPath(cfg Config) string {
	return filepath.Join(cfg.StateDir, "fleet", "session-dirs")
}

func loadSessionDirs(cfg Config) []string {
	if cfg.StateDir == "" {
		return nil
	}
	var hints fleetv1.ReportResponse
	data, err := os.ReadFile(sessionDirsPath(cfg))
	if err == nil {
		err = proto.Unmarshal(data, &hints)
	}
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			cfg.Logger.Warn("fleetagent: cannot load session directories", "error", err)
		}
		return nil
	}
	return hints.SessionDirs
}

func (r *reporter) rememberSessionDirs(dirs []string) {
	if !r.dirsUnsaved && slices.Equal(dirs, r.sessionDirs) {
		return
	}
	r.sessionDirs = dirs
	if r.cfg.StateDir == "" {
		return
	}
	data, err := proto.Marshal(&fleetv1.ReportResponse{SessionDirs: dirs})
	if err == nil {
		err = writeDone(sessionDirsPath(r.cfg), data)
	}
	r.dirsUnsaved = err != nil
	if err != nil {
		r.cfg.Logger.Warn("fleetagent: cannot save session directories", "error", err)
	}
}
