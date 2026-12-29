package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// WakeReceipt checks event writes strictly after the decision cursor in one
// snapshot. A queued write suppresses another send until discarded or canceled.
// Once any write starts or a turn explicitly answers it, the wake is
// consumed even if a later write is lost.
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

// RestoreStepReceipts finds individual event prompts that still cover an owed
// end and repairs their marks. A discard can race the history read, so check
// the matching writes under the writer lock before suppressing delivery.
func (s *Store) RestoreStepReceipts(
	ctx context.Context, actor string, events []string, now time.Time,
) (map[string]bool, error) {
	rows, err := sqlcgen.New(s.read).PriorStepWrites(ctx, sqlcgen.PriorStepWritesParams{
		SessionID: actor, Prompts: events,
	})
	if err != nil {
		return nil, fmt.Errorf("read step writes for %s: %w", actor, err)
	}
	if len(rows) == 0 {
		return map[string]bool{}, nil
	}
	args := sqlcgen.MarkPriorStepWritesParams{SessionID: actor, At: now.Unix()}
	for _, row := range rows {
		args.Prompts = append(args.Prompts, row.PromptID)
		args.Writes = append(args.Writes, row.WriteID)
		args.Seqs = append(args.Seqs, row.Seq)
	}
	var marked []string
	err = s.write(ctx, func(q *sqlcgen.Queries) error {
		var markErr error
		marked, markErr = q.MarkPriorStepWrites(ctx, args)
		return errors.Join(markErr)
	})
	if err != nil {
		return nil, fmt.Errorf("restore step marks for %s: %w", actor, err)
	}
	sent := make(map[string]bool, len(marked))
	for _, event := range marked {
		sent[event] = true
	}
	return sent, nil
}

// wakeReceiptRefs keeps independent proof of aggregate coverage alongside
// the ordinary mark, even when an earlier individual write already marked
// the step. Both unmark queries consult this proof for the same caller.
func wakeReceiptRefs(events []string) []string {
	refs := slices.Clip(events)
	for _, event := range events {
		if strings.HasPrefix(event, stepEventPrefix) {
			refs = append(refs, "aggregate/"+event)
		}
	}
	return refs
}
