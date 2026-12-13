package enginehost

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// exitStream separates the exit notice from the closing of its stream.
type exitStream struct {
	session.Driver
	lines chan session.Line
}

func (s *exitStream) Lines() <-chan session.Line { return s.lines }

func TestGoneHolderStopsTakingPromptsBeforeStreamClose(t *testing.T) {
	t.Parallel()
	rig := newRecordingRig(t)
	m := rig.manager
	if err := rig.store.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: chosenID, Dir: "/work", State: "done"},
		store.EngineLaunch{ID: chosenID},
	}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	live := readoptLive(t, &fakeProcess{})
	stream := &exitStream{Driver: live.sess.Driver, lines: make(chan session.Line)}
	live.sess.Driver = stream
	live.done = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	live.cancel = cancel
	m.sessions[live.id] = live
	m.pumps.Add(1)
	go m.pump(ctx, live, newRecorder(live.id), "")
	stream.lines <- session.Line{Events: []session.Event{session.Exited{ExitErr: holder.ErrGone}}}
	<-rig.applier.notify
	// The writer has seen the exit. Wait for the commit, but keep the pump in its read loop.
	live.order.Lock()
	row, err := rig.store.EngineSession(t.Context(), live.id)
	live.order.Unlock()
	if err != nil || row.Tracked || row.State != "done" {
		t.Errorf("exit row: %v, %v", row, err)
	}
	if slices.Contains(m.Live(), live.id) || m.isLive(live) {
		t.Error("gone holder still accepts prompts after committing its exit")
	}
	if !m.pumping(live.id) {
		t.Error("reconcile lost the pump before the stream closed")
	}
	close(stream.lines)
	<-live.done
	if m.pumping(live.id) {
		t.Error("stopping entry survived the pump")
	}
}

// lossGate is an Applier over inner that holds the first batch that records a session lost: held closes once the writer has
// handed it that batch, and the batch is applied only once free is called. A test uses it to stand at the point where a
// pump has queued its session's exit and the store does not hold it yet.
type lossGate struct {
	inner   Applier
	held    chan struct{}
	release chan struct{}
	free    func()
	hold    sync.Once
}

// newLossGate returns a lossGate over inner that holds nothing yet.
func newLossGate(inner Applier) *lossGate {
	gate := &lossGate{inner: inner, held: make(chan struct{}), release: make(chan struct{})}
	gate.free = sync.OnceFunc(func() { close(gate.release) })
	return gate
}

// ApplyEngine applies ops to the inner Applier, after free when ops record a session lost.
func (g *lossGate) ApplyEngine(ctx context.Context, ops []store.EngineOp, now time.Time) error {
	if slices.ContainsFunc(ops, recordsLost) {
		g.hold.Do(func() { close(g.held) })
		<-g.release
	}
	return g.inner.ApplyEngine(ctx, ops, now)
}

// recordsLost reports whether op sets a session's state to lost.
func recordsLost(op store.EngineOp) bool {
	set, ok := op.(store.EngineSet)
	return ok && set.Changes.State != nil && *set.Changes.State == stateLost
}

// reconcileBeforeResume runs m.Reconcile, and returns once it has returned nil. It fails when the resume of hold's session is
// reached first: the resume is made once the session's pump has ended, and the test calls this only while the store has not
// stored the session's loss, so a resume reached here is a pump that ended before its exit was stored.
func reconcileBeforeResume(t *testing.T, m *Manager, hold *resumeHold) {
	t.Helper()
	reconciled := make(chan error, 1)
	go func() { reconciled <- m.Reconcile(t.Context()) }()
	select {
	case err := <-reconciled:
		if err != nil {
			t.Fatalf("Reconcile while the store has not stored the loss: %v", err)
		}
	case <-hold.reached:
		t.Fatalf("the pump of session %s ended before the store held its loss", hold.id)
	}
}

// TestPumpStoresExitBeforeItEnds checks that a session stays with its pump until the store holds what its exit recorded.
// A session with no pump is settled from its stored row, so a pump that ended with its exit only queued left Reconcile a
// row that still read working: Reconcile recorded it interrupted over the loss and resumed it, beside the resume of the
// loss. Here the store is held at the write of the loss of a session whose holder ended with no exit record. While it is
// held, Reconcile leaves the session to its pump, the row is unchanged, and no resume is reached. Once the store takes the
// write, the session settles lost and is resumed once, as TestReadoptClearsFreedHolder checks without the hold.
func TestPumpStoresExitBeforeItEnds(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	freed := endStalledHolder(t, rig)
	before := engineRowsOf(t, rig.s, freed.id)

	gate := newLossGate(rig.s)
	gated := rig
	gated.writer = NewWriter(WriterConfig{Applier: gate})
	startRun(t, gated.writer)
	hold := newResumeHold(freed.id)
	second := gated.holdingManager(t, hold)
	// The gate is freed before the manager closes and the writer stops, since both wait for the held write.
	t.Cleanup(gate.free)

	reconcileBeforeResume(t, second, hold)
	<-gate.held
	// The pump has queued the loss, and the store does not hold it. A pass over the sessions now finds the session with its
	// pump, and settles nothing.
	reconcileBeforeResume(t, second, hold)
	if !second.pumping(freed.id) {
		t.Fatalf("session %s has no pump while the store has not stored its loss", freed.id)
	}
	requireRows(t, before, engineRowsOf(t, rig.s, freed.id))

	gate.free()
	requireFreedEngine(t, rig, second, hold, freed.id, freed.pid, freed.endings)
	sayAgain(t, rig, second, absenceSession{id: freed.id, dir: freed.dir})
}
