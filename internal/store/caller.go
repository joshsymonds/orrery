package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Caller names the session that made a call. A non-empty Session names the sessions row with that id. Otherwise the
// caller is a tmux pane, and Server and Pane name its row under Host, the orrery name of the host the pane is on. A pane
// caller with an empty Host names only rows stored with an empty host.
type Caller struct{ Session, Server, Pane, Host string }

// resolveCaller returns the id of the sessions row caller names, or "" when none does. A caller with a session id names
// the row with that id, whatever its kind. Any other caller names the pane row with its server and pane.
func resolveCaller(ctx context.Context, queries *sqlcgen.Queries, caller Caller) (string, error) {
	if caller.Session != "" {
		row, err := queries.GetSession(ctx, caller.Session)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("read session %s: %w", caller.Session, err)
		}
		return row.ID, nil
	}
	id, err := queries.GetPaneSession(ctx, sqlcgen.GetPaneSessionParams{
		Server: caller.Server, Pane: caller.Pane, Host: caller.Host,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read pane %s of server %q: %w", caller.Pane, caller.Server, err)
	}
	return id, nil
}

// CallerSession returns the id of the sessions row caller names, and true. It returns "" and false, and no error,
// when no row matches caller. It reads the store without writing it.
func (s *Store) CallerSession(ctx context.Context, caller Caller) (string, bool, error) {
	session, err := resolveCaller(ctx, sqlcgen.New(s.read), caller)
	if err != nil {
		return "", false, err
	}
	return session, session != "", nil
}
