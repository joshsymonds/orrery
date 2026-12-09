package enginehost

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
)

// The names the no-exit-record tests give the controller, which runs the sessions on its own Local, and the remote host
// the other sessions run on.
const (
	noExitController = "controller"
	noExitFar        = "far"
)

// noExitHost is the holderhost.Host of host noExitFar in these tests. An exit reads only the host's reach, so Reach is
// the one method it answers. The Host it embeds is nil, so a call to any other method panics.
type noExitHost struct {
	holderhost.Host
	reachable bool
}

// Reach reports the reachability the test set. The channel is nil, since nothing waits on a change of it.
func (h noExitHost) Reach() (bool, <-chan struct{}) {
	return h.reachable, nil
}

// applyResult is one batch the writer handed the store, and the error the store returned for it.
type applyResult struct {
	ops []store.EngineOp
	err error
}

// noExitApplier applies the writer's batches to its store. It signals each batch once the store has applied it, so a
// test waits on that signal rather than on a clock.
type noExitApplier struct {
	store   *store.Store
	mu      sync.Mutex
	results []applyResult
	signal  chan struct{}
}

// ApplyEngine applies ops to the store, records the batch with the store's error, and signals the batch.
func (a *noExitApplier) ApplyEngine(ctx context.Context, ops []store.EngineOp, now time.Time) error {
	err := a.store.ApplyEngine(ctx, ops, now)
	a.mu.Lock()
	a.results = append(a.results, applyResult{ops: ops, err: err})
	a.mu.Unlock()
	select {
	case a.signal <- struct{}{}:
	default:
	}
	return err
}

// waitApplied waits until the store has applied a batch with an op that ok accepts, and returns that batch. It fails at
// once when the store refused a batch first. It waits on the applier's signal, so it has no deadline of its own: the
// test binary's timeout ends a wait that never ends.
func waitApplied(t *testing.T, a *noExitApplier, what string, ok func(store.EngineOp) bool) []store.EngineOp {
	t.Helper()
	for {
		a.mu.Lock()
		for _, result := range a.results {
			if result.err != nil {
				a.mu.Unlock()
				t.Fatalf("store refused the writes for %s: %v", what, result.err)
			}
			if slices.ContainsFunc(result.ops, ok) {
				a.mu.Unlock()
				return result.ops
			}
		}
		a.mu.Unlock()
		<-a.signal
	}
}

// noExitRig is a manager named noExitController whose remote host noExitFar reads reachable as the test says. Its
// writer applies to store, and the notices it sends go to sink.
type noExitRig struct {
	manager *Manager
	applier *noExitApplier
	store   *store.Store
	path    string
	sink    *fakeSink
}

// newNoExitRig returns a rig whose manager runs the fake claude, with host noExitFar reachable or not.
func newNoExitRig(t *testing.T, farReachable bool) noExitRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	s, path := openStore(t)
	applier := &noExitApplier{store: s, signal: make(chan struct{}, 1)}
	writer := NewWriter(WriterConfig{Applier: applier})
	startRun(t, writer)
	sink := &fakeSink{}
	m := newHostedManager(t, Config{
		Shell:    sh,
		Claude:   fakeClaudePath(t),
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		HostName: noExitController,
		Hosts:    map[string]holderhost.Host{noExitFar: noExitHost{reachable: farReachable}},
		Writer:   writer,
		Now:      fixedClock,
		Notifier: sink,
		Store:    s,
	})
	t.Cleanup(m.Close)
	return noExitRig{manager: m, applier: applier, store: s, path: path, sink: sink}
}

// addNoExitRow adds the engine row of chosenID in dir on host, working, as a launch leaves it.
func addNoExitRow(t *testing.T, rig noExitRig, host, dir string) {
	t.Helper()
	ops := []store.EngineOp{
		store.EngineAdd{ID: chosenID, Dir: dir, State: "working", Host: host},
		store.EngineLaunch{ID: chosenID},
	}
	if err := rig.store.ApplyEngine(t.Context(), ops, fixedClock()); err != nil {
		t.Fatalf("add session %s: %v", chosenID, err)
	}
}

// endWith ends the process of live, the session of chosenID, with the exit error err and the stderr stderr. The line is
// the one a session sends when its process ends, and the pump records it as recordLine does.
func endWith(t *testing.T, rig noExitRig, live *liveSession, err error, stderr string) {
	t.Helper()
	exit := session.Line{Events: []session.Event{session.Exited{ExitErr: err, Stderr: stderr}}}
	rig.manager.recordLine(t.Context(), live, newRecorder(chosenID), exit, "")
}

// waitEnded waits until the store has applied the exit of chosenID, and fails unless the exit put the row in state with
// reason. Every exit writes the removal of the row's unstarted prompts, so the batch that holds the exit is the one
// that holds that removal.
func waitEnded(t *testing.T, rig noExitRig, state, reason string) {
	t.Helper()
	batch := waitApplied(t, rig.applier, "the exit of "+chosenID, func(op store.EngineOp) bool {
		_, ok := op.(store.EngineUnstartedDiscard)
		return ok
	})
	var got store.EngineChanges
	for _, op := range batch {
		if set, ok := op.(store.EngineSet); ok && set.Changes.State != nil {
			got = set.Changes
		}
	}
	gotState, gotReason := derefString(got.State), derefString(got.Reason)
	if gotState != state || gotReason != reason {
		t.Fatalf("exit of %s set state %q reason %q, want %q %q", chosenID, gotState, gotReason, state, reason)
	}
	if h := historyOf(t, rig.path, chosenID); h.State != state || h.Reason != reason {
		t.Fatalf("row of %s = state %q reason %q, want %q %q", chosenID, h.State, h.Reason, state, reason)
	}
}

