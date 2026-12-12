package enginehost

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
)

// drain settles the row of a session whose holder on row's host has ended, then reconciles the row through
// reconcileRow. A host that keeps its holders' spools on this machine (see spoolHost) is read here: the host's
// StopOrphan first stops a child that still runs, a failure is logged and the drain goes on, and the holder's spool is
// recorded. The stdout from row's replay-from to its consumed offset was recorded already, so it is replayed with
// nothing stored. Each later line is recorded as the pump records it, so each is stored once. The session is not
// registered live. Its exit is recorded only when the holder wrote an exit record whose reason is exited, the child
// ending on its own. Any other exit, or none, records nothing for the session's end, since the child was stopped,
// idled, or ended with no record of why. Any other host's holder is not read: its follow pushed every line the holder
// spooled before it settled, so the pump has recorded them, and the row is settled from that (see settleEnded). A host
// that no longer lists the holder has none to settle from, so the row is recorded lost, as goneClass says, and the loss is
// told (see tellLost). A host whose
// listing fails has given no word either way, so the row is not settled, and the error says so: no row of a holder its
// host does not have ends done. A row whose host names no host this controller runs sessions on is not drained, and the
// error says so.
func (m *Manager) drain(ctx context.Context, row store.EngineRow) error {
	place, err := m.hostOf(row)
	if err != nil {
		return err
	}
	// The record path runs to the end of the spool. A canceled ctx would fail a write, and the holder would then be
	// cleared with lines unrecorded. The spool is finite, so the drain still ends.
	recordCtx := context.WithoutCancel(ctx)
	spool, ok := place.host.(spoolHost)
	if !ok {
		absent, listErr := m.holderAbsent(recordCtx, place, row.ID)
		if listErr != nil {
			return fmt.Errorf("settle session %s: %w", row.ID, listErr)
		}
		if absent {
			class := goneClass(row)
			if lostErr := m.writeLost(recordCtx, row, class); lostErr != nil {
				return lostErr
			}
			m.tellLost(ctx, row, class)
			return nil
		}
		return m.settleEnded(recordCtx, place.host, row.ID)
	}
	stopCtx, cancel := context.WithTimeout(ctx, holderStopWait)
	defer cancel()
	if err = place.host.StopOrphan(stopCtx, row.ID); err != nil {
		m.logger.WarnContext(ctx, "stop orphan of session", "session", row.ID, "err", err)
	}
	gone, err := spool.OpenGone(recordCtx, row.ID, row.ReplayFrom)
	if err != nil {
		return fmt.Errorf("open holder of session %s: %w", row.ID, err)
	}
	sess, lines, err := session.Readopt(recordCtx, gone,
		session.ReadoptOptions{From: row.ReplayFrom, Consumed: row.Consumed})
	if err != nil {
		return fmt.Errorf("replay drained session %s: %w", row.ID, err)
	}
	live := &liveSession{id: row.ID, dir: row.Dir, sess: sess, requests: map[string]struct{}{}}
	if exit, found := gone.Exit(); !found || exit.Reason != holder.ReasonExited {
		live.closing = true
	}
	rec := newRecorder(row.ID)
	rec.claudeSession = row.ClaudeSession
	reply, err := m.replayCalls(recordCtx, live, rec, row.ID, lines)
	if err != nil {
		return errors.Join(fmt.Errorf("replay drained session %s: %w", row.ID, err), sess.Detach())
	}
	for line := range sess.Lines() {
		reply = m.recordLine(recordCtx, live, rec, line, reply)
	}
	return m.settleEnded(recordCtx, place.host, row.ID)
}

// settleEnded settles the row of session id on host once its holder has ended and every line of it is recorded. The drain
// changed the row, so it settles the row as the drain left it, not as the caller read it. The lines' ops may still be queued,
// so a commit of the unfinished-text clear, which reconcileRow writes too, waits until the writer has stored them: it stores
// its queue in order. reconcileRow then settles the row and clears the holder directory on host.
func (m *Manager) settleEnded(ctx context.Context, host holderhost.Host, id string) error {
	if err := m.writer.Commit(ctx, id, store.EngineTextClear{ID: id}); err != nil {
		return fmt.Errorf("store drained session %s: %w", id, err)
	}
	fresh, err := m.engineRow(ctx, id)
	if err != nil {
		return err
	}
	return m.reconcileRow(ctx, host, fresh)
}
