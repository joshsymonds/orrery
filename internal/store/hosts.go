package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// NameUnhostedSessions writes name into the host of each session row whose host is "" and returns how many rows it
// named. It refuses an empty name with an error and writes nothing.
func (s *Store) NameUnhostedSessions(ctx context.Context, name string) (int64, error) {
	if name == "" {
		return 0, errors.New("name unhosted sessions: host name is empty")
	}
	var named int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.NameUnhostedSessions(ctx, name)
		if err != nil {
			return fmt.Errorf("name unhosted sessions %s: %w", name, err)
		}
		named = rows
		return nil
	})
	if err != nil {
		return 0, err
	}
	return named, nil
}

// NameUnhostedPaneRows writes name into the host of each pending notice, notice history row and pushed row whose pane
// is set and whose host is "", of each pane put-off mark whose host is "", and of each pane send whose host is "". It
// refuses an empty name with an error and writes nothing. An unnamed pushed row whose pane and session a row under name
// already holds is dropped first, and so is an unnamed put-off mark whose pane and question a mark under name already
// holds, so the named row keeps that key.
func (s *Store) NameUnhostedPaneRows(ctx context.Context, name string) error {
	if name == "" {
		return errors.New("name unhosted pane rows: host name is empty")
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := queries.NameUnhostedPaneNotices(ctx, name); err != nil {
			return fmt.Errorf("name unhosted pane notices %s: %w", name, err)
		}
		if _, err := queries.NameUnhostedPaneHistory(ctx, name); err != nil {
			return fmt.Errorf("name unhosted pane notice history %s: %w", name, err)
		}
		if err := queries.DeleteUnhostedPaneDuplicatePushes(ctx, name); err != nil {
			return fmt.Errorf("drop unhosted duplicate pushes of %s: %w", name, err)
		}
		if _, err := queries.NameUnhostedPanePushes(ctx, name); err != nil {
			return fmt.Errorf("name unhosted pane pushes %s: %w", name, err)
		}
		if err := queries.DeleteUnhostedPaneDuplicatePutOffs(ctx, name); err != nil {
			return fmt.Errorf("drop unhosted duplicate put-off marks of %s: %w", name, err)
		}
		if _, err := queries.NameUnhostedPanePutOffs(ctx, name); err != nil {
			return fmt.Errorf("name unhosted pane put-off marks %s: %w", name, err)
		}
		if _, err := queries.NameUnhostedPaneSends(ctx, name); err != nil {
			return fmt.Errorf("name unhosted pane sends %s: %w", name, err)
		}
		return nil
	})
}

// RenameControllerHost renames the host of each row that names the machine's host name from to the controller's one name
// to, in one write, and returns how many rows it renamed. A grant whose host and whose client host both name the
// machine counts once for each. It covers each table whose host column can name the controller, and each grant's
// client host.
// A row whose key the to name already holds is dropped rather than renamed, so the row under to keeps the key. Rows of
// other hosts stay as they are. Equal names write nothing and return 0. An empty name is refused with an error and writes
// nothing.
func (s *Store) RenameControllerHost(ctx context.Context, from, to string) (int64, error) {
	if from == "" || to == "" {
		return 0, errors.New("rename controller host: host name is empty")
	}
	if from == to {
		return 0, nil
	}
	// A table whose key includes the host drops the rows under from whose key the to name already holds, before it renames
	// the rest, so each such step first drops and then renames, and the drop returns no count.
	tables := []controllerHostTable{
		{"epics", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			return q.RenameEpicHosts(ctx, sqlcgen.RenameEpicHostsParams{FromHost: from, ToHost: to})
		}},
		{"steps", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			return q.RenameStepHosts(ctx, sqlcgen.RenameStepHostsParams{FromHost: from, ToHost: to})
		}},
		{"designs", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			return q.RenameDesignHosts(ctx, sqlcgen.RenameDesignHostsParams{FromHost: from, ToHost: to})
		}},
		{"sessions", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			return q.RenameSessionHosts(ctx, sqlcgen.RenameSessionHostsParams{FromHost: from, ToHost: to})
		}},
		{"epic host calls", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			return q.RenameEpicHostCalls(ctx, sqlcgen.RenameEpicHostCallsParams{FromHost: from, ToHost: to})
		}},
		{"grants", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			return q.RenameGrantHosts(ctx, sqlcgen.RenameGrantHostsParams{FromHost: from, ToHost: to})
		}},
		{"grant client hosts", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			return q.RenameGrantClientHosts(ctx, sqlcgen.RenameGrantClientHostsParams{
				FromHost: sql.NullString{String: from, Valid: true}, ToHost: sql.NullString{String: to, Valid: true}})
		}},
		{"holds", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			if err := q.DeleteRenamedDuplicateHolds(ctx, sqlcgen.DeleteRenamedDuplicateHoldsParams{
				FromHost: from, ToHost: to}); err != nil {
				return 0, fmt.Errorf("drop the holds the one name holds: %w", err)
			}
			return q.RenameHolds(ctx, sqlcgen.RenameHoldsParams{FromHost: from, ToHost: to})
		}},
		{"grant members", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			if err := q.DeleteRenamedDuplicateGrantMembers(ctx, sqlcgen.DeleteRenamedDuplicateGrantMembersParams{
				FromHost: from, ToHost: to}); err != nil {
				return 0, fmt.Errorf("drop the grant members the one name holds: %w", err)
			}
			return q.RenameGrantMembers(ctx, sqlcgen.RenameGrantMembersParams{FromHost: from, ToHost: to})
		}},
		{"pending notices", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			return q.RenamePendingNotices(ctx, sqlcgen.RenamePendingNoticesParams{FromHost: from, ToHost: to})
		}},
		{"notice history", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			return q.RenameNoticeHistory(ctx, sqlcgen.RenameNoticeHistoryParams{FromHost: from, ToHost: to})
		}},
		{"pushed notices", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			if err := q.DeleteRenamedDuplicatePushes(ctx, sqlcgen.DeleteRenamedDuplicatePushesParams{
				FromHost: from, ToHost: to}); err != nil {
				return 0, fmt.Errorf("drop the pushed notices the one name holds: %w", err)
			}
			return q.RenamePushedNotices(ctx, sqlcgen.RenamePushedNoticesParams{FromHost: from, ToHost: to})
		}},
		{"put-off marks", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			if err := q.DeleteRenamedDuplicatePutOffs(ctx, sqlcgen.DeleteRenamedDuplicatePutOffsParams{
				FromHost: from, ToHost: to}); err != nil {
				return 0, fmt.Errorf("drop the put-off marks the one name holds: %w", err)
			}
			return q.RenamePutOffs(ctx, sqlcgen.RenamePutOffsParams{FromHost: from, ToHost: to})
		}},
		{"pane sends", func(ctx context.Context, q *sqlcgen.Queries, from, to string) (int64, error) {
			return q.RenamePaneSendHosts(ctx, sqlcgen.RenamePaneSendHostsParams{FromHost: from, ToHost: to})
		}},
	}
	var renamed int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		renamed = 0
		for _, table := range tables {
			n, err := table.rename(ctx, queries, from, to)
			if err != nil {
				return fmt.Errorf("rename controller host in %s: %w", table.name, err)
			}
			renamed += n
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return renamed, nil
}

// controllerHostTable is one table's step of RenameControllerHost: rename sets the host of the rows named from to to, and
// returns how many rows it set.
type controllerHostTable struct {
	name   string
	rename func(ctx context.Context, queries *sqlcgen.Queries, from, to string) (int64, error)
}
