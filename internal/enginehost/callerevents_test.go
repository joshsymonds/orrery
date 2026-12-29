package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// storeOf returns the store m writes through, which newTestManager opens.
func storeOf(t *testing.T, m *Manager) *store.Store {
	t.Helper()
	s, ok := m.store.(*store.Store)
	if !ok {
		t.Fatalf("manager store is %T, want *store.Store", m.store)
	}
	return s
}

// callerStepID is the id of the step the caller event tests end, and callerStepEvent is the event id of its end.
const (
	callerStepID    = "step-1"
	callerStepEvent = "step:" + callerStepID
)

// addEndedCallerStep starts the step callerStepID under caller with result, and ends it done, passed for checks passed.
func addEndedCallerStep(t *testing.T, s *store.Store, caller store.Caller, result string) {
	t.Helper()
	endCallerStep(t, s, store.StepAdd{ID: callerStepID, Agent: "implementer", Prompt: "do it", Caller: caller}, result)
}

// endCallerStep starts the step add, sets its result to result, and ends it done, passed for checks passed.
func endCallerStep(t *testing.T, s *store.Store, add store.StepAdd, result string) {
	t.Helper()
	endCallerStepWith(t, s, add, result, "checks passed")
}

// endCallerStepWith starts the step add, sets its result to result, and ends it done, passed for reason.
func endCallerStepWith(t *testing.T, s *store.Store, add store.StepAdd, result, reason string) {
	t.Helper()
	ops := []store.EngineOp{
		add,
		store.StepReturn{ID: add.ID, Result: result},
		store.StepEnd{ID: add.ID, End: "done", Status: "passed", Reason: reason},
	}
	for _, op := range ops {
		if err := s.ApplyEngine(t.Context(), []store.EngineOp{op}, fixedClock()); err != nil {
			t.Fatalf("ApplyEngine %T of step %s: %v", op, add.ID, err)
		}
	}
}

// wantStepEndBlock returns the block the end of step-1 sends a caller whose return is result, for a step of the
// implementer agent, ended done and passed for the reason checks passed.
func wantStepEndBlock(result string) string {
	return "<orrery-event kind=\"step_end\" id=\"step:step-1\" agent=\"implementer\" end=\"done\" status=\"passed\">\n" +
		"Return: " + result + "\n" +
		"Not shown: none\n" +
		"Reason: checks passed\n" +
		"More: step_result id step-1\n" +
		"</orrery-event>"
}

// stepEndTextToPane starts the step add under a pane, ends it with the result all green and the reason checks passed, and
// returns the text a pass sends that pane, which is idle to take it. The pane takes the text as keys, so the test runs
// no headless session.
func stepEndTextToPane(t *testing.T, s *store.Store, add store.StepAdd) string {
	t.Helper()
	return stepEndTextOfEndToPane(t, s, add, "all green", "checks passed")
}

// stepEndTextOfEndToPane is stepEndTextToPane for a step that ends with result and reason.
func stepEndTextOfEndToPane(t *testing.T, s *store.Store, add store.StepAdd, result, reason string) string {
	t.Helper()
	const server, pane = "-S /tmp/tmux-1000/orrery", "%7"
	if err := s.SyncPane(t.Context(), server, store.Pane{ID: "orrery-1", Pane: pane}, fixedClock()); err != nil {
		t.Fatalf("SyncPane: %v", err)
	}
	add.Caller = store.Caller{Server: server, Pane: pane}
	endCallerStepWith(t, s, add, result, reason)
	var woken []string
	sender := NewCallerSender(CallerSenderConfig{
		Deliver: func(context.Context, DeliverRequest) error {
			t.Error("a pane caller received a headless delivery")
			return nil
		},
		WakePane: func(_ context.Context, _, _, _, text string) (bool, error) {
			woken = append(woken, text)
			return true, nil
		},
		Store: s,
		Now:   fixedClock,
	})
	passStep(t, stepEndPass(sender, s))
	if len(woken) != 1 {
		t.Fatalf("wakes = %d, want 1 for the step end", len(woken))
	}
	return woken[0]
}

// eventMarked reports whether the end of the caller step is marked delivered to session in s.
func eventMarked(t *testing.T, s *store.Store, session string) bool {
	t.Helper()
	marked, err := s.CallerEventMarked(t.Context(), callerStepEvent, session)
	if err != nil {
		t.Fatalf("CallerEventMarked %s of %s: %v", callerStepEvent, session, err)
	}
	return marked
}