// derefString returns the string p points to, or "" when p is nil.
func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// onlyNotice fails unless the owner was sent exactly one notice, of chosenID in dir, in state with body.
func onlyNotice(t *testing.T, sink *fakeSink, dir, state, body string) {
	t.Helper()
	want := Notice{Session: chosenID, Dir: dir, State: state, Body: body}
	if got := sink.got(); !reflect.DeepEqual(got, []Notice{want}) {
		t.Fatalf("notices = %+v, want exactly %+v", got, want)
	}
}

// TestAbsenceEndsNothingNoRecordIsLost has a remote session's holder end with no exit record, on a host that reads
// unreachable and on one that reads reachable. Either way the holder's loss is recorded lost with the reason that names
// the host, the owner is told once, and the session is never interrupted: the host's absence ends nothing.
func TestAbsenceEndsNothingNoRecordIsLost(t *testing.T) {
	t.Parallel()
	const reason = "its holder ended with no exit record on far"
	for _, tc := range []struct {
		name      string
		reachable bool
	}{
		{name: "host unreachable", reachable: false},
		{name: "host reachable", reachable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newNoExitRig(t, tc.reachable)
			dir := t.TempDir()
			addNoExitRow(t, rig, noExitFar, dir)
			live := readoptLive(t, &fakeProcess{})
			live.dir = dir

			endWith(t, rig, live, &holder.NoExitRecordError{Host: noExitFar}, "")

			waitEnded(t, rig, "lost", reason)
			onlyNotice(t, rig.sink, dir, "lost", reason)
			if appliedState(rig.applier, "interrupted") {
				t.Fatalf("session %s was set interrupted, want it kept lost", chosenID)
			}
		})
	}
}

// appliedState reports whether a batch the writer has applied sets a row to state.
func appliedState(a *noExitApplier, state string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, result := range a.results {
		for _, op := range result.ops {
			if set, ok := op.(store.EngineSet); ok && derefString(set.Changes.State) == state {
				return true
			}
		}
	}
	return false
}

func TestNoExitRecordInterruptsLostHostUp(t *testing.T) {
	t.Parallel()
	rig := newNoExitRig(t, true)
	dir := t.TempDir()
	addNoExitRow(t, rig, noExitFar, dir)
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir

	endWith(t, rig, live, &holder.NoExitRecordError{Host: noExitFar}, "")

	const reason = "its holder ended with no exit record on far"
	waitEnded(t, rig, "lost", reason)
	onlyNotice(t, rig.sink, dir, "lost", reason)
}

func TestNoExitRecordInterruptsFailedRecordStaysFailed(t *testing.T) {
	t.Parallel()
	rig := newNoExitRig(t, true)
	dir := t.TempDir()
	addNoExitRow(t, rig, noExitController, dir)
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir

	endWith(t, rig, live, errors.New("exit status 1"), "boom\n")

	const reason = "exit status 1: boom"
	waitEnded(t, rig, "failed", reason)
	onlyNotice(t, rig.sink, dir, "failed", reason)
}

func TestNoExitRecordInterruptsStepObserver(t *testing.T) {
	t.Parallel()
	rig := newNoExitRig(t, true)
	dir := t.TempDir()
	addNoExitRow(t, rig, noExitFar, dir)
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir
	observer := &stepObserver{}
	live.step = true
	live.observer = observer

	endWith(t, rig, live, &holder.NoExitRecordError{Host: noExitFar}, "")

	const reason = "its holder ended with no exit record on far"
	waitEnded(t, rig, "lost", reason)
	observer.mu.Lock()
	exits := slices.Clone(observer.exits)
	observer.mu.Unlock()
	if want := []string{reason}; !slices.Equal(exits, want) {
		t.Fatalf("step observer exits = %q, want %q", exits, want)
	}
	if got := rig.sink.got(); len(got) != 0 {
		t.Fatalf("notices of a step's loss = %+v, want none", got)
	}
}

func TestNoExitRecordInterruptsResumeLost(t *testing.T) {
	t.Parallel()
	rig := newNoExitRig(t, true)
	dir := t.TempDir()
	addNoExitRow(t, rig, noExitController, dir)
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir
	// The session reports the Claude session it runs before its process ends, so the lost row can be resumed.
	started := session.Line{Events: []session.Event{session.Started{SessionID: "session_1"}}}
	rig.manager.recordLine(t.Context(), live, newRecorder(chosenID), started, "")

	endWith(t, rig, live, &holder.NoExitRecordError{Host: noExitController}, "")
	waitEnded(t, rig, "lost", "its holder ended with no exit record on controller")

	if err := rig.manager.Resume(t.Context(), chosenID); err != nil {
		t.Fatalf("Resume of a lost session: %v", err)
	}
	waitApplied(t, rig.applier, "the resume prompt", func(op store.EngineOp) bool {
		prompt, ok := op.(store.EnginePrompt)
		return ok && prompt.ID == chosenID && prompt.Text == resumePrompt
	})
}
