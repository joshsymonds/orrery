package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// told is one log of the calls of several epics-changed listeners, so a test sees each call and the order it ran in.
type told struct {
	mu    sync.Mutex
	calls []string
}

// listener returns a listener that logs name and the epics it is told, as "name epic,epic".
func (t *told) listener(name string) func(epics []string) {
	return func(epics []string) {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.calls = append(t.calls, name+" "+strings.Join(epics, ","))
	}
}

// take returns the calls logged since the last take.
func (t *told) take() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	calls := t.calls
	t.calls = nil
	return calls
}

// TestEpicsChangedListenersEachToldOncePerCommit: two listeners are each told once, in the order they were added, with
// the moved epics, of one write that moves a revision. A write that rolls back tells neither.
func TestEpicsChangedListenersEachToldOncePerCommit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	createRevisionEpics(t, s, "repo/a", "repo/b")
	log := &told{}
	s.ListenEpicsChanged(log.listener("first"))
	s.ListenEpicsChanged(log.listener("second"))

	if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := park(ctx, queries, "repo/b", "one"); err != nil {
			return err
		}
		return park(ctx, queries, "repo/a", "one")
	}); err != nil {
		t.Fatalf("write of two epics: %v", err)
	}
	want := []string{"first repo/a,repo/b", "second repo/a,repo/b"}
	if got := log.take(); !slices.Equal(got, want) {
		t.Errorf("listener calls after a write of two epics = %q, want %q", got, want)
	}

	refused := errors.New("synthetic refusal")
	if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := park(ctx, queries, "repo/a", "rolled back"); err != nil {
			return err
		}
		return refused
	}); !errors.Is(err, refused) {
		t.Fatalf("rolled back write = %v, want the refusal", err)
	}
	if got := log.take(); len(got) != 0 {
		t.Errorf("listener calls after a rolled back write = %q, want none", got)
	}
}

// TestEpicsChangedListenersStopEndsOne: after one listener's stop, which may be called more than once, the other is
// still told of a write that moves an epic, and the stopped one is not.
func TestEpicsChangedListenersStopEndsOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	createRevisionEpics(t, s, "repo/a")
	log := &told{}
	stop := s.ListenEpicsChanged(log.listener("stopped"))
	s.ListenEpicsChanged(log.listener("kept"))
	stop()
	stop()

	if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		return park(ctx, queries, "repo/a", "after the stop")
	}); err != nil {
		t.Fatalf("write after the stop: %v", err)
	}
	got, want := log.take(), []string{"kept repo/a"}
	if !slices.Equal(got, want) {
		t.Errorf("listener calls after one listener's stop = %q, want %q", got, want)
	}
}

// TestEpicsChangedListenersUnsetChangesNothing: a store with no listener added still commits a write that moves an
// epic, and the epic's revision moves by one. A store whose only listener was added and then stopped does the same,
// and the stopped listener is not called.
func TestEpicsChangedListenersUnsetChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	createRevisionEpics(t, s, "repo/a")
	start := epicRevision(t, s, "repo/a")
	if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		return park(ctx, queries, "repo/a", "no listener")
	}); err != nil {
		t.Fatalf("write with no listener: %v", err)
	}
	if got := epicRevision(t, s, "repo/a"); got != start+1 {
		t.Errorf("revision after a write with no listener = %d, want %d", got, start+1)
	}

	log := &told{}
	stop := s.ListenEpicsChanged(log.listener("stopped"))
	stop()
	if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		return park(ctx, queries, "repo/a", "after the stop")
	}); err != nil {
		t.Fatalf("write after the only listener's stop: %v", err)
	}
	if got := epicRevision(t, s, "repo/a"); got != start+2 {
		t.Errorf("revision after a write once the only listener is stopped = %d, want %d", got, start+2)
	}
	if got := log.take(); len(got) != 0 {
		t.Errorf("stopped listener calls = %q, want none", got)
	}
}
