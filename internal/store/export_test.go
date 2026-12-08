package store

import (
	"context"
	"testing"
	"time"
)

// SeedMigrated gives the store_test package the image seedMigrated writes, so the test binary migrates one image,
// not one here and another in storetest.
func SeedMigrated(t *testing.T, path string) {
	t.Helper()
	seedMigrated(t, path)
}

// NoSync gives the store_test package the Open option noSync returns.
func NoSync() Option {
	return noSync()
}

// PruneInBatches gives the store_test package the prune Prune runs, with batch rows to each write, and between run once
// after the stale engine sessions are read and before any is deleted (see prune).
func PruneInBatches(ctx context.Context, s *Store, now time.Time, batch int, between func()) error {
	return s.prune(ctx, now, batch, between)
}
