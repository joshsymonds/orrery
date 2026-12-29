package route

import (
	"context"
	"errors"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/store"
)

func (ent *entry) committedEvent() bool {
	return alertinbox.SupersessionKey(ent.n.Key, ent.alertID) != ent.n.Key
}

// CommitEvent allocates a pending row for a session event. commit stores it
// with the event's own receipt, or neither. No router lock spans the transaction.
// After a crash Attach resumes the same id from the ordinary pending rows.
func (r *Router) CommitEvent(ctx context.Context, n Notice, commit func(store.NoticeRow) error) error {
	r.mu.Lock()
	if retry := r.attachRetry; r.putRow == nil && retry != nil {
		retry.stop()
		r.attachRetry = nil
		retry.run()
	}
	if r.putRow == nil || r.closed {
		r.mu.Unlock()
		return errors.New("notice store unavailable")
	}
	r.rowID++
	at := r.cfg.Now().Unix()
	ent := &entry{
		n: n, at: at, phase: phaseDeciding, due: at * 1000,
		row: r.rowID, alertID: alertinbox.MintEventID(),
	}
	r.committing[ent] = false
	r.mu.Unlock()

	err := commit(rowOf(ent))
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := r.committing[ent]
	delete(r.committing, ent)
	if err != nil {
		return errors.Join(err)
	}
	if seen {
		r.endLocked(ent, None, reasonSeen)
		return nil
	}
	if r.closed {
		return nil // Attach will resume the committed row.
	}
	r.seq++
	ent.seq = r.seq
	r.pending[alertinbox.SupersessionKey(n.Key, ent.alertID)] = ent
	r.resumeLocked(context.WithoutCancel(ctx), ent)
	return nil
}
