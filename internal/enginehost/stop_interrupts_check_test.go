package enginehost

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"reflect"
	"strconv"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// heldHostName is the host a held return check calls through the Keeper.
const heldHostName = "held"

// heldStepValue is the structured return a held step is given: a done return, which its return check is run on.
const heldStepValue = `{"status":"DONE"}`

// heldSessions is stepStartSessions that records each prompt Continue sends, so a test sees a prompt sent back to a
// session.
type heldSessions struct {
	*stepStartSessions

	promptMu  sync.Mutex
	continued int
}

// Continue records the prompt and sends nothing.
func (f *heldSessions) Continue(context.Context, string, StepPrompt) error {
	f.promptMu.Lock()
	defer f.promptMu.Unlock()
	f.continued++
	return nil
}

// continuedCount returns how many prompts Continue was called with.
func (f *heldSessions) continuedCount() int {
	f.promptMu.Lock()
	defer f.promptMu.Unlock()
	return f.continued
}

// heldHost is the host a held return check calls. It takes the Keeper's work, and holds the first call it takes,
// unanswered, until release is closed. It sends each call it takes to taken, and each cancel the Keeper queues for a
// call to cancelled, with the id of the item the cancel names.
type heldHost struct {
	taken     chan struct{}
	release   chan struct{}
	cancelled chan string
	once      sync.Once
}

// free closes release, so the held call's send returns and the host's Take goes on to send what follows it.
func (h *heldHost) free() {
	h.once.Do(func() { close(h.release) })
}

// serveHeldHost starts the Take of heldHostName on keeper under the test's context, and returns once the Take is open.
// A call the check makes after that is sent to the host, and is not left queued for a Take that has not opened yet. The
// host is freed at cleanup, so its Take ends.
func serveHeldHost(t *testing.T, keeper *fleetctl.Keeper) *heldHost {
	t.Helper()
	host := &heldHost{
		taken: make(chan struct{}, 1), release: make(chan struct{}), cancelled: make(chan string, 1),
	}
	t.Cleanup(host.free)
	go func() {
		err := keeper.Take(t.Context(), heldHostName, func(resp *fleetv1.TakeResponse) error {
			if cancel := resp.GetWork().GetCancel(); cancel != nil {
				host.cancelled <- cancel.GetWork()
				return nil
			}
			host.taken <- struct{}{}
			<-host.release
			return nil
		})
		if err != nil {
			t.Errorf("Take of host %s: %v", heldHostName, err)
		}
	}()
	for {
		ready, changed := keeper.Ready(heldHostName)
		if ready {
			return host
		}
		<-changed
	}
}

// heldSessionsWork returns the host work the held check calls: a request for the sessions on the host.
func heldSessionsWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Sessions{Sessions: &fleetv1.Sessions{}}}
}

// heldCheck is a return check that calls the held host through the Keeper, under the context the step loop gives it,
// and returns the call's failure. A check that does not hold makes no call and passes. It records each value it is
// called with.
type heldCheck struct {
	keeper *fleetctl.Keeper
	holds  bool

	mu     sync.Mutex
	values []string
}

// check records value and, when the check holds, calls the held host.
func (c *heldCheck) check(ctx context.Context, value json.RawMessage) []string {
	c.mu.Lock()
	c.values = append(c.values, string(value))
	c.mu.Unlock()
	if !c.holds {
		return nil
	}
	if _, err := c.keeper.CallHost(ctx, heldHostName, heldSessionsWork()); err != nil {
		return []string{"host call: " + err.Error()}
	}
	return nil
}

// recorded returns the values the check was called with.
func (c *heldCheck) recorded() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.values...)
}

// heldFixture is a Steps over a real store and writer, with fake sessions, and a Keeper whose held host takes the calls
// of the return checks the test starts.
type heldFixture struct {
	steps        *Steps
	sessions     *heldSessions
	store        *store.Store
	writer       *Writer
	worktrees    string
	gateStateDir string
	environ      []string
	keeper       *fleetctl.Keeper
	host         *heldHost
}

// newHeldFixture returns a fixture with a Steps and an open Take on the held host. Each Steps is closed at cleanup.
func newHeldFixture(t *testing.T) *heldFixture {
	t.Helper()
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	f := &heldFixture{
		store: s, writer: writer, worktrees: t.TempDir(), gateStateDir: gateShortStateDir(t),
		environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		sessions: &heldSessions{stepStartSessions: &stepStartSessions{writer: writer}},
	}
	f.keeper = fleetctl.New(fleetctl.Config{
		Store: s, Hosts: []string{heldHostName}, Now: fixedClock, Logger: slog.New(slog.DiscardHandler),
	})
	f.host = serveHeldHost(t, f.keeper)
	f.steps = f.newSteps(t, nil)
	return f
}

