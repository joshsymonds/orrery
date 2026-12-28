package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// clientMessageSay is the kind of a client message that a device sends as a say to a session.
const clientMessageSay = "say"

// ClientMessagePrompts returns the set of the prompt ids among promptIDs that are client messages of kind say whose
// target is among targets, the client-message targets of this conversation (see clientsend.SessionTarget). A message
// uses its id as its prompt id, so an id in the set is the id of the client message that made the prompt. A prompt id
// that is not such a message, such as a Control.Say prompt id, is not in the set. An empty promptIDs
// makes no read. It does the reads in one read transaction on a connection it opens and closes. A store that is
// unavailable (see ErrUnavailable) yields an empty set and no error.
func (r *Reader) ClientMessagePrompts(
	ctx context.Context,
	targets []string,
	promptIDs []string,
) (map[string]bool, error) {
	if len(promptIDs) == 0 {
		return map[string]bool{}, nil
	}
	db, closeDB, err := r.database(ctx)
	if err != nil {
		return nil, err
	}
	found, err := readClientMessagePrompts(ctx, db, targets, promptIDs)
	if closeErr := closeDB(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close store reader: %w", closeErr))
	}
	if err != nil {
		if unavailable(err) {
			return map[string]bool{}, nil
		}
		return nil, err
	}
	return found, nil
}

// readClientMessagePrompts reads each of promptIDs as a client message in one read transaction on db, and returns the
// set of those that are say messages to one of targets. A prompt id with no client message is skipped.
func readClientMessagePrompts(
	ctx context.Context,
	db *sql.DB,
	targets []string,
	promptIDs []string,
) (map[string]bool, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin store read: %w", err)
	}
	queries := sqlcgen.New(tx)
	found := make(map[string]bool)
	for _, id := range promptIDs {
		message, getErr := queries.GetClientMessage(ctx, id)
		if errors.Is(getErr, sql.ErrNoRows) {
			continue
		}
		if getErr != nil {
			return nil, errors.Join(fmt.Errorf("read client message %s: %w", id, getErr), tx.Rollback())
		}
		if (message.Kind == clientMessageSay || message.Kind == ServiceSay) &&
			slices.Contains(targets, message.Target) {
			found[id] = true
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end store read: %w", err)
	}
	return found, nil
}
