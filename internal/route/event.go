package route

import (
	"context"
	"errors"
	"strings"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/store"
)

// An event belongs to a session for viewing and seen reports, but does not
// describe the current session state. Give it its own pending and inbox key
// so a turn reply or state change cannot supersede it. The alert id carries
// that distinction through restore, even before rebuilding the source.
const eventPrefix = "event-"

func pendingKey(key notice.Key, alertID string) notice.Key {
	if key.Session != "" && strings.HasPrefix(alertID, eventPrefix) {
		return notice.Key{Alert: alertID}
	}
	return key
}

func (ent *entry) committedEvent() bool {
	return pendingKey(ent.n.Key, ent.alertID) != ent.n.Key
}

// CommitEvent allocates a pending row for a session event. commit stores it
// with the event's own receipt, or neither. No router lock spans the transaction.
// After a crash Attach resumes the same id from the ordinary pending rows.
func (r *Router) CommitEvent(ctx context.Context, n Notice, commit func(store.NoticeRow) error) error {
	r.mu.Lock()
	if r.putRow == nil || r.closed {
		r.mu.Unlock()
		return errors.New("notice store unavailable")
	}
	r.rowID++
	row := r.rowID
	r.mu.Unlock()
	at := r.cfg.Now().Unix()
	ent := &entry{
		n: n, at: at, phase: phaseDeciding, due: at * 1000,
		row: row, alertID: eventPrefix + alertinbox.MintID(),
	}
	if err := commit(rowOf(ent)); err != nil {
		return errors.Join(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil // Attach will resume the committed row.
	}
	r.seq++
	ent.seq = r.seq
	r.pending[pendingKey(n.Key, ent.alertID)] = ent
	r.resumeLocked(context.WithoutCancel(ctx), ent)
	return nil
}
