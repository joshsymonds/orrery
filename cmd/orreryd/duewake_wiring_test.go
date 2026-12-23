package main

import (
	"log/slog"
	"sync/atomic"
	"testing"
)

// dueWakeWiringRecorder is the due wake a test gives the due relay. It counts each wake.
type dueWakeWiringRecorder struct {
	wakes atomic.Int64
}

// wake is the due wake: it counts one.
func (r *dueWakeWiringRecorder) wake() {
	r.wakes.Add(1)
}

// requireDueWakeWiringCount fails the test unless the recorder has counted want wakes.
func requireDueWakeWiringCount(t *testing.T, rec *dueWakeWiringRecorder, want int64) {
	t.Helper()
	if got := rec.wakes.Load(); got != want {
		t.Fatalf("due wakes = %d, want %d", got, want)
	}
}

// TestOrrerydDueDeadlineWakes checks that the steps' Stored, which can move a due row, wakes the due pass once the relay
// is set. Before the relay is set, it does nothing and does not block.
func TestOrrerydDueDeadlineWakes(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.DiscardHandler)
	st, _ := openSessionStore(t)
	host := newSessionHost(logger)
	host.newCallerEvents(st, options{}, logger)

	host.stepStored()

	var rec dueWakeWiringRecorder
	host.dueWake.set(rec.wake)
	requireDueWakeWiringCount(t, &rec, 0)
	host.stepStored()
	requireDueWakeWiringCount(t, &rec, 1)
}
