package enginehost

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// deliveryLate is the valid return the script gives on any turn after the last one an execution may take, so a turn
// bought past a closed gate shows as a second turn and a done end.
const deliveryLate = `{"status":"ready","summary":"A turn nobody authorized."}`

// requireRefused fails the test unless row ended stopped with no status and a reason that names the refusal, the model
// ran no turn after its first, and no due row of the execution is left to wake.
func (r deliveryRig) requireRefused(t *testing.T, row store.StepRow) {
	t.Helper()
	if row.End != stepStoppedEnd || row.Status != "" || row.Reason != deliveryRefusedReason {
		t.Errorf("end %q status %q reason %q, want stopped with no status and the refusal", row.End, row.Status,
			row.Reason)
	}
	r.requireTurns(t, 1)
	if due := dueResumesOf(t, r.stepsRig, row.ID); len(due) != 0 {
		t.Errorf("due rows = %+v, want none left", due)
	}
	for _, id := range r.gate.asks() {
		if id != row.ID {
			t.Errorf("gate asked about %q, want only the execution %q", id, row.ID)
		}
	}
}

// awaitLimited waits until the execution id is held by a usage limit.
func (r deliveryRig) awaitLimited(t *testing.T, id string) {
	t.Helper()
	r.awaitRow(t, id, "usage limit", func(row store.StepRow) bool { return row.LoopLimited || row.End != "" })
	if row := stepRowOf(t, r.steps, id); !row.LoopLimited {
		t.Fatalf("end %q reason %q, want the execution limited", row.End, row.Reason)
	}
}

// turnSeen makes the run of id know its turn has started. The model has reached its hold by then, but the session may
// still be reading the line that says so.
func turnSeen(t *testing.T, steps *Steps, id string) {
	t.Helper()
	stepsRunOf(t, steps, id).Event(session.Started{})
}

// addOpenChild stores an open step that the execution id started.
func (r deliveryRig) addOpenChild(t *testing.T, id string) {
	t.Helper()
	if err := r.store.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: stepLoopID, Dir: "/work", State: "working", Kind: store.KindStep},
		store.StepAdd{ID: stepLoopID, Agent: "reviewer", Prompt: "look", Caller: store.Caller{Session: id}},
	}, time.Unix(2, 0)); err != nil {
		t.Fatalf("add child step: %v", err)
	}
}

// TestDeliveryGateClosedDuringTurnSendsNoFollowUp closes the gate while the turn runs, as a Director's fulfillment does,
// and then ends that turn without a valid return.
func TestDeliveryGateClosedDuringTurnSendsNoFollowUp(t *testing.T) {
	t.Parallel()
	for name, file := range map[string][2]string{
		"malformed":   {"return.1", `{"status":"finished","summary":"x"}`},
		"missing":     {"unused", ""},
		"interrupted": {"error.1", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig := newDeliveryRig(t)
			rig.file(t, file[0], file[1])
			rig.file(t, "return.2", deliveryLate)
			held := rig.hold(t, 1)
			start := rig.writing(t)
			rig.file(t, "work.1", commitScript(deliveryOwned))
			id := rig.start(t, start)
			held.await(t)
			rig.gate.set(true)
			held.release(t)
			row := rig.awaitDelivery(t, id)
			rig.requireRefused(t, row)
			if row.LoopRound != 1 || row.Result != file[1] && name == "malformed" {
				t.Errorf("round %d result %q, want the turn stored as round 1", row.LoopRound, row.Result)
			}
			if head := stepGitTestRun(t, start.Workspace, "rev-parse", "HEAD"); head == row.Revision {
				t.Error("the commit made before the refusal is gone")
			}
		})
	}
}

// TestDeliveryGateClosedKeepsValidReturn closes the gate during a turn that then returns validly, with nothing pending
// and with the owner's words waiting for its end.
func TestDeliveryGateClosedKeepsValidReturn(t *testing.T) {
	t.Parallel()
	for _, nudged := range []bool{false, true} {
		t.Run("nudged "+strconv.FormatBool(nudged), func(t *testing.T) {
			t.Parallel()
			rig := newDeliveryRig(t)
			const result = `{"status":"blocked","summary":"Kept."}`
			rig.file(t, "return.1", result)
			rig.file(t, "return.2", deliveryLate)
			held := rig.hold(t, 1)
			id := rig.start(t, rig.writing(t))
			held.await(t)
			if nudged {
				turnSeen(t, rig.steps, id)
				if err := rig.steps.Nudge(t.Context(), id, "look again"); err != nil {
					t.Fatalf("Nudge while allowed: %v", err)
				}
			}
			rig.gate.set(true)
			held.release(t)
			requireDelivery(t, rig.awaitDelivery(t, id), stepLoopEndReturned, "blocked", result)
			rig.requireTurns(t, 1)
		})
	}
}