// newStepEndSender returns a CallerSender that sends headless callers through m and marks through marks. It fails the
// test if a pane caller is woken, as the headless tests have none.
func newStepEndSender(t *testing.T, m *Manager, marks CallerEventStore) *CallerSender {
	t.Helper()
	return NewCallerSender(CallerSenderConfig{
		Deliver: m.Deliver,
		WakePane: func(context.Context, string, string, string, string) (bool, error) {
			t.Error("a pane caller was woken in a headless test")
			return false, nil
		},
		Store: marks,
		Now:   fixedClock,
	})
}

// stepEndPass returns a StepEndEvents over the owed work of s, that sends through sender.
func stepEndPass(sender *CallerSender, s *store.Store) *StepEndEvents {
	return &StepEndEvents{Store: s, Sender: sender}
}

// passStep runs pass once over the test's context, and fails the test on its error.
func passStep(t *testing.T, pass *StepEndEvents) {
	t.Helper()
	if err := pass.Pass(t.Context()); err != nil {
		t.Fatalf("step caller-event pass: %v", err)
	}
}

// lostMark is a CallerEventStore whose first mark fails, as a write that fails after a delivery does.
type lostMark struct {
	*store.Store
	failed bool
}

// MarkCallerEvent fails the first mark and records the rest in the store.
func (l *lostMark) MarkCallerEvent(ctx context.Context, event, session string, at time.Time) error {
	if !l.failed {
		l.failed = true
		return errors.New("write refused")
	}
	return l.Store.MarkCallerEvent(ctx, event, session, at)
}

func TestCallerEventStepDeliveredOnceWhileTurnRuns(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	s := storeOf(t, m)
	dir := t.TempDir()
	// WAITOPEN holds the turn open until fakeclaude.open exists, so the turn ends by itself and not by the owner's
	// Interrupt, which would leave the caller quiet (see TestOwnerInterruptQuietsCallerEventsUntilHisSay).
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "WAITOPEN"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// The result carries ASK, so the caller's reply to the event asks a question, which it leaves open.
	addEndedCallerStep(t, s, store.Caller{Session: id}, "ASK which color is the banner?")

	block := wantStepEndBlock("ASK which color is the banner?")
	caller := store.CallerSession{ID: id, Kind: store.KindEngine}
	if sent, err := newStepEndSender(t, m, s).Send(t.Context(), caller, callerStepEvent, block); !sent || err != nil {
		t.Fatalf("Send to a caller whose turn runs = %v, %v, want true, nil", sent, err)
	}
	if !eventMarked(t, s, id) {
		t.Fatalf("step end not marked after its delivery")
	}
	// A pass over the same store lists the step no more, so it sends nothing.
	passStep(t, stepEndPass(newStepEndSender(t, m, s), s))
	want := []deliveredPrompt{
		{Text: "WAITOPEN"},
		{
			Text:     block,
			PromptID: callerStepEvent,
			Sender:   store.PromptSenderEvent,
		},
	}
	if got := enginePromptsOf(t, historyOf(t, path, id)); !reflect.DeepEqual(got, want) {
		t.Fatalf("prompts while the turn runs = %+v, want %+v", got, want)
	}

	if err = os.WriteFile(filepath.Join(dir, "fakeclaude.open"), nil, 0o600); err != nil {
		t.Fatalf("open the turn: %v", err)
	}
	history := waitHistory(t, engineOf(m), path, id, "the caller's open question", func(h store.EngineHistory) bool {
		return h.State == string(protocol.StateWaiting)
	})
	if got := enginePromptsOf(t, history); !reflect.DeepEqual(got, want) {
		t.Fatalf("prompts = %+v, want %+v", got, want)
	}
	if question, ok := lastQuestion(t, history); !ok || question != "Which color?" {
		t.Fatalf("question = %q (set %v), want the caller's question left open", question, ok)
	}
	if requestIDOf(t, history) == "" {
		t.Fatalf("no request of the caller is open after the delivery")
	}

	// A later pass over the same store sends the step end no second time.
	passStep(t, stepEndPass(newStepEndSender(t, m, s), s))
	if got := enginePromptsOf(t, historyOf(t, path, id)); !reflect.DeepEqual(got, want) {
		t.Fatalf("prompts after a later pass = %+v, want %+v", got, want)
	}
}