// newSteps returns a Steps over the fixture's store, writer and sessions, whose ReadoptCheck is readoptCheck. It is
// closed at cleanup.
func (f *heldFixture) newSteps(t *testing.T, readoptCheck readoptCheckHook) *Steps {
	t.Helper()
	steps := NewSteps(StepsConfig{
		Sessions:     f.sessions,
		Store:        f.store,
		Writer:       f.writer,
		Worktrees:    f.worktrees,
		Environ:      f.environ,
		Logger:       slog.New(slog.DiscardHandler),
		GateStateDir: f.gateStateDir,
		ReadoptCheck: readoptCheck,
	})
	t.Cleanup(steps.Close)
	return steps
}

// startHeld starts a read-only step at the head of a repository, whose return check is check, and returns its id.
func (f *heldFixture) startHeld(t *testing.T, check *heldCheck) string {
	t.Helper()
	repo := stepGitTestRepo(t)
	start := stepStartReadOnly(repo, stepGitTestRun(t, repo, "rev-parse", "HEAD"))
	start.DoneValue = stepLoopDone
	start.ReturnCheck = check.check
	id, err := f.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start read-only step: %v", err)
	}
	return id
}

// returnHeld hands the step's run its done return, which starts the return check.
func (f *heldFixture) returnHeld(t *testing.T) {
	t.Helper()
	f.sessions.first(t).Observer.Return(session.TurnEnded{StructuredOutput: json.RawMessage(heldStepValue)})
}

// storeTurnEnd stores the turn end of step id as its session stores it, with its output, so a restart finds the turn
// end the return came from.
func (f *heldFixture) storeTurnEnd(t *testing.T, id string) {
	t.Helper()
	output := heldStepValue
	if err := f.writer.Commit(t.Context(), id,
		store.EngineTurnEnded{ID: id, Subtype: "success"},
		store.EngineConsumed{ID: id, Output: &output},
	); err != nil {
		t.Fatalf("store the turn end of step %s: %v", id, err)
	}
}

// row returns the step row of id.
func (f *heldFixture) row(t *testing.T, id string) store.StepRow {
	t.Helper()
	row, err := f.store.Step(t.Context(), id)
	if err != nil {
		t.Fatalf("Step %s: %v", id, err)
	}
	return row
}

// callItem returns the one unsettled item of the held host's inbox that is a sessions call, and fails the test unless
// there is exactly one.
func (f *heldFixture) callItem(t *testing.T) store.InboxItem {
	t.Helper()
	items, err := f.store.UnsettledWork(t.Context(), heldHostName)
	if err != nil {
		t.Fatalf("list the inbox of %s: %v", heldHostName, err)
	}
	var calls []store.InboxItem
	for _, item := range items {
		if item.Kind == fleetv1.WorkKind_WORK_KIND_SESSIONS {
			calls = append(calls, item)
		}
	}
	if len(calls) != 1 {
		t.Fatalf("the inbox of %s holds %d sessions calls, want the check's one", heldHostName, len(calls))
	}
	return calls[0]
}

// heldAdopter is the StepAdopter of a restarted Steps whose every step is live. It keeps the observer each step is
// expected with.
type heldAdopter struct {
	mu        sync.Mutex
	observers map[string]StepObserver
}

// ExpectStep keeps observer for step id.
func (a *heldAdopter) ExpectStep(id string, observer StepObserver) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.observers == nil {
		a.observers = make(map[string]StepObserver)
	}
	a.observers[id] = observer
}

// StepLive reports every step live.
func (a *heldAdopter) StepLive(string) bool {
	return true
}

// runOf returns the run ExpectStep was given for step id. The test fails if it was given none.
func (a *heldAdopter) runOf(t *testing.T, id string) *stepRun {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	run, ok := a.observers[id].(*stepRun)
	if !ok {
		t.Fatalf("step %s was not expected with a run", id)
	}
	return run
}

