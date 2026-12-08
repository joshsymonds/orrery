package enginehost

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// waitProcess is a followed holder's process as far as its attach wait goes: it reports the wait the test sets, and the answer ends
// it. The methods it does not define are the holderhost.Process it embeds, which the wait never calls.
type waitProcess struct {
	holderhost.Process
	wait    hostexec.AttachWait
	changed chan struct{}
}

// AttachWait reports the wait as it stands, with the channel that closes at its next change while it waits.
func (p *waitProcess) AttachWait() (hostexec.AttachWait, <-chan struct{}) {
	if !p.wait.Waiting {
		return p.wait, nil
	}
	return p.wait, p.changed
}

// answer ends the wait, as the holder answers its attach.
func (p *waitProcess) answer() {
	p.wait = hostexec.AttachWait{}
	close(p.changed)
}

// requireReasonOf fails unless the reason of session id on s is want.
func requireReasonOf(t *testing.T, s *store.Store, id, want string) {
	t.Helper()
	if got := engineRowsOf(t, s, id)[id].Reason; got != want {
		t.Fatalf("reason of session %s = %q, want %q", id, got, want)
	}
}

// TestWaitReasonNeverOutlivesAnswer checks that the reason of a session's attach wait is gone once its holder has answered. The wait is
// recorded; the holder answers; the re-adoption's attach clears the reason before it registers the session, so the session is never
// live with the reason on its row. A recording that read the wait before the answer and runs after the attach stores nothing.
func TestWaitReasonNeverOutlivesAnswer(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	const id = "waitreason-session"
	added := store.EngineAdd{ID: id, Dir: "/work", State: "working"}
	if err := s.ApplyEngine(t.Context(), []store.EngineOp{added}, fixedClock()); err != nil {
		t.Fatalf("store the session: %v", err)
	}
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	m := newReconcileManager(t, s, writer, &fakeSink{})
	ado, ctx := newAdoption(t.Context(), store.EngineRow{ID: id})
	since := time.Date(2023, 11, 14, 22, 13, 20, 0, time.UTC)
	process := &waitProcess{wait: hostexec.AttachWait{Waiting: true, Since: since}, changed: make(chan struct{})}
	ado.process = process

	m.recordWait(ctx, ado)
	requireReasonOf(t, s, id, AwaitingHolderReason(since))

	process.answer()
	if err := m.awaitAttached(ctx, ado, process); err != nil {
		t.Fatalf("awaitAttached after the holder answered: %v", err)
	}
	requireReasonOf(t, s, id, "")

	m.recordWait(ctx, ado)
	requireReasonOf(t, s, id, "")
}