func TestCallerEventStepLostMarkNotDeliveredAgain(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	s := storeOf(t, m)
	id, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitHistory(t, engineOf(m), path, id, "the first reply done", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1") && h.State == string(protocol.StateDone)
	})
	addEndedCallerStep(t, s, store.Caller{Session: id}, "all green")

	if err = stepEndPass(newStepEndSender(t, m, &lostMark{Store: s}), s).Pass(t.Context()); err == nil {
		t.Fatalf("pass whose mark was refused returned no error")
	}
	waitHistory(t, engineOf(m), path, id, "the reply to the step end done", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2") && h.State == string(protocol.StateDone)
	})
	if eventMarked(t, s, id) {
		t.Fatalf("step end marked although its mark was refused")
	}

	// The step is still listed, and its prompt id is already stored, so the send repeats nothing and marks the event.
	passStep(t, stepEndPass(newStepEndSender(t, m, s), s))
	want := []deliveredPrompt{
		{Text: "hi"},
		{Text: wantStepEndBlock("all green"), PromptID: callerStepEvent, Sender: store.PromptSenderEvent},
	}
	if got := enginePromptsOf(t, historyOf(t, path, id)); !reflect.DeepEqual(got, want) {
		t.Fatalf("prompts = %+v, want %+v", got, want)
	}
	if !eventMarked(t, s, id) {
		t.Fatalf("step end not marked by the pass that found its prompt stored")
	}
}

func TestCallerEventStepReadStepSendsNothing(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	s := storeOf(t, m)
	id, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitHistory(t, engineOf(m), path, id, "the first reply done", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1") && h.State == string(protocol.StateDone)
	})
	addEndedCallerStep(t, s, store.Caller{Session: id}, "all green")

	passStep(t, stepEndPass(newStepEndSender(t, m, s), s))
	want := []deliveredPrompt{
		{Text: "hi"},
		{Text: wantStepEndBlock("all green"), PromptID: callerStepEvent, Sender: store.PromptSenderEvent},
	}
	if got := enginePromptsOf(t, historyOf(t, path, id)); !reflect.DeepEqual(got, want) {
		t.Fatalf("prompts = %+v, want %+v", got, want)
	}
}

func TestCallerEventStepStepCallerReceivesNothing(t *testing.T) {
	t.Parallel()
	m, _ := newTestManager(t, fakeClaudePath(t))
	s := storeOf(t, m)
	stepCaller := store.EngineAdd{ID: "step-caller", Dir: t.TempDir(), State: "working", Kind: store.KindStep}
	if err := s.ApplyEngine(t.Context(), []store.EngineOp{stepCaller}, fixedClock()); err != nil {
		t.Fatalf("ApplyEngine add step caller: %v", err)
	}
	addEndedCallerStep(t, s, store.Caller{Session: "step-caller"}, "all green")

	passStep(t, stepEndPass(newStepEndSender(t, m, s), s))
	// A step caller is marked without a delivery, as a delivery to it would fail with no resumable session.
	if !eventMarked(t, s, "step-caller") {
		t.Fatalf("step end of a step caller not marked")
	}
}

func TestCallerEventStepIdleStoppedCallerResumed(t *testing.T) {
	t.Parallel()
	m, path, clock := newIdleManager(t)
	s := storeOf(t, m)
	id, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitHistory(t, engineOf(m), path, id, "the first reply done", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1") && lastState(t, h) == string(protocol.StateDone)
	})
	clock.advance(defaultIdleAfter)
	m.checkIdle(t.Context())
	if _, err := m.live(id); !errors.Is(err, ErrNoSession) {
		t.Fatalf("live after idle stop: err = %v, want ErrNoSession", err)
	}
	addEndedCallerStep(t, s, store.Caller{Session: id}, "all green")

	passStep(t, stepEndPass(newStepEndSender(t, m, s), s))
	history := waitHistory(t, engineOf(m), path, id, "the reply to the step end", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
	want := []deliveredPrompt{
		{Text: "hi"},
		{Text: wantStepEndBlock("all green"), PromptID: callerStepEvent, Sender: store.PromptSenderEvent},
	}
	if got := enginePromptsOf(t, history); !reflect.DeepEqual(got, want) {
		t.Fatalf("prompts = %+v, want %+v", got, want)
	}
}

func TestCallerEventStepOwnerStoppedCallerNotRestarted(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	s := storeOf(t, m)
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitHistory(t, engineOf(m), path, id, "the first reply done", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1") && h.State == string(protocol.StateDone)
	})
	if err := m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	addEndedCallerStep(t, s, store.Caller{Session: id}, "all green")

	caller := store.CallerSession{ID: id, Kind: store.KindEngine}
	block := wantStepEndBlock("all green")
	if sent, err := newStepEndSender(t, m, s).Send(t.Context(), caller, callerStepEvent, block); sent || err != nil {
		t.Fatalf("Send to an owner-stopped caller = %v, %v, want false, nil", sent, err)
	}
	passStep(t, stepEndPass(newStepEndSender(t, m, s), s))
	if args := fakeArgs(t, dir); len(args) != 1 {
		t.Fatalf("fake claude starts = %q, want the start only: the stopped caller is not restarted", args)
	}
	if got := enginePromptsOf(t, historyOf(t, path, id)); !reflect.DeepEqual(got, []deliveredPrompt{{Text: "hi"}}) {
		t.Fatalf("prompts = %+v, want only the start's prompt", got)
	}
	if eventMarked(t, s, id) {
		t.Fatalf("step end marked for a stopped caller that received nothing")
	}
}

