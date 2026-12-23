package store

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// CallerSession is the sessions row of a caller: its id, kind, server, pane and state.
type CallerSession struct {
	ID     string
	Kind   string
	Server string
	Pane   string
	State  string
}

// MarkCallerEvent records that the event was delivered to the session, at at. A repeat of the mark is a no-op, and it
// keeps the time of the first. It records no mark while the session's newest engine_prompt carrying the event as its
// prompt id is an event prompt whose newest state is canceled or discarded: that prompt never reached Claude, so the
// event stays owed. An event no engine_prompt of the session carries is marked as before.
func (s *Store) MarkCallerEvent(ctx context.Context, event, session string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.InsertCallerEvent(ctx, sqlcgen.InsertCallerEventParams{
			Event: event, Session: session, At: at.Unix(),
		}); err != nil {
			return fmt.Errorf("mark event %s delivered to session %s: %w", event, session, err)
		}
		return nil
	})
}

// CallerEventMarked reports whether MarkCallerEvent has recorded the event as delivered to the session.
func (s *Store) CallerEventMarked(ctx context.Context, event, session string) (bool, error) {
	count, err := sqlcgen.New(s.read).CountCallerEvent(ctx, sqlcgen.CountCallerEventParams{Event: event, Session: session})
	if err != nil {
		return false, fmt.Errorf("read event %s delivered to session %s: %w", event, session, err)
	}
	return count > 0, nil
}
