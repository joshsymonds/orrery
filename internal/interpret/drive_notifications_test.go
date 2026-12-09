package interpret

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// driveSeen is one drive event a listener was told, with the call the store held for it when the event came: the call
// under way at a start, and the call's outcome at an end. found and err are what reading the store returned.
type driveSeen struct {
	event DriveEvent
	call  store.HostCall
	found bool
	err   error
}

// driveListener is the Config.Drives of the notification tests. Each event it is told reads the store, as a listener
// does, and records what it read. The end of a drive is told from the drive's goroutine, so it locks.
type driveListener struct {
	store *store.Store
	mu    sync.Mutex
	seen  []driveSeen
}

// tell records ev with the call the store holds for it.
func (l *driveListener) tell(ev DriveEvent) {
	call, found, err := l.store.HostCall(context.Background(), ev.Epic, ev.Seq)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, driveSeen{event: ev, call: call, found: found, err: err})
}

// events returns what the listener was told, in the order it was told.
func (l *driveListener) events() []driveSeen {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.seen)
}

// newNotifyRunner returns a Runner over s on the local host, with the fakes the drive tests use, whose Config.Drives is
// drives.
func newNotifyRunner(s *store.Store, drives func(DriveEvent)) *Runner {
	return New(Config{
		Store: s, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Checks: &driveChecks{store: s},
		Getenv: func(string) string { return "" }, Now: runClock, Drives: drives,
	})
}

// TestDriveNotificationsStartThenEnd: a drive's listener is told of its start while its call is stored under way, and of
// its end once the call's outcome is stored, each once and in that order.
func TestDriveNotificationsStartThenEnd(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, base := nodeRepo(t)
	s, _ := openNodeStore(t)
	createDriveEpic(t, s, driveFlowB, "", repo, base)
	listener := &driveListener{store: s}
	runner := newNotifyRunner(s, listener.tell)

	runner.Pass(ctx)
	waitDrives(runner)

	seen := listener.events()
	if len(seen) != 2 {
		t.Fatalf("the listener was told %d events, want its start and its end: %+v", len(seen), seen)
	}
	start, end := seen[0], seen[1]
	for _, got := range seen {
		if got.err != nil || !got.found {
			t.Fatalf("read the stored call of event %+v: found %t, err %v", got.event, got.found, got.err)
		}
	}
	if start.event.Ended || start.event.Epic != driveFlowB || start.event.Call == "" {
		t.Errorf("first event = %+v, want the start of a call of %s", start.event, driveFlowB)
	}
	if want := (DriveEvent{Epic: driveFlowB, Call: start.event.Call, Seq: start.event.Seq, Ended: true}); end.event != want {
		t.Errorf("second event = %+v, want the end of the call the start named: %+v", end.event, want)
	}
	if start.call.Outcome != "" {
		t.Errorf("the stored call at the start has outcome %q, want it under way", start.call.Outcome)
	}
	if end.call.Outcome != store.HostCallDone {
		t.Errorf("the stored call at the end has outcome %q, want %q", end.call.Outcome, store.HostCallDone)
	}
}

// TestDriveNotificationsUnsetChangesNothing: with no listener a drive stores its call, ends it done and wakes its epic,
// as it does when Config.Drives is set.
func TestDriveNotificationsUnsetChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, base := nodeRepo(t)
	s, _ := openNodeStore(t)
	createDriveEpic(t, s, driveFlowB, "", repo, base)
	runner := newNotifyRunner(s, nil)

	runner.Pass(ctx)
	waitDrives(runner)

	call, found, err := s.HostCall(ctx, driveFlowB, 1)
	if err != nil || !found {
		t.Fatalf("read the call of the drive: found %t, err %v", found, err)
	}
	if call.Outcome != store.HostCallDone {
		t.Errorf("the call ended %q, want %q", call.Outcome, store.HostCallDone)
	}
	open, err := s.OpenHostCalls(ctx)
	if err != nil {
		t.Fatalf("list open host calls: %v", err)
	}
	if len(open) != 0 {
		t.Errorf("open host calls = %+v, want the drive's call ended", open)
	}
	if woken := runner.takeWoken(); !slices.Contains(woken, driveFlowB) {
		t.Errorf("woken epics = %v, want %s woken by its drive's end", woken, driveFlowB)
	}
}