func TestCallerEventStepMixedPassKeepsSessionCoverage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, path := newPendingStepCaller(t)
	const server, pane = "remote-server", "%7"
	if err := db.SyncPane(ctx, server, store.Pane{ID: "pane", Pane: pane}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	endCallerStep(t, db, store.StepAdd{ID: passWork, Caller: store.Caller{Server: server, Pane: pane}}, "pane result")

	sessionErr := errors.New("session delivery failed")
	paneErr := errors.New("pane delivery failed")
	var attempts []DeliverRequest
	registered, failed := make(chan error, 1), make(chan struct{})
	goals := &Goals{DB: db, Wake: func() {}}
	goals.Command = func(context.Context, string, string) (string, time.Time, error) {
		select {
		case <-failed:
		default:
			t.Error("registration overtook the failed session delivery")
		}
		return "running", time.Time{}, nil
	}
	registerDuringDelivery := func(ctx context.Context) {
		// This callback can block on a remote holder. A scheduler pass
		// must still be able to acquire the decision lock.
		if goals.mu.TryLock() {
			goals.mu.Unlock()
		} else {
			t.Error("session send blocks unrelated Goal deadlines")
		}
		if goals.stepDelivery.TryLock() {
			goals.stepDelivery.Unlock()
			t.Error("step registration can overtake delivery")
		}
		go func() { registered <- pendingStepWake(ctx, goals) }()
		// A separate reader must still see both obligations until this
		// delivery returns. Registration can only cover the retry.
		reader, err := store.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		if owed, err := reader.OwedStepEnds(ctx); err != nil || len(owed) != 2 {
			t.Errorf("during delivery: owed %v, %v, want both ends", owed, err)
		}
	}
	sender := NewCallerSender(CallerSenderConfig{
		Store: db,
		Deliver: func(ctx context.Context, req DeliverRequest) error {
			if len(attempts) == 0 {
				registerDuringDelivery(ctx)
				defer close(failed)
			}
			attempts = append(attempts, req)
			return sessionErr
		},
		WakePane: func(context.Context, string, string, string, string) (bool, error) {
			return false, paneErr
		},
	})
	pass := StepEndEvents{Store: db, Sender: sender, Goals: func() *Goals { return goals }}
	err := pass.Pass(ctx)
	if !errors.Is(err, sessionErr) || !errors.Is(err, paneErr) {
		t.Fatalf("want both delivery failures, got %v", err)
	}
	if err := <-registered; err != nil {
		t.Fatal(err)
	}
	// Registration covers the retry of the failed delivery. The pane is still owed.
	if err := pass.Pass(ctx); !errors.Is(err, paneErr) || errors.Is(err, sessionErr) {
		t.Fatalf("retry = %v, want only the pane failure", err)
	}
	want := DeliverRequest{ID: passSession, PromptID: callerStepEvent, Text: wantStepEndBlock("green")}
	if len(attempts) != 1 || attempts[0] != want {
		t.Fatalf("session attempts = %+v, want %+v once", attempts, want)
	}
	paneMarked, err := db.CallerEventMarked(ctx, passEvent, "pane")
	if err != nil || paneMarked || eventMarked(t, db, passSession) {
		t.Fatalf("want both failures unmarked, pane marked = %v, err = %v", paneMarked, err)
	}
}

