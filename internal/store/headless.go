package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// HeadlessRow is one headless engine session the phone lists, with its newest main-conversation reply.
type HeadlessRow struct {
	GoalData                                        []byte
	Harness, Model, Effort                          string
	ID, Dir, State, Changed, Seen, Question, Reason string
	// Title is the session's generated title, or "" until one is stored.
	Title string
	// Headline is the session's stored headline, or "" until one is written.
	Headline string
	// ConversationSummary is the session's stored conversation summary, or "" until one is written.
	ConversationSummary string
	// FirstPrompt is the text of the session's oldest engine_prompt event, or "" when it has none.
	FirstPrompt string
	// Reply is the text of the newest engine_block of kind text with an empty parentToolUseId, or "" when none.
	Reply string
	// NewestReply is the at of the newest such block or of the newest engine_request whose refused is false,
	// whichever is later, or 0 when the session has neither.
	NewestReply int64
	// RequestID is the request_id of the session's newest unrefused engine_request, or "" when there is none.
	RequestID string
	// Host is the orrery name of the host the session runs on, or "" when none is named.
	Host            string
	PlacementReason string
	// Started is the unix seconds the session started, or 0 when none is stored.
	Started int64
	// ClaudeSession is the Claude session id the session runs under, or "" when none is stored.
	ClaudeSession string
}

// HeadlessSessions reads the headless engine sessions with an event at or after cutoff, in id order, each with its
// newest main-conversation reply. Step and pane sessions are never listed. It does the read in one read transaction
// on a connection it opens and closes. It returns an error that matches ErrUnavailable when the file is missing or
// the database is busy. It never creates the file and never writes the database.
func (r *Reader) HeadlessSessions(ctx context.Context, cutoff int64) ([]HeadlessRow, error) {
	db, closeDB, err := r.database(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := readHeadlessSessions(ctx, db, cutoff)
	if closeErr := closeDB(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close store reader: %w", closeErr))
	}
	if err != nil {
		if unavailable(err) {
			return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return nil, err
	}
	return rows, nil
}

// readHeadlessSessions runs the listing in one read transaction.
func readHeadlessSessions(ctx context.Context, db *sql.DB, cutoff int64) ([]HeadlessRow, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin store read: %w", err)
	}
	rows, err := sqlcgen.New(tx).ListHeadlessSessions(ctx, cutoff)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("list headless sessions: %w", err), tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end store read: %w", err)
	}
	headless := make([]HeadlessRow, 0, len(rows))
	for _, row := range rows {
		headless = append(headless, HeadlessRow{
			GoalData: row.GoalData,
			ID:       row.ID, Dir: row.Dir, State: row.State, Changed: row.Changed, Seen: row.Seen,
			Question: row.Question, Reason: row.Reason, Title: row.Title, Headline: row.Headline,
			ConversationSummary: row.ConversationSummary, FirstPrompt: row.FirstPrompt, Reply: row.Reply,
			NewestReply: row.NewestReply, RequestID: row.RequestID, Host: row.Host, Started: row.Started,
			PlacementReason: row.PlacementReason,
			ClaudeSession:   row.ClaudeSession, Harness: row.Harness, Model: row.Model, Effort: row.Effort,
		})
	}
	return headless, nil
}
