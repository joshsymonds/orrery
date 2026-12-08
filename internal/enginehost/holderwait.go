package enginehost

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// unansweredAfter is how long the holder of an engine session may hold its session lock and withhold its answer to the re-adoption
// before the owner is told once, with Stop as what ends it. It is counted from the wait's start, on the manager's clock, as watchSilence
// counts a step's silence. The notice is a telling, not a verdict: nothing is ended or killed for the wait, and the wait goes on until the
// holder answers or the session ends.
const unansweredAfter = 10 * time.Minute

// awaitingReasonPrefix starts the reason a session whose re-adoption waits for its holder's answer records (see AwaitingHolderReason).
const awaitingReasonPrefix = "awaiting its holder's answer since "

// AwaitingHolderReason returns the reason a session records while its re-adoption waits for its holder's answer, since the time its
// wait began, in RFC 3339 UTC. The server lists it as the session's summary (see IsAwaitingHolderReason).
func AwaitingHolderReason(since time.Time) string {
	return awaitingReasonPrefix + since.UTC().Format(time.RFC3339)
}

// IsAwaitingHolderReason reports whether reason is one AwaitingHolderReason returns.
func IsAwaitingHolderReason(reason string) bool {
	return strings.HasPrefix(reason, awaitingReasonPrefix)
}

// HolderWait returns the attach wait of session id's holder as its process reports it, and the channel that closes at the next
// change in that wait. The process is the live session's, or the one of a re-adoption that waits for its holder's answer (see
// readoptHolder). A session with no process that reports a wait reads as attached, and its channel is nil.
func (m *Manager) HolderWait(id string) (hostexec.AttachWait, <-chan struct{}) {
	m.mu.Lock()
	live, waiting := m.sessions[id], m.attachWaits[id]
	var process holderhost.Process
	if live != nil {
		process = live.process
	}
	m.mu.Unlock()
	if live == nil && waiting != nil {
		return waiting.attachWait()
	}
	return processWait(process)
}

// holderWaiter is a StepAdopter that also reports the attach wait of a session's holder, as Manager does. A StepAdopter that
// is not one reports no wait to its steps.
type holderWaiter interface {
	HolderWait(id string) (hostexec.AttachWait, <-chan struct{})
}

// holderWaitOf returns the HolderWait of the adopter the Steps was readopted with, the reader a re-adopted step's run reads its
// holder's wait with, or nil when that adopter reports no wait.
func (s *Steps) holderWaitOf() func(id string) (hostexec.AttachWait, <-chan struct{}) {
	s.mu.Lock()
	adopter := s.adopter
	s.mu.Unlock()
	waiter, ok := adopter.(holderWaiter)
	if !ok {
		return nil
	}
	return waiter.HolderWait
}

// watchUnanswered arms the owner's notice of wait, the attach wait that ado's process reports, when ado re-adopts an engine session. The
// notice is due unansweredAfter from the wait's Since, on the manager's clock, and each wait is armed once. A wait that is over, since the
// holder answered, ends its notice. It does nothing for a step. The caller holds no lock.
func (m *Manager) watchUnanswered(ctx context.Context, ado *adoption, wait hostexec.AttachWait) {
	ado.mu.Lock()
	defer ado.mu.Unlock()
	if ado.row.Kind != store.KindEngine {
		return
	}
	if !wait.Waiting {
		ado.stopNoticeLocked()
		return
	}
	if ado.noticeOn && ado.noticeSince.Equal(wait.Since) {
		return
	}
	ado.stopNoticeLocked()
	since := wait.Since
	ado.noticeOn, ado.noticeSince = true, since
	ado.noticeStop = m.afterFunc(since.Add(unansweredAfter).Sub(m.now()), func() { m.tellUnanswered(ctx, ado, since) })
}

// tellUnanswered sends the owner the notice of the wait since, when that wait is still the one armed for ado and the session still waits
// on it. The wait is read as the manager reads it now: a holder that answered, a session that stopped or settled, and a manager that has
// closed send nothing.
func (m *Manager) tellUnanswered(ctx context.Context, ado *adoption, since time.Time) {
	ado.mu.Lock()
	armed := ado.noticeOn && ado.noticeSince.Equal(since)
	row := ado.row
	ado.mu.Unlock()
	if !armed {
		return
	}
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return
	}
	if wait, _ := m.HolderWait(row.ID); !wait.Waiting || !wait.Since.Equal(since) {
		return
	}
	m.notifyNotice(ctx, Notice{
		Session: row.ID, Dir: row.Dir, State: unansweredState(row), Body: unansweredBody(row, since),
	})
}

// liveDone returns the done channel of the live session that runs ado's process, which closes once that session's pump has ended, and
// nil when no live session runs that process. A re-adoption that settles with its process still live is watched until the session ends.
func (m *Manager) liveDone(ado *adoption) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	live := m.sessions[ado.id]
	if live == nil || live.process != ado.process {
		return nil
	}
	return live.done
}

// cancelNotice ends the notice of ado's current wait, if it is still armed (see watchWait).
func (ado *adoption) cancelNotice() {
	ado.mu.Lock()
	defer ado.mu.Unlock()
	ado.stopNoticeLocked()
}

// stopNoticeLocked ends the notice of the current wait of ado: its timer is stopped if it is still armed, and the wait is no longer armed,
// so a later wait is armed afresh. The caller holds ado.mu.
func (ado *adoption) stopNoticeLocked() {
	if ado.noticeStop != nil {
		ado.noticeStop()
	}
	ado.noticeStop = nil
	ado.noticeOn = false
}

// unansweredState is the state the owner's notice of an unanswered wait names: interrupted while the row's turn runs, as a turn the
// holder cannot be attached for is, and the row's own state otherwise.
func unansweredState(row store.EngineRow) string {
	if turnRunning(row) {
		return stateInterrupted
	}
	return row.State
}

// unansweredBody is the body of the owner's notice of a wait since its start: the session, its host, that its holder holds its session lock
// and has not answered since that start in RFC 3339 UTC, and that Stop ends it.
func unansweredBody(row store.EngineRow, since time.Time) string {
	return fmt.Sprintf(
		"Session %s on host %s: its holder holds its session lock and has not answered since %s. Stop ends it.",
		row.ID, row.Host, since.UTC().Format(time.RFC3339))
}