// TestDeliveryGateRefusesLimitResume closes the gate while a usage limit holds the execution, and then resumes it each
// way a limit is resumed. The refusal closes the due row, so a second pass has nothing to do.
func TestDeliveryGateRefusesLimitResume(t *testing.T) {
	t.Parallel()
	pass := func(rig deliveryRig, at time.Time) {
		due := newDuePass(rig.store, rig.steps, &at)
		due.Pass(t.Context())
		due.Pass(t.Context())
	}
	for name, tc := range map[string]struct {
		limit  string
		resume func(t *testing.T, rig deliveryRig, id string)
	}{
		"reset passed": {strconv.Itoa(probeResetUnix), func(_ *testing.T, rig deliveryRig, _ string) {
			pass(rig, time.Unix(probeResetUnix, 0).Add(dueGrace))
		}},
		"probe backoff passed": {"", func(_ *testing.T, rig deliveryRig, _ string) {
			pass(rig, time.Unix(probeResetUnix, 0))
		}},
		"owner resume": {strconv.Itoa(probeResetUnix), func(t *testing.T, rig deliveryRig, id string) {
			t.Helper()
			err := rig.steps.Resume(t.Context(), id)
			if !errors.Is(err, ErrDeliveryRefused) || !errors.Is(err, ErrStepNotRunning) {
				t.Errorf("Resume = %v, want the refusal of an ended execution", err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig := newDeliveryRig(t)
			rig.file(t, "limit.1", tc.limit)
			rig.file(t, "return.2", deliveryLate)
			id := rig.start(t, rig.writing(t))
			rig.awaitLimited(t, id)
			rig.gate.set(true)
			tc.resume(t, rig, id)
			rig.requireRefused(t, rig.awaitDelivery(t, id))
			if n := rig.launches(t); n != 1 {
				t.Errorf("model processes started = %d, want no respawn", n)
			}
		})
	}
}

// TestDeliveryGateClosedAcrossRestartRefusesLimitResume restarts with a limited execution whose gate closed meanwhile.
func TestDeliveryGateClosedAcrossRestartRefusesLimitResume(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	rig.file(t, "limit.1", strconv.Itoa(probeResetUnix))
	rig.file(t, "return.2", deliveryLate)
	id := rig.start(t, rig.writing(t))
	rig.awaitLimited(t, id)
	rig.crash()
	rig.gate.set(true)
	_, steps := rig.restartDelivery(t)
	at := time.Unix(probeResetUnix, 0).Add(dueGrace)
	newDuePass(rig.store, steps, &at).Pass(t.Context())
	rig.requireRefused(t, rig.awaitDelivery(t, id))
}

// TestDeliveryGateRefusedWordsLeaveTurnRunning sends an execution words while its turn runs and the gate is closed, as a
// pause closes it. The turn is not interrupted, and its valid return stands.
func TestDeliveryGateRefusedWordsLeaveTurnRunning(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	const result = `{"status":"ready","summary":"Finished what was running."}`
	rig.file(t, "return.1", result)
	rig.file(t, "return.2", deliveryLate)
	held := rig.hold(t, 1)
	id := rig.start(t, rig.writing(t))
	held.await(t)
	rig.gate.set(true)
	if err := rig.steps.Nudge(t.Context(), id, "one more thing"); !errors.Is(err, ErrDeliveryRefused) {
		t.Errorf("Nudge = %v, want ErrDeliveryRefused", err)
	}
	if err := rig.manager.Say(
		t.Context(),
		SayRequest{ID: id, Text: "and another"},
	); !errors.Is(
		err,
		ErrDeliveryRefused,
	) {
		t.Errorf("Say = %v, want ErrDeliveryRefused", err)
	}
	// The caller holds a busy step's event, so the notice is still owed once the gate opens.
	err := rig.steps.DeliverChildEnd(t.Context(), DeliverRequest{ID: id, Text: "notice", PromptID: "notice-1"})
	if !errors.Is(err, ErrSessionBusy) {
		t.Errorf("DeliverChildEnd = %v, want ErrSessionBusy", err)
	}
	if row := stepRowOf(t, rig.steps, id); row.End != "" || row.LoopOwnerNudge != "" {
		t.Errorf(
			"end %q pending words %q, want the turn left running with nothing pending",
			row.End,
			row.LoopOwnerNudge,
		)
	}
	if n := len(promptEventsOf(t, rig.stepsRig, id)); n != 1 {
		t.Errorf("prompts stored = %d, want the brief alone", n)
	}
	held.release(t)
	requireDelivery(t, rig.awaitDelivery(t, id), stepLoopEndDone, "ready", result)
	rig.requireTurns(t, 1)
}

// TestDeliveryGateReopenedDuringTurnContinues pauses and resumes while the turn runs: the paused notice and the format
// correction both go out afterwards.
func TestDeliveryGateReopenedDuringTurnContinues(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	const result = `{"status":"ready","summary":"Corrected."}`
	rig.file(t, "return.1", `{"status":"finished","summary":"x"}`)
	rig.file(t, "return.2", result)
	held := rig.hold(t, 1)
	id := rig.start(t, rig.writing(t))
	held.await(t)
	rig.gate.set(true)
	if err := rig.steps.Nudge(t.Context(), id, "later"); !errors.Is(err, ErrDeliveryRefused) {
		t.Errorf("Nudge while paused = %v, want ErrDeliveryRefused", err)
	}
	rig.gate.set(false)
	held.release(t)
	requireDelivery(t, rig.awaitDelivery(t, id), stepLoopEndDone, "ready", result)
	rig.requireTurns(t, 2)
}

// TestDeliveryGateRefusalEndsIdleExecution sends words to an execution that has no turn running: one waiting for a step
// it started, and one the owner held. Nothing in it would end it otherwise.
func TestDeliveryGateRefusalEndsIdleExecution(t *testing.T) {
	t.Parallel()
	t.Run("waiting for a child step", func(t *testing.T) {
		t.Parallel()
		rig := newDeliveryRig(t)
		rig.file(t, "return.2", deliveryLate)
		id := rig.startIdle(t)
		rig.gate.set(true)
		err := rig.steps.DeliverChildEnd(t.Context(), DeliverRequest{ID: id, Text: "child ended", PromptID: "child-1"})
		if !errors.Is(err, ErrStepNotRunning) {
			t.Errorf("DeliverChildEnd = %v, want ErrStepNotRunning", err)
		}
		rig.requireRefused(t, rig.awaitDelivery(t, id))
	})
	t.Run("held with a valid return", func(t *testing.T) {
		t.Parallel()
		rig := newDeliveryRig(t)
		const result = `{"status":"ready","summary":"Returned as the hold landed."}`
		rig.file(t, "return.1", result)
		rig.file(t, "return.2", deliveryLate)
		held := rig.hold(t, 1)
		id := rig.start(t, rig.writing(t))
		held.await(t)
		turnSeen(t, rig.steps, id)
		if err := rig.steps.Hold(t.Context(), id); err != nil {
			t.Fatalf("Hold: %v", err)
		}
		taken := make(chan struct{})
		run := stepsRunOf(t, rig.steps, id)
		if err := run.do(t.Context(), func(context.Context) error {
			run.store = &limitReads{StepStore: rig.store, read: taken}
			return nil
		}); err != nil {
			t.Fatalf("watch the run's reads: %v", err)
		}
		held.release(t)
		<-taken
		rig.gate.set(true)
		if err := rig.steps.Nudge(t.Context(), id, "go on"); !errors.Is(err, ErrDeliveryRefused) {
			t.Errorf("Nudge = %v, want ErrDeliveryRefused", err)
		}
		requireDelivery(t, rig.awaitDelivery(t, id), stepLoopEndDone, "ready", result)
		rig.requireTurns(t, 1)
	})
}

// startIdle starts an execution whose first turn ends with no valid return while a step it started is open, and returns
// its id once it waits for that step with no turn running.
func (r deliveryRig) startIdle(t *testing.T) string {
	t.Helper()
	held := r.hold(t, 1)
	id := r.start(t, r.writing(t))
	held.await(t)
	r.addOpenChild(t, id)
	spy := &pendingReads{StepStore: r.store, read: make(chan struct{}, 1)}
	run := stepsRunOf(t, r.steps, id)
	if err := run.do(t.Context(), func(context.Context) error { run.store = spy; return nil }); err != nil {
		t.Fatalf("watch the run's reads: %v", err)
	}
	held.release(t)
	<-spy.read
	// The loop takes an owner call only once it has finished with the turn end.
	if err := run.do(t.Context(), func(context.Context) error { return nil }); err != nil {
		t.Fatalf("wait for the loop: %v", err)
	}
	return id
}

// pendingReads is a step store that signals each read of a step's open work.
type pendingReads struct {
	StepStore
	read chan struct{}
}

func (s *pendingReads) PendingSteps(ctx context.Context, id string) ([]store.PendingStep, error) {
	defer func() {
		select {
		case s.read <- struct{}{}:
		default:
		}
	}()
	return s.StepStore.PendingSteps(ctx, id)
}

// limitReads is a step store that closes read at the first read of a step's rate limit, which opens each turn end.
type limitReads struct {
	StepStore
	read chan struct{}
}

func (s *limitReads) StepRateLimit(ctx context.Context, id string) (store.RateLimit, bool, error) {
	select {
	case <-s.read:
	default:
		close(s.read)
	}
	return s.StepStore.StepRateLimit(ctx, id)
}

// TestDeliveryGateClosedBeforeRestartSettlesStoredReturn crashes between a malformed return and its correction.
func TestDeliveryGateClosedBeforeRestartSettlesStoredReturn(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	rig.file(t, "return.1", `{"status":"finished","summary":"x"}`)
	rig.file(t, "return.2", deliveryLate)
	lost := make(chan struct{})
	rig.applier.armOn(func(ops []store.EngineOp) bool {
		for _, op := range ops {
			if prompt, ok := op.(store.EnginePrompt); ok && prompt.Sender != store.PromptSenderBrief {
				close(lost)
				return true
			}
		}
		return false
	})
	id := rig.start(t, rig.writing(t))
	<-lost
	rig.crash()
	rig.gate.set(true)
	manager, steps := rig.restart(t, rig.environ, slog.New(slog.DiscardHandler))
	run, err := steps.readoptRun(t.Context(), stepRowOf(t, steps, id))
	if err != nil {
		t.Fatalf("rebuild run: %v", err)
	}
	manager.ExpectStep(id, run)
	steps.runLoop(t.Context(), id, run)
	rig.requireRefused(t, rig.awaitDelivery(t, id))
}

// TestDeliveryGateClosedBeforeRestartKeepsStoredPromptUnsent crashes after a continuation is stored and before the
// model's holder has it. A restart that reaches the holder writes such a prompt.
func TestDeliveryGateClosedBeforeRestartKeepsStoredPromptUnsent(t *testing.T) {
	t.Parallel()
	crash := func(t *testing.T, rig deliveryRig, id string) {
		t.Helper()
		rig.crash()
		working := "working"
		if err := rig.store.ApplyEngine(t.Context(), []store.EngineOp{
			store.EnginePrompt{ID: id, Text: "notice", WriteID: "unwritten-prompt", Sender: store.PromptSenderEvent},
			store.EngineSet{ID: id, Changes: store.EngineChanges{State: &working}},
		}, fixedClock()); err != nil {
			t.Fatalf("store unwritten prompt: %v", err)
		}
		rig.gate.set(true)
		rig.restartDelivery(t)
	}
	t.Run("no turn running", func(t *testing.T) {
		t.Parallel()
		rig := newDeliveryRig(t)
		rig.file(t, "return.2", deliveryLate)
		id := rig.startIdle(t)
		crash(t, rig, id)
		row := rig.awaitDelivery(t, id)
		if row.End != stepRestartedEnd || row.Status != "" {
			t.Errorf("end %q status %q, want engine_restarted with no status", row.End, row.Status)
		}
		rig.requireTurns(t, 1)
	})
	t.Run("turn running", func(t *testing.T) {
		t.Parallel()
		rig := newDeliveryRig(t)
		const result = `{"status":"ready","summary":"The running turn finished."}`
		rig.file(t, "return.1", result)
		rig.file(t, "return.2", deliveryLate)
		held := rig.hold(t, 1)
		id := rig.start(t, rig.writing(t))
		held.await(t)
		crash(t, rig, id)
		held.release(t)
		requireDelivery(t, rig.awaitDelivery(t, id), stepLoopEndDone, "ready", result)
		rig.requireTurns(t, 1)
	})
}

// TestDeliveryGateReadDuringShutdownEndsNothing answers no because the shutdown ended the read of its state. The
// execution stays open with its due row, for the restart.
func TestDeliveryGateReadDuringShutdownEndsNothing(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	rig.file(t, "limit.1", strconv.Itoa(probeResetUnix))
	id := rig.start(t, rig.writing(t))
	rig.awaitLimited(t, id)
	run := stepsRunOf(t, rig.steps, id)
	if err := run.do(t.Context(), func(context.Context) error {
		run.deliveryAllowed = func(ctx context.Context, _ string) bool {
			rig.steps.mu.Lock()
			rig.steps.loops[id]()
			rig.steps.mu.Unlock()
			<-ctx.Done()
			return false
		}
		return nil
	}); err != nil {
		t.Fatalf("set the gate: %v", err)
	}
	at := time.Unix(probeResetUnix, 0).Add(dueGrace)
	newDuePass(rig.store, rig.steps, &at).Pass(t.Context())
	<-run.runDone
	if row := stepRowOf(t, rig.steps, id); row.End != "" || !row.LoopLimited {
		t.Errorf("end %q limited %t, want the execution open and limited", row.End, row.LoopLimited)
	}
	if due := dueResumesOf(t, rig.stepsRig, id); len(due) != 1 {
		t.Errorf("due rows = %+v, want the one left for the restart", due)
	}
}

// TestDeliveryGateIsNotAskedOfOrdinarySteps sends back an ordinary step's failed return while the gate is closed.
func TestDeliveryGateIsNotAskedOfOrdinarySteps(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	rig.gate.set(true)
	rig.file(t, "return.1", `{"status":"finished","summary":"x"}`)
	rig.file(t, "return.2", `{"status":"accepted","summary":"ok"}`)
	start := rig.reading()
	start.DeliveryID = ""
	row := rig.run(t, start)
	requireDelivery(t, row, stepLoopEndDone, "accepted", `{"status":"accepted","summary":"ok"}`)
	rig.requireTurns(t, 2)
	if asked := rig.gate.asks(); len(asked) != 0 {
		t.Errorf("gate asked about %q, want no question about an ordinary step", asked)
	}
}

// appliedDriver is the driver of a re-adopted session: applied holds the write ids its history proves it took, and
// running how many prompts still wait for a turn end.
type appliedDriver struct {
	session.Driver
	applied []string
	running int
}

func (d appliedDriver) Applied(writeID string) bool { return slices.Contains(d.applied, writeID) }

func (d appliedDriver) UnansweredPrompts() int { return d.running }

// TestDeliveryGateRecoveryKeepsAppliedPrompts recovers stored prompts that a native session may have taken already. Such
// a prompt is settled whatever the gate says, and only an unsent one is refused.
func TestDeliveryGateRecoveryKeepsAppliedPrompts(t *testing.T) {
	t.Parallel()
	refused := &stepRun{stepRunConfig: stepRunConfig{
		id: deliveryID, delivery: true, deliveryAllowed: func(context.Context, string) bool { return false },
	}}
	for name, tc := range map[string]struct {
		observer StepObserver
		driver   appliedDriver
		want     []string
		err      error
	}{
		"allowed":                   {observer: nil, want: []string{"a", "b"}},
		"none sent, no turn":        {observer: refused, err: ErrDeliveryRefused},
		"none sent, turn running":   {observer: refused, driver: appliedDriver{running: 1}},
		"one already applied":       {observer: refused, driver: appliedDriver{applied: []string{"a"}}, want: []string{"a"}},
		"every one already applied": {observer: refused, driver: appliedDriver{applied: []string{"a", "b"}}, want: []string{"a", "b"}},
	} {
		live := &liveSession{observer: tc.observer, sess: &session.Attached{Driver: tc.driver}}
		prompts, err := sendable(t.Context(), live, []store.HolderPrompt{{WriteID: "a"}, {WriteID: "b"}})
		got := make([]string, 0, len(prompts))
		for _, prompt := range prompts {
			got = append(got, prompt.WriteID)
		}
		if !errors.Is(err, tc.err) || !slices.Equal(got, tc.want) {
			t.Errorf("%s: sendable = %q, %v, want %q, %v", name, got, err, tc.want, tc.err)
		}
	}
}
