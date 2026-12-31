package route

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/joshsymonds/vada/internal/alertinbox"
	"github.com/joshsymonds/vada/internal/notice"
	"github.com/joshsymonds/vada/internal/startctx"
	"github.com/joshsymonds/vada/internal/store"
)

// storeDeadline is the bound each store call the Router makes is armed with. A write whose bound fires before it
// returns is late, and is retried.
const storeDeadline = 200 * time.Millisecond

// RowRetry is the delay between attempts to attach the store or retry failed writes, until success or Close.
const RowRetry = 5 * time.Second

// The phases a row records: the wait its notice is in, or raised once its alert was handed to the Inbox.
const (
	phaseDeciding = "deciding"
	phaseHeld     = "held"
	phaseDelayed  = "delayed"
	phaseRaised   = "raised"
)

// The phases of rows recorded before the Inbox. The Router writes neither any more. A row in one of them raises its
// alert in the Inbox when the Router attaches, as a raised row does, so a notice recorded before the upgrade is not lost.
const (
	legacyDeskPhase    = "desk"
	legacySendingPhase = "sending"
)

// Rows is the store the Router keeps one row per sourced pending notice in. *store.Store satisfies it.
type Rows interface {
	PutNotice(context.Context, store.NoticeRow) error
	DeleteNotice(context.Context, int64) error
	Notices(context.Context) ([]store.NoticeRow, error)
	NoticeIDFloor(context.Context) (int64, error)
}

// Attach assigns rows to pending notices above the store's id floor and restores older rows.
// Either read can fail independently. Once the floor is known, writes can proceed even if
// listing fails. Keep the original floor across retries so we never replay those new writes.
func (r *Router) Attach(ctx context.Context, rows Rows) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed && r.putRow == nil && r.attachRetry == nil {
		r.attachLocked(context.WithoutCancel(ctx), rows)
	}
}

// attachRetry retries one failed read. An event needing a row id can run a floor retry
// before the timer fires. Only the current retry may proceed, even if its timer already fired.
type attachRetry struct {
	run  func()
	stop func() bool
}

func (r *Router) retryReadLocked(run func()) {
	retry := &attachRetry{run: run}
	r.attachRetry = retry
	retry.stop = r.cfg.After(RowRetry, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.attachRetry == retry {
			r.attachRetry = nil
			run()
		}
	})
}

func (r *Router) attachLocked(base context.Context, rows Rows) {
	floorCtx, done := r.armed(base)
	floor, err := rows.NoticeIDFloor(floorCtx)
	done()
	if err != nil {
		r.cfg.Logger.ErrorContext(base, "read notice id floor", "error", err)
		r.retryReadLocked(func() { r.attachLocked(base, rows) })
		return
	}
	r.putRow = func(row store.NoticeRow) error {
		return r.bounded(base, func(ctx context.Context) error { return rows.PutNotice(ctx, row) })
	}
	r.deleteRow = func(id int64) error {
		return r.bounded(base, func(ctx context.Context) error { return rows.DeleteNotice(ctx, id) })
	}
	r.rowID = floor
	for _, ent := range r.sortedPendingLocked() {
		r.rowLocked(ent)
	}
	r.restoreLocked(startctx.Leave(base), rows, floor)
}

// restoreLocked restores the stored rows, in ascending id. A row above floor is one this Attach wrote for a notice
// already pending, so it is not restored. Of the rows of one key, only the highest id resumes: the others end
// `changed`, as does every row of a key that saw a Notify before Attach. The caller holds r.mu.
func (r *Router) restoreLocked(ctx context.Context, rows Rows, floor int64) {
	readCtx, done := r.armed(ctx)
	stored, err := rows.Notices(readCtx)
	done()
	if err != nil {
		r.cfg.Logger.ErrorContext(ctx, "read notices", "error", err)
		r.retryReadLocked(func() { r.restoreLocked(ctx, rows, floor) })
		return
	}
	stored = slices.DeleteFunc(stored, func(row store.NoticeRow) bool { return row.ID > floor })
	newest := make(map[notice.Key]int64, len(stored))
	for _, row := range stored {
		newest[alertinbox.SupersessionKey(keyOf(row), row.AlertID)] = row.ID
	}
	for _, row := range stored {
		key := alertinbox.SupersessionKey(keyOf(row), row.AlertID)
		unscoped := alertinbox.SeenTarget{Key: keyOf(row)}
		target := alertinbox.AlertTarget(keyOf(row), row.AlertID)
		seen, reported := r.seenBeforeAttach[unscoped]
		guarded, matched := r.seenBeforeAttach[target]
		if (reported && seen >= row.Time) || (matched && target.Covers(guarded, row.Time)) {
			r.endLocked(storedEntry(row), None, reasonSeen)
			continue
		}
		if r.beforeAttach[key] || newest[key] != row.ID {
			r.endLocked(storedEntry(row), None, reasonChanged)
			continue
		}
		r.restoreRowLocked(ctx, row)
	}
	r.beforeAttach = nil
	r.seenBeforeAttach = nil
}

