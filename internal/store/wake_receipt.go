package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// WakeReceipt checks event writes strictly after the decision cursor in one
// snapshot. A queued write suppresses another send until discarded or canceled.
// Once any write starts, the wake is consumed even if a later write is lost.
func (s *Store) WakeReceipt(ctx context.Context, id, prompt string, after int64) (sent, started bool, err error) {
	row, err := sqlcgen.New(s.read).WakeReceipt(ctx, sqlcgen.WakeReceiptParams{
		SessionID: id, PromptID: prompt, AfterSeq: after,
	})
	if err != nil {
		return false, false, fmt.Errorf("wake receipt %s of session %s: %w", prompt, id, err)
	}
	return row.Sent || row.Started, row.Started, nil
}

// PromptWriteBy finds the first write of this sender's prompt. Owner and cron
// prompts keep their identity even if canceled or discarded.
func (s *Store) PromptWriteBy(ctx context.Context, id, prompt, sender string) (PromptWrite, bool, error) {
	row, err := sqlcgen.New(s.read).PromptWriteBy(ctx, sqlcgen.PromptWriteByParams{
		SessionID: id, PromptID: prompt, Sender: sender,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return PromptWrite{}, false, nil
	}
	if err != nil {
		return PromptWrite{}, false, fmt.Errorf("read %s prompt %s of session %s: %w", sender, prompt, id, err)
	}
	return PromptWrite{WriteID: row.WriteID, Text: row.Text, Sender: sender}, true, nil
}
