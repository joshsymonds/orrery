package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func noSync() Option                         { return WithSynchronous(SynchronousOff) }
func seedMigrated(t *testing.T, path string) { t.Helper(); pgtest.Seed(t, path) }

// fixtureExec runs query with args as a store write, as a fixture writes rows the store's API has no call for.
func (s *Store) fixtureExec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	var result sql.Result
	err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		var err error
		result, err = db.ExecContext(ctx, query, args...)
		return err
	})
	return result, err
}

// fixtureDB is the store as a fixture's queries run on it: each statement that writes runs as a store write
// (fixtureExec), and each read runs on the store's pool.
type fixtureDB struct {
	s *Store
}

// fixtureQueries returns the queries a fixture writes rows through, each write a store write.
func (s *Store) fixtureQueries() *sqlcgen.Queries {
	return sqlcgen.New(fixtureDB{s: s})
}

func (f fixtureDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return f.s.fixtureExec(ctx, query, args...)
}

func (f fixtureDB) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	stmt, err := f.s.db.PrepareContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("prepare fixture query: %w", err)
	}
	return stmt, nil
}

func (f fixtureDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return f.s.db.QueryContext(ctx, query, args...)
}

func (f fixtureDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return f.s.db.QueryRowContext(ctx, query, args...)
}