func TestPaneWakeLeavesWakeInspectionAndCronFree(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _ := openStore(t)
	const server, pane = "remote-server", "%7"
	if err := s.SyncPane(ctx, server, store.Pane{ID: "remote-pane", Pane: pane}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	addEndedCallerStep(t, s, store.Caller{Server: server, Pane: pane}, "all green")
	if err := s.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: cronFireSession, ManagedGoals: true}},
		fixedClock(),
	); err != nil {
		t.Fatal(err)
	}
	job := fireJob(false, cronFireDaily)
	storeFireJob(t, s, job)
	due := fireTime(0, 10, 30)
	fx := newFireTest(s, newFakeFireDeliver(), due)
	goals := &Goals{DB: s}
	fx.sched.Goals = goals

	started, release := make(chan struct{}), make(chan struct{})
	guard, stop := waittest.Guard(t)
	defer stop()
	sender := NewCallerSender(CallerSenderConfig{
		Store: s,
		WakePane: func(context.Context, string, string, string, string) (bool, error) {
			close(started)
			select {
			case <-release:
				return true, nil
			case <-guard:
				return false, errors.New("wake inspection or cron stalled behind pane delivery")
			}
		},
	})
	pass := stepEndPass(sender, s)
	pass.Goals = func() *Goals { return goals }
	done := make(chan error, 1)
	go func() { done <- pass.Pass(ctx) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("pass finished before waking the pane: %v", err)
	}

	_, err := goals.wakeRPC(ctx, cronFireSession, &v1.ApplyGoalRequest{Tool: "wake_inspect", Arguments: "{}"})
	fx.sched.pass(ctx)
	close(release)
	if passErr := <-done; passErr != nil {
		t.Fatal(passErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	requireFired(t, fx.deliver, job, due)
	if !eventMarked(t, s, "remote-pane") {
		t.Fatal("pane delivery was not marked after release")
	}
}

func TestPaneWakeStepHeldUntilKeysSentThenMarked(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	const server, pane = "-S /tmp/tmux-1000/orrery", "%7"
	if err := s.SyncPane(t.Context(), server, store.Pane{ID: "orrery-1", Pane: pane}, fixedClock()); err != nil {
		t.Fatalf("SyncPane: %v", err)
	}
	addEndedCallerStep(t, s, store.Caller{Server: server, Pane: pane}, "all green")

	idle := false
	var woken []string
	sender := NewCallerSender(CallerSenderConfig{
		Deliver: func(context.Context, DeliverRequest) error {
			t.Error("a pane caller received a headless delivery")
			return nil
		},
		WakePane: func(_ context.Context, _, gotServer, gotPane, text string) (bool, error) {
			if gotServer != server || gotPane != pane {
				t.Errorf("WakePane to %q %q, want %q %q", gotServer, gotPane, server, pane)
			}
			woken = append(woken, text)
			return idle, nil
		},
		Store: s,
		Now:   fixedClock,
	})
	pass := stepEndPass(sender, s)

	passStep(t, pass)
	if len(woken) != 1 {
		t.Fatalf("wakes while the pane is not idle = %d, want 1", len(woken))
	}
	if eventMarked(t, s, "orrery-1") {
		t.Fatalf("step end marked while its pane was not idle")
	}

	idle = true
	passStep(t, pass)
	if len(woken) != 2 {
		t.Fatalf("wakes after the pane is idle = %d, want 2", len(woken))
	}
	if woken[1] != wantStepEndBlock("all green") {
		t.Fatalf("woken text = %q, want the step end block", woken[1])
	}
	if !eventMarked(t, s, "orrery-1") {
		t.Fatalf("step end not marked after its keys were sent")
	}

	passStep(t, pass)
	if len(woken) != 2 {
		t.Fatalf("wakes after the mark = %d, want still 2", len(woken))
	}
}

// TestStepEventBriefSentToPane: the end of a step by a reviewer is sent to its pane
// as its block, with agent, end and status in the tag.
func TestStepEventBriefSentToPane(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	got := stepEndTextToPane(t, s, store.StepAdd{ID: callerStepID, Agent: "reviewer", Prompt: "check it"})
	want := "<orrery-event kind=\"step_end\" id=\"step:step-1\" agent=\"reviewer\" end=\"done\" status=\"passed\">\n" +
		"Return: all green\n" +
		"Not shown: none\n" +
		"Reason: checks passed\n" +
		"More: step_result id step-1\n" +
		"</orrery-event>"
	if got != want {
		t.Fatalf("step end text = %q, want %q", got, want)
	}
}

// TestStepEventBriefSentWithinCap: the end of a step whose result is 20 KB and whose reason is 16 KB over several lines
// is sent to its pane as a block of at most the cap, which is the block the store builds for the stored step.
func TestStepEventBriefSentWithinCap(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	got := stepEndTextOfEndToPane(
		t, s, store.StepAdd{ID: callerStepID, Agent: "implementer", Prompt: "do it"},
		strings.Repeat("r", 20000), strings.Repeat("s", 16000)+"\nsecond line",
	)
	if len(got) > store.StepEndBlockCap {
		t.Fatalf("step end text is %d bytes, want at most %d", len(got), store.StepEndBlockCap)
	}
	row, err := s.Step(t.Context(), callerStepID)
	if err != nil {
		t.Fatalf("Step %s: %v", callerStepID, err)
	}
	if want := store.StepEndBlock(row); got != want {
		t.Fatalf("step end text = %q, want the store's block %q", got, want)
	}
}