// restoreRowLocked resumes the notice that row holds, or ends the row when the notice cannot be rebuilt: `changed`
// or `seen` when the Rebuild says so, `not restored` otherwise. The caller holds r.mu.
func (r *Router) restoreRowLocked(ctx context.Context, row store.NoticeRow) {
	ent := storedEntry(row)
	if err := r.rebuildLocked(ctx, ent); err != nil {
		r.endLocked(ent, None, unrestoredReason(err))
		return
	}
	r.seq++
	ent.seq = r.seq
	r.pending[alertinbox.SupersessionKey(ent.n.Key, ent.alertID)] = ent
	r.resumeLocked(ctx, ent)
}

// unrestoredReason is the reason a row ends with when its notice fails to rebuild with err.
func unrestoredReason(err error) string {
	switch {
	case errors.Is(err, ErrChanged):
		return reasonChanged
	case errors.Is(err, ErrSeen):
		return reasonSeen
	default:
		return reasonNotRestored + ": " + err.Error()
	}
}

// storedEntry is the entry that row describes. Its notice has no Watching, Judge, Desk or Push until rebuildLocked
// gives them.
func storedEntry(row store.NoticeRow) *entry {
	return &entry{
		n: Notice{
			Key:    keyOf(row),
			State:  row.State,
			Source: Source{Kind: row.SourceKind, Data: row.Source},
		},
		at:          row.Time,
		phase:       row.Phase,
		due:         row.Due,
		row:         row.ID,
		silent:      row.Silent,
		watchLogged: row.WatchLogged,
		delayed:     row.DelayServed,
		alertID:     row.AlertID,
	}
}

// rebuildLocked gives ent the Watching, Judge, Desk and Push of the notice its source kind rebuilds from ent's source
// data. It fails when the kind has no Rebuild, when the Rebuild fails, or when ent's phase is not one a row records.
// The caller holds r.mu.
func (r *Router) rebuildLocked(ctx context.Context, ent *entry) error {
	rebuild, ok := r.cfg.Rebuild[ent.n.Source.Kind]
	if !ok {
		return fmt.Errorf("unknown source kind %q", ent.n.Source.Kind)
	}
	built, err := rebuild(ctx, ent.n.Source.Data, ent.at)
	if err != nil {
		return err
	}
	if !alertinbox.AlertTarget(ent.n.Key, ent.alertID).Matches(built.AlertID) {
		return ErrChanged
	}
	switch ent.phase {
	case phaseDeciding, phaseHeld, phaseDelayed:
	case phaseRaised, legacyDeskPhase, legacySendingPhase:
		if r.cfg.Inbox == nil {
			return fmt.Errorf("%s notice needs an inbox", ent.phase)
		}
	default:
		return fmt.Errorf("unknown phase %q", ent.phase)
	}
	ent.n.Watching, ent.n.Judge, ent.n.Desk, ent.n.Push = built.Watching, built.Judge, built.Desk, built.Push
	return nil
}

// resumeLocked resumes the restored ent from its phase. A deciding or held notice decides at once. A delayed notice
// decides when its due passes. A raised notice, or one of a phase before the Inbox, is raised again instead (see
// reraiseLocked). The caller holds r.mu.
func (r *Router) resumeLocked(ctx context.Context, ent *entry) {
	switch ent.phase {
	case phaseRaised, legacyDeskPhase, legacySendingPhase:
		r.reraiseLocked(ctx, ent)
	case phaseDeciding, phaseHeld:
		r.startLocked(func() { r.decide(ctx, ent) })
	case phaseDelayed:
		r.dueLocked(ent, func() { r.decide(ctx, ent) })
	}
}

// reraiseLocked raises the restored ent again in the Inbox under the alert id its row keeps, minting one first when the
// row keeps none. Its row becomes raised and is written before the raise, so the id is stored before the Inbox sees it.
// The raise runs outside the lock. The caller holds r.mu.
func (r *Router) reraiseLocked(ctx context.Context, ent *entry) {
	ent.mintID()
	ent.phase, ent.due = phaseRaised, 0
	r.rowLocked(ent)
	r.startLocked(func() { r.reraise(ctx, ent) })
}

// dueLocked runs f on ent when ent's due passes, or at once when it has already passed. The caller holds r.mu.
func (r *Router) dueLocked(ent *entry, run func()) {
	wait := time.UnixMilli(ent.due).Sub(r.cfg.Now())
	if wait <= 0 {
		r.startLocked(run)
		return
	}
	r.laterLocked(ent, wait, run)
}

// keyOf is the key of the notice row describes.
func keyOf(row store.NoticeRow) notice.Key {
	return notice.Key{
		Host: row.Host, Pane: row.Pane, Session: row.Session,
	}
}

