package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// SessionClaude returns the ledger key of the sessions row with id, of any kind, and true. It returns "" and false,
// and no error, when no row has the id. It returns an error that matches ErrUnavailable when the file is missing or the
// database is busy. It never creates the file and never writes the database.
func (r *Reader) SessionClaude(ctx context.Context, id string) (string, bool, error) {
	db, closeDB, err := r.database(ctx)
	if err != nil {
		return "", false, err
	}
	claude, found, err := readSessionClaude(ctx, db, id)
	if closeErr := closeDB(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close store reader: %w", closeErr))
	}
	if err != nil {
		if unavailable(err) {
			return "", false, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return "", false, err
	}
	return claude, found, nil
}

// readSessionClaude reads the ledger key of the row with id in one read transaction.
func readSessionClaude(ctx context.Context, db *sql.DB, id string) (string, bool, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", false, fmt.Errorf("begin store read: %w", err)
	}
	claude, err := sqlcgen.New(tx).GetSessionClaude(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", false, errors.Join(fmt.Errorf("read session %s: %w", id, err), tx.Rollback())
	}
	found := err == nil
	if err = tx.Commit(); err != nil {
		return "", false, fmt.Errorf("end store read: %w", err)
	}
	return claude, found, nil
}

// claudeSessionChunk is the most Claude session ids one query binds, so a read over any number of ids runs as several
// queries in one transaction.
const claudeSessionChunk = 500

// distinctClaudeSessions returns the non-empty ids of claudeSessions, each once, in the order they first appear.
func distinctClaudeSessions(claudeSessions []string) []string {
	seen := make(map[string]bool, len(claudeSessions))
	ids := make([]string, 0, len(claudeSessions))
	for _, id := range claudeSessions {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids
}

// readClaudeSessionChunks runs read once for each chunk of at most claudeSessionChunk of ids, in order, in one read
// transaction. It runs nothing when ids is empty.
func (r *Reader) readClaudeSessionChunks(
	ctx context.Context,
	ids []string,
	read func(queries *sqlcgen.Queries, chunk []string) error,
) error {
	if len(ids) == 0 {
		return nil
	}
	return r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		for chunk := range slices.Chunk(ids, claudeSessionChunk) {
			if err := read(queries, chunk); err != nil {
				return err
			}
		}
		return nil
	})
}

// SessionUse is what an orrery session that made requests was: its kind, as sessions.kind holds it (KindStep,
// KindEngine, or "" for a pane session), and, for a step session, Agent, the agent the step ran as.
type SessionUse struct {
	Kind  string
	Agent string
}

// SessionUses returns, for each ledger key in claudeSessions that an orrery session carries, what that session
// was. When several sessions carry one key, the one with the least id answers. A ledger key no orrery
// session carries has no entry. An empty id is skipped, and a duplicate is read once. It runs no query when no id is
// left. It returns an error that matches ErrUnavailable when the file is missing or the database is busy. It never
// creates the file and never writes the database.
func (r *Reader) SessionUses(ctx context.Context, claudeSessions []string) (map[string]SessionUse, error) {
	uses := map[string]SessionUse{}
	err := r.readClaudeSessionChunks(ctx, distinctClaudeSessions(claudeSessions),
		func(queries *sqlcgen.Queries, chunk []string) error {
			rows, readErr := queries.ListSessionUsesOfClaudeSessions(ctx, chunk)
			if readErr != nil {
				return fmt.Errorf("list session uses: %w", readErr)
			}
			for _, row := range rows {
				if _, answered := uses[row.UsageKey]; !answered {
					uses[row.UsageKey] = SessionUse{Kind: row.Kind, Agent: row.Agent}
				}
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	return uses, nil
}
