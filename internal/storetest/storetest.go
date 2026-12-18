// Package storetest gives tests isolated copies of the controller schema.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// Prepare initializes the private database template.
func Prepare() error {
	if err := pgtest.Prepare(); err != nil {
		return fmt.Errorf("prepare fixture: %w", err)
	}
	return nil
}

// NoSync preserves the test option signature. PostgreSQL always uses durable commits.
func NoSync() store.Option { return store.WithSynchronous(store.SynchronousOff) }

// Seed provisions a fresh controller database unless this path already has one.
func Seed(t *testing.T, path string) { t.Helper(); pgtest.Seed(t, path) }

// SeedFilled populates the isolated copy once before the test opens it.
func SeedFilled(t *testing.T, path, key string, fill func(context.Context, *store.Store) error) {
	t.Helper()
	pgtest.SeedFilled(t, path, key, func(file string) error {
		s, err := store.Open(t.Context(), file)
		if err != nil {
			return fmt.Errorf("open fixture: %w", err)
		}
		return errors.Join(fill(t.Context(), s), s.Close())
	})
}

// BusyError represents PostgreSQL's lock_not_available response.
func BusyError(t *testing.T) error {
	t.Helper()
	return &pgconn.PgError{Code: "55P03", Message: "lock not available"}
}