// rowLocked writes ent's row. A notice without a source, and a Router without a store, have no row. The first write
// of a row gives it the next id. The failed writes are retried first, and ent's write stores its whole current row,
// which supersedes any failed write of ent. The caller holds r.mu.
func (r *Router) rowLocked(ent *entry) {
	if r.putRow == nil || ent.n.Source.Kind == "" {
		return
	}
	if ent.row == 0 {
		r.rowID++
		ent.row = r.rowID
	}
	delete(r.rowPuts, ent.row)
	r.retryLocked()
	r.putLocked(ent)
}

// rowStoredLocked reports whether ent's current row is in the store: it has a row and its last write did not fail.
// The caller holds r.mu.
func (r *Router) rowStoredLocked(ent *entry) bool {
	_, failed := r.rowPuts[ent.row]
	return ent.row != 0 && !failed
}

// deleteRowLocked deletes ent's row. A failed write of that row is dropped, so no retry stores it again. The caller
// holds r.mu.
func (r *Router) deleteRowLocked(ent *entry) {
	delete(r.rowPuts, ent.row)
	r.retryLocked()
	r.deleteLocked(ent.row, ent.n.Key)
}

// retryLocked retries the failed row writes, deletes first, in ascending id. A retried put stores its entry's current
// row. The pass stops at the first retry that fails: the store is still failing, so the rest wait for a later write or
// Close. The caller holds r.mu.
func (r *Router) retryLocked() {
	for _, id := range slices.Sorted(maps.Keys(r.rowDeletes)) {
		r.deleteLocked(id, r.rowDeletes[id])
		if _, failed := r.rowDeletes[id]; failed {
			return
		}
	}
	for _, id := range slices.Sorted(maps.Keys(r.rowPuts)) {
		r.putLocked(r.rowPuts[id])
		if _, failed := r.rowPuts[id]; failed {
			return
		}
	}
}

// putLocked writes ent's whole row. A failed or late write is logged and kept for a retry. The caller holds r.mu.
func (r *Router) putLocked(ent *entry) {
	if err := r.putRow(rowOf(ent)); err != nil {
		r.rowPuts[ent.row] = ent
		r.armRetryLocked()
		r.cfg.Logger.Error("write notice row", "key", ent.n.Key, "error", err)
		return
	}
	delete(r.rowPuts, ent.row)
}

// deleteLocked deletes the row with id, which belonged to the notice at key. A failed or late delete is logged and
// kept for a retry. The caller holds r.mu.
func (r *Router) deleteLocked(id int64, key notice.Key) {
	if err := r.deleteRow(id); err != nil {
		r.rowDeletes[id] = key
		r.armRetryLocked()
		r.cfg.Logger.Error("delete notice row", "key", key, "error", err)
		return
	}
	delete(r.rowDeletes, id)
}

// armRetryLocked arms the retry of the failed row writes RowRetry from now, unless one is armed or Close has begun. The
// retry runs retryLocked, which arms the next retry when a write still fails. The caller holds r.mu.
func (r *Router) armRetryLocked() {
	if r.rowRetry != nil || r.closed {
		return
	}
	r.rowRetry = r.cfg.After(RowRetry, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.rowRetry = nil
		if !r.closed {
			r.retryLocked()
		}
	})
}

// bounded runs one store write on parent under the store-call bound and returns its error. A write whose bound fires
// before it returns reads as failed, even when it succeeded, because it was late.
func (r *Router) bounded(parent context.Context, write func(context.Context) error) error {
	ctx, done := r.armed(parent)
	err := write(ctx)
	if done() {
		return fmt.Errorf("write outlived its %v deadline: %w", storeDeadline, context.DeadlineExceeded)
	}
	return err
}

// armed returns parent under the store-call bound: the bound cancels the returned context when it fires. The returned
// func ends the bound, cancels the context, and reports whether the bound fired first. A read ignores that report: a
// read the bound cancels fails as the store reports it.
func (r *Router) armed(parent context.Context) (context.Context, func() bool) {
	ctx, cancel := context.WithCancel(parent)
	stop := r.cfg.StoreAfter(storeDeadline, cancel)
	return ctx, func() bool {
		fired := !stop()
		cancel()
		return fired
	}
}

// dueIn is the unix millisecond d from now.
func (r *Router) dueIn(d time.Duration) int64 {
	return r.cfg.Now().Add(d).UnixMilli()
}

// rowOf is the whole row ent keeps.
func rowOf(ent *entry) store.NoticeRow {
	return store.NoticeRow{
		ID:          ent.row,
		Host:        ent.n.Key.Host,
		Pane:        ent.n.Key.Pane,
		Session:     ent.n.Key.Session,
		State:       ent.n.State,
		Time:        ent.at,
		Phase:       ent.phase,
		Due:         ent.due,
		DelayServed: ent.delayed,
		WatchLogged: ent.watchLogged,
		SourceKind:  ent.n.Source.Kind,
		Source:      ent.n.Source.Data,
		Silent:      ent.silent,
		AlertID:     ent.alertID,
	}
}
