package enginehost

import (
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/waittest"
)

// heldClear holds the first clear of a wait's reason that reads an awaiting reason (see Manager.clearHeld). The clear is held between its
// read and its write until open is called. reading closes once the clear has read the reason, and written closes once the clear has been
// stored.
type heldClear struct {
	reading chan struct{}
	written chan struct{}
	gate    chan struct{}
	open    func()
	once    sync.Once
}

// newHeldClear returns a heldClear whose first clear is held.
func newHeldClear() *heldClear {
	c := &heldClear{reading: make(chan struct{}), written: make(chan struct{}), gate: make(chan struct{})}
	c.open = sync.OnceFunc(func() { close(c.gate) })
	return c
}

// hold is the clearHeld of the manager under test. Only the first clear it is called for is held, and the clears after it pass with
// nothing held.
func (c *heldClear) hold(string) func() {
	first := false
	c.once.Do(func() { first = true })
	if !first {
		return func() {}
	}
	close(c.reading)
	<-c.gate
	return func() { close(c.written) }
}

// TestReadoptFreedLockSettleOrder forces the clear of a waiting reason to read the awaiting reason before the settle of the freed holder
// stores the session lost, and to store its clear after that write. The clear must not overwrite the settle's reason: the row stays lost
// with freedEngineReason while the resume is held, and the resume's launch clears the ended holder's directory once the resume is released.
// The settle is held back until the clear has read the reason, so no clock moves and nothing waits on one.
func TestReadoptFreedLockSettleOrder(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	id, _ := stallSession(t, rig, rig.manager(t, nil))
	pid := withholdOnRestart(t, rig, id)
	hold := newResumeHold(id)
	second := rig.holdingManager(t, hold)
	clearing := newHeldClear()
	second.clearHeld = clearing.hold
	t.Cleanup(clearing.open)
	reconcileUntilWait(t, rig, second)
	requireWaiting(t, second, id, false)
	waittest.Until(t, nil, "the awaiting reason of session "+id, func() bool {
		return IsAwaitingHolderReason(engineRowsOf(t, rig.s, id)[id].Reason)
	})

	// The adoption clears the reason only after it has begun to settle, and it cannot begin while the handoff is held. Holding the handoff
	// until the watch's clear has read the reason keeps the adoption's own clear behind that read.
	second.mu.Lock()
	ado := second.attachWaits[id]
	second.mu.Unlock()
	if ado == nil {
		t.Fatalf("session %s has no re-adoption waiting for its holder", id)
	}
	ado.handoff.Lock()
	unlock := sync.OnceFunc(ado.handoff.Unlock)
	defer unlock()

	endings := endingDeliveries(t, rig)
	endHolder(t, pid)
	<-clearing.reading
	unlock()
	awaitSettled(t, rig, id)
	clearing.open()
	<-clearing.written
	requireFreedEngine(t, rig, second, hold, id, pid, endings)
}
