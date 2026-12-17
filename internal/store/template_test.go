package store

import (
	"embed"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// SQLite schema assets remain test inputs for legacy import coverage.
//
//go:embed migrations/*.sql
var migrationFS embed.FS

//go:embed schema.sql
var freshSchema string

func noSync() Option                         { return WithSynchronous(SynchronousOff) }
func seedMigrated(t *testing.T, path string) { t.Helper(); pgtest.Seed(t, path) }
