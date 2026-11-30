package enginehost

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/joshsymonds/orrery/internal/store"
)

// hostAbsenceReason is the reason a session whose turn was running when its host went away is recorded interrupted
// with.
func hostAbsenceReason(host string) string {
	return fmt.Sprintf("the host %s went away during the turn", host)
}

// hostAbsenceClass is how a row whose turn its host's absence interrupted is told: interrupted, with the reason naming
// the host.
func hostAbsenceClass(host string) lossClass {
	return lossClass{state: stateInterrupted, reason: hostAbsenceReason(host)}
}

// resumedBodyOf is the body of the notice that tells the owner a loss, given by reason, was resumed in its place. It ends
// as resumedBody does.
func resumedBodyOf(reason string) string {
	return reason + "; resumed it"
}

// holdHostBack keeps row, the engine row of a session whose turn its host's absence interrupted, pending until the host
// reads reachable again. It watches place's host, so that the host's reach returning resumes row (see resumeHostBacks).
// changed is the channel of the Reach that read the host unreachable, which closes at the host's next change. The
// caller tells the owner of the interruption after this, so the watch is in place by the time the owner reads the
// notice.
func (m *Manager) holdHostBack(ctx context.Context, place placedHost, row store.EngineRow, changed <-chan struct{}) {
	m.mu.Lock()
	m.hostPending[row.ID] = row
	m.mu.Unlock()
	m.watchHost(ctx, place, changed)
}

// dropHostPending drops the session id from the rows pending on their host, so that no resume of it follows the host's
// return. An owner's Say calls it, so the owner's call is the one that acts on the row.
func (m *Manager) dropHostPending(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.hostPending, id)
}

// pendingOn returns the rows pending on held's host, in the order their session ids sort.
func (m *Manager) pendingOn(held placedHost) []store.EngineRow {
	m.mu.Lock()
	defer m.mu.Unlock()
	var rows []store.EngineRow
	for _, id := range slices.Sorted(maps.Keys(m.hostPending)) {
		if row := m.hostPending[id]; m.runsOn(row, held) {
			rows = append(rows, row)
		}
	}
	return rows
}

// resumeHostBacks resumes each row pending on held's host, once held's reach reads reachable again and its reconcile
// has run (see watchReach). Each row that is still pending is tried once.
func (m *Manager) resumeHostBacks(ctx context.Context, held placedHost) {
	for _, row := range m.pendingOn(held) {
		m.resumeHostBack(ctx, held, row, hostAbsenceClass(row.Host), true)
	}
}

// resumeAfterPump resumes row on place, a loss of class, once the pump of its session has ended, which closes done. Until
// then the session is still live, and a resume of it would reach the process that has ended. The wait ends too when the
// manager closes, so the owner is still told of the loss (see resumeHostBack), and Close waits for the resume (see
// resumes).
func (m *Manager) resumeAfterPump(
	ctx context.Context, done <-chan struct{}, place placedHost, row store.EngineRow, class lossClass,
) {
	defer m.resumes.Done()
	select {
	case <-done:
	case <-m.idleQuit:
	}
	m.resumeHostBack(ctx, place, row, class, false)
}

// resumeHostBack resumes row, an engine row whose turn was running when its session was lost, on place. class is how the
// loss is told: the state and reason a row held on its host is noticed with, or those of a lost row. A row that
// resumableOf refuses, since its session is quiet or, when it is not lost, its last prompt is resumePrompt already, is
// left as it is and no longer pending, and the owner is told of class unless told says the owner has been told already.
// Otherwise the resume sends resumePrompt, the row is no longer pending, and the owner is told the loss was resumed (see
// resumedBodyOf). A resume that fails leaves the row interrupted, naming its host, and held pending on the host, so that
// the host's reach returning resumes it again: a resume refused because the host still does not answer is one such. A row
// that is already pending stays pending, and its notice stands. A resume whose spawn or send fails records the session
// failed and notifies that failure itself, so the row is no longer pending and no notice follows it.
func (m *Manager) resumeHostBack(
	ctx context.Context, place placedHost, row store.EngineRow, class lossClass, told bool,
) {
	if !m.resumableOf(ctx, row, class) {
		m.dropHostPending(row.ID)
		if !told {
			m.notify(ctx, row.ID, row.Dir, class.state, class.reason)
		}
		return
	}
	m.markResumed(row.ID)
	err := m.sayPrompt(ctx, SayRequest{ID: row.ID, Text: resumePrompt})
	if err == nil {
		m.dropHostPending(row.ID)
		m.wakeCron(row.ID)
		m.wakeEvent()
		m.notify(ctx, row.ID, row.Dir, class.state, resumedBodyOf(class.reason))
		return
	}
	m.logger.WarnContext(ctx, "resume session interrupted by its host", "session", row.ID, "err", err)
	after, readErr := m.engineRow(ctx, row.ID)
	if readErr != nil {
		m.logger.WarnContext(ctx, "read session after resume", "session", row.ID, "err", readErr)
	}
	if readErr == nil && after.State == stateFailed {
		m.dropHostPending(row.ID)
		return
	}
	m.mu.Lock()
	_, pending := m.hostPending[row.ID]
	m.mu.Unlock()
	if pending {
		// The row is still pending on its host, and the interruption's notice stands.
		return
	}
	if class.state != stateInterrupted {
		m.recordHostAbsence(ctx, row)
	}
	_, changed := place.host.Reach()
	m.holdHostBack(ctx, place, row, changed)
	m.notify(ctx, row.ID, row.Dir, stateInterrupted, hostAbsenceReason(row.Host))
}

// recordHostAbsence records row, a lost row whose resume its host's absence refused, as interrupted with the reason that
// names its host. A failed write is logged, and the row is held on its host all the same.
func (m *Manager) recordHostAbsence(ctx context.Context, row store.EngineRow) {
	interrupted := stateInterrupted
	question := ""
	reason := hostAbsenceReason(row.Host)
	err := m.writer.Commit(ctx, row.ID, store.EngineSet{ID: row.ID,
		Changes: store.EngineChanges{State: &interrupted, Question: &question, Reason: &reason}})
	if err != nil {
		m.logger.WarnContext(ctx, "record session interrupted by its host", "session", row.ID, "err", err)
	}
}
