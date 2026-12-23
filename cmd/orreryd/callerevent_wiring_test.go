package main

import (
	"log/slog"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic values only. The steps and their caller are invented.
const (
	callerEventStep   = "caller-wiring-step"
	callerEventLater  = "caller-wiring-later-step"
	callerEventCaller = "caller-wiring-step-caller"
	callerEventStamp  = int64(1_700_000_000)
)

// TestStepEndPushWiringNoTicker checks that a --sessions orreryd delivers a seeded step end from its start pass, and a
// step end stored after the start only once the host's caller-event delivery is woken. The synthetic steps end under a
// caller of kind step, which receives nothing and is marked. The pass-count seam shows that no pass runs between the
// start and the wake, and options has no tick seam.
func TestStepEndPushWiringNoTicker(t *testing.T) {
	st, getenv := openCallerWiringStore(t)
	addStepSession(t, st, callerEventCaller)
	endWiringStep(t, st, callerEventStep, "all green")

	passed := make(chan struct{}, 16)
	host := startCallerWiringHost(t, st, getenv, passed)
	awaitCallerRound(passed)
	if !markedIn(t, st, "step:"+callerEventStep) {
		t.Fatalf("seeded step end not delivered by the start pass")
	}

	// EndWork signals the store hook synchronously on commit. Count that wake without forwarding it until we have
	// checked the committed end, so the negative assertions cannot race the round the write normally starts.
	var wakes atomic.Int32
	st.OnCallerEvent(func() { wakes.Add(1) })
	endWiringStep(t, st, callerEventLater, "stored after the start")
	st.OnCallerEvent(host.callerEvents.Wake)
	if got := wakes.Load(); got != 1 {
		t.Fatalf("step end commit signaled %d caller-event wakes, want 1", got)
	}
	requireNoCallerRound(t, passed)
	if markedIn(t, st, "step:"+callerEventLater) {
		t.Fatalf("step end stored after the start delivered before a wake")
	}

	wakeCallerRound(host, passed)
	if !markedIn(t, st, "step:"+callerEventLater) {
		t.Fatalf("step end stored after the start not delivered by the wake")
	}
	requireNoCallerEventTicks(t)

	if err := host.stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}
}

// TestStepEndPushWiringStoreCommit checks the host's own OnCallerEvent wiring. Writing directly to the store bypasses
// the Steps engine's Stored wake, so only the commit wakes delivery of the step end.
func TestStepEndPushWiringStoreCommit(t *testing.T) {
	st, getenv := openCallerWiringStore(t)
	addStepSession(t, st, callerEventCaller)
	passed := make(chan struct{}, 16)
	host := startCallerWiringHost(t, st, getenv, passed)
	awaitCallerRound(passed)
	requireNoCallerRound(t, passed)

	endWiringStep(t, st, callerEventLater, "stored after the start")
	awaitCallerRound(passed)
	if !markedIn(t, st, "step:"+callerEventLater) {
		t.Fatalf("step end not delivered by the round its store write woke")
	}
	if err := host.stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}
}

// openCallerWiringStore opens the store of a wiring test in fresh state directories, and returns it with the getenv that
// names them.
func openCallerWiringStore(t *testing.T) (*store.Store, func(string) string) {
	t.Helper()
	env := map[string]string{
		"XDG_STATE_HOME":  t.TempDir(),
		"XDG_CONFIG_HOME": t.TempDir(),
	}
	getenv := func(key string) string { return env[key] }
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	return openPaneStore(t, path), getenv
}

// startCallerWiringHost starts a --sessions host over st. Each of its caller-event passes sends on passed when it
// returns, so a test counts the passes.
func startCallerWiringHost(
	t *testing.T, st *store.Store, getenv func(string) string, passed chan<- struct{},
) *sessionHost {
	t.Helper()
	opts := options{
		socket:            filepath.Join(t.TempDir(), "orreryd.sock"),
		callerEventPassed: func() { passed <- struct{}{} },
		callerEventTimer:  neverFiringTimer, // A retry must not stand in for a missing wake.
	}
	opts.fleet = controllerNodeFleet(t, st, wiringHost, opts, getenv)
	host, err := startSessions(t.Context(), opts, wiringHost, st, nil, slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	return host
}

// awaitCallerRound returns once a round of the caller-event delivery has ended, which is once its one pass has
// returned.
func awaitCallerRound(passed <-chan struct{}) {
	<-passed
}

// wakeCallerRound wakes the host's caller-event delivery, and returns once the round the wake starts has ended.
func wakeCallerRound(host *sessionHost, passed <-chan struct{}) {
	host.callerEvents.Wake()
	awaitCallerRound(passed)
}

// requireNoCallerRound fails the test when a caller-event pass has returned that the test has not waited for. The test
// calls it after a round it has waited for, so any pass that ran since would show here.
func requireNoCallerRound(t *testing.T, passed <-chan struct{}) {
	t.Helper()
	select {
	case <-passed:
		t.Fatalf("a caller-event pass ran, want none before a wake")
	default:
	}
}

// requireNoCallerEventTicks fails the test when options still has a tick seam for the caller-event passes.
func requireNoCallerEventTicks(t *testing.T) {
	t.Helper()
	const field = "stepEventTicks"
	if _, ok := reflect.TypeFor[options]().FieldByName(field); ok {
		t.Errorf("options has the tick seam %s, want none: the delivery runs on its start and on wakes", field)
	}
}

// markedIn reports whether event is marked delivered to callerEventCaller in st.
func markedIn(t *testing.T, st *store.Store, event string) bool {
	t.Helper()
	marked, err := st.CallerEventMarked(t.Context(), event, callerEventCaller)
	if err != nil {
		t.Fatalf("read mark of %s for %s: %v", event, callerEventCaller, err)
	}
	return marked
}

// addStepSession stores a session of kind step with row id, which the caller-event passes mark and do not wake.
func addStepSession(t *testing.T, st *store.Store, id string) {
	t.Helper()
	add := store.EngineAdd{ID: id, State: string(protocol.StateDone), Kind: store.KindStep}
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{add}, time.Unix(callerEventStamp, 0)); err != nil {
		t.Fatalf("store session %s: %v", id, err)
	}
}

// endWiringStep stores the step id, which the implementer ran for the step session callerEventCaller, and ends it with
// result, passed for checks passed.
func endWiringStep(t *testing.T, st *store.Store, id, result string) {
	t.Helper()
	caller := store.Caller{Session: callerEventCaller}
	ops := []store.EngineOp{
		store.StepAdd{ID: id, Agent: "implementer", Prompt: "do it", Caller: caller},
		store.StepReturn{ID: id, Result: result},
		store.StepEnd{ID: id, End: "done", Status: "passed", Reason: "checks passed"},
	}
	if err := st.ApplyEngine(t.Context(), ops, time.Unix(callerEventStamp, 0)); err != nil {
		t.Fatalf("store the ended step %s: %v", id, err)
	}
}

// neverFiringTimer stands in for the retry timer. It arms nothing that sends, so a failed round's retry never runs.
func neverFiringTimer(time.Duration) (<-chan time.Time, func() bool) {
	return make(chan time.Time), func() bool { return true }
}
