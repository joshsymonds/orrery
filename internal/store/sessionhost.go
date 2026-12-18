package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// SessionHost returns the host column of the sessions row with id, and true. It reads on the routing reader. It returns
// "", false, and no error, when no row has the id.
func (s *Store) SessionHost(ctx context.Context, id string) (string, bool, error) {
	row, err := sqlcgen.New(s.routingRead).GetSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read host of session %s: %w", id, err)
	}
	return row.Host, true, nil
}

// SessionPlace is where a sessions row says its session works: its working directory and the orrery name of its host,
// each "" when the row records none.
type SessionPlace struct {
	Dir, Host string
}

// SessionPlace returns the working directory and the host of the sessions row with id, of any kind, and true. It reads
// on the routing reader. It returns the zero SessionPlace, false, and no error, when no row has the id.
func (s *Store) SessionPlace(ctx context.Context, id string) (SessionPlace, bool, error) {
	row, err := sqlcgen.New(s.routingRead).GetSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionPlace{}, false, nil
	}
	if err != nil {
		return SessionPlace{}, false, fmt.Errorf("read place of session %s: %w", id, err)
	}
	return SessionPlace{Dir: row.Dir, Host: row.Host}, true, nil
}
