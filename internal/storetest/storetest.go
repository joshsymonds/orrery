// Package storetest gives tests isolated copies of the controller schema.
package storetest

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// Prepare initializes the private database template.
func Prepare() error { return pgtest.Prepare() }

// NoSync preserves the test option signature. PostgreSQL always uses durable commits.
func NoSync() store.Option { return store.WithSynchronous(store.SynchronousOff) }

// Seed provisions a fresh controller database unless this path already has one.
func Seed(t *testing.T, path string) { t.Helper(); pgtest.Seed(t, path) }

// SeedFilled populates the isolated copy once before the test opens it.
func SeedFilled(t *testing.T, path, key string, fill func(context.Context, *store.Store) error) {
	t.Helper()
	if !pgtest.Seed(t, path) {
		return
	}
	s, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(fill(t.Context(), s), s.Close()); err != nil {
		t.Fatalf("fill %s: %v", key, err)
	}
}

// BusyError represents PostgreSQL's lock_not_available response.
func BusyError(t *testing.T) error {
	t.Helper()
	return &pgconn.PgError{Code: "55P03", Message: "lock not available"}
}