// TestStopInterruptsReturnCheckAndEndsTheStepStopped checks that a Stop while a return check's host call is held
// returns without waiting for the host: the call's inbox item is cancelled, the round stores no return and no check and
// sends no prompt back, and the step ends stopped. The host still holds the call when Stop returns, since it is
// released only after.
func TestStopInterruptsReturnCheckAndEndsTheStepStopped(t *testing.T) {
	t.Parallel()
	f := newHeldFixture(t)
	check := &heldCheck{keeper: f.keeper, holds: true}
	id := f.startHeld(t, check)
	f.returnHeld(t)

	<-f.host.taken
	call := f.callItem(t)
	if call.Taken.IsZero() {
		t.Fatal("the check's call is not taken by the host, so the host holds nothing")
	}

	if err := f.steps.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop while the host holds the check's call: %v", err)
	}
	t.Logf("Stop returned while the host still held the check's call, item %d, taken and unanswered", call.ID)

	row := f.row(t, id)
	if row.End != stepStoppedEnd {
		t.Errorf("end = %q, want %s", row.End, stepStoppedEnd)
	}
	t.Logf("the step ended %s", row.End)
	if row.Result != "" || len(row.Checks) != 0 || row.LoopRound != 0 {
		t.Errorf("stored result %q, checks %+v and round %d for the interrupted round, want none",
			row.Result, row.Checks, row.LoopRound)
	}
	t.Log("no return and no check were stored for the interrupted round")
	if got := f.sessions.continuedCount(); got != 0 {
		t.Errorf("Continue called %d times for the interrupted round, want 0", got)
	}
	t.Log("no prompt was sent back to the session")

	f.host.free()
	if got, want := <-f.host.cancelled, strconv.FormatInt(call.ID, 10); got != want {
		t.Errorf("the host was sent a cancel of item %s, want the check's call item %s", got, want)
	}
	t.Logf("the call's inbox item %d was cancelled: the host was sent a cancel that names it", call.ID)
	if got := check.recorded(); !reflect.DeepEqual(got, []string{heldStepValue}) {
		t.Errorf("return check called with %q, want the one held return", got)
	}
}

// TestShutdownInterruptsReturnCheckAndRestartRunsItOnTheHeldReturn checks that a shutdown while a return check's host
// call is held leaves the step open with nothing stored, and that the next start re-adopts it and runs its check once
// on the turn end it held. That check passes, and the step ends done as an uninterrupted check ends.
func TestShutdownInterruptsReturnCheckAndRestartRunsItOnTheHeldReturn(t *testing.T) {
	t.Parallel()
	f := newHeldFixture(t)
	check := &heldCheck{keeper: f.keeper, holds: true}
	id := f.startHeld(t, check)
	f.storeTurnEnd(t, id)
	f.returnHeld(t)

	<-f.host.taken
	f.steps.Close()

	row := f.row(t, id)
	if row.End != "" {
		t.Fatalf("end = %q after the shutdown, want the step open", row.End)
	}
	if row.Result != "" || len(row.Checks) != 0 || row.LoopRound != 0 {
		t.Fatalf("stored result %q, checks %+v and round %d for the interrupted round, want none",
			row.Result, row.Checks, row.LoopRound)
	}
	if got := f.sessions.continuedCount(); got != 0 {
		t.Fatalf("Continue called %d times for the interrupted round, want 0", got)
	}
	t.Log("the shutdown left the step open, with no return, no check and no prompt stored or sent")

	restartCheck := &heldCheck{keeper: f.keeper}
	hook := func(context.Context, store.StepRow) (func(context.Context, json.RawMessage) []string, error) {
		return restartCheck.check, nil
	}
	restarted := f.newSteps(t, hook)
	adopter := &heldAdopter{}
	if err := restarted.Readopt(t.Context(), adopter); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	if err := restarted.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	<-adopter.runOf(t, id).ended

	if got := restartCheck.recorded(); !reflect.DeepEqual(got, []string{heldStepValue}) {
		t.Errorf("restart return check called with %q, want the held return once", got)
	}
	t.Log("the restart re-adopted the step and ran its return check once, on the held return")
	row = f.row(t, id)
	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Errorf("end = %q status %q, want done DONE", row.End, row.Status)
	}
	wantPassed := store.StepCheck{Round: 1, Name: stepLoopReturnName, OK: true}
	got := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepLoopReturnName)
	if !reflect.DeepEqual(got, wantPassed) {
		t.Errorf("round 1 return check = %+v, want %+v", got, wantPassed)
	}
	t.Logf("the step ended %s %s, as an uninterrupted passing check ends", row.End, row.Status)
	if got := f.sessions.continuedCount(); got != 0 {
		t.Errorf("Continue called %d times after the restart, want 0", got)
	}
}
