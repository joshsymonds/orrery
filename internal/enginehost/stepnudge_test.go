package enginehost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// errNudgeContinue is the error nudgeSessions returns from Continue when its continueErr is set to it.
var errNudgeContinue = errors.New("continue refused")

// stepNudgeDone is the structured return a read-only step's done turn ends with.
const stepNudgeDone = `{"status":"done"}`

// nudgeSessions is stepStartSessions that records each Interrupt and Continue text. Interrupt returns interruptErr and
// Continue returns continueErr. A Continue that succeeds stores the loop state its prompt carries, as Manager.Continue
// stores it with the prompt.
type nudgeSessions struct {
	*stepStartSessions

	nmu          sync.Mutex
	interrupted  []string
	continued    []StepPrompt
	interruptErr error
	continueErr  error
}

func (f *nudgeSessions) Release(context.Context, string) error {
	return errors.New("nudgeSessions: Release is not used")
}

func (f *nudgeSessions) Interrupt(_ context.Context, id string) error {
	f.nmu.Lock()
	defer f.nmu.Unlock()
	f.interrupted = append(f.interrupted, id)
	return f.interruptErr
}

func (f *nudgeSessions) Continue(ctx context.Context, id string, prompt StepPrompt) error {
	f.nmu.Lock()
	f.continued = append(f.continued, prompt)
	err := f.continueErr
	f.nmu.Unlock()
	if err != nil {
		return err
	}
	return storePromptLoop(ctx, f.writer, id, prompt)
}

// failInterrupts makes each later Interrupt return err.
func (f *nudgeSessions) failInterrupts(err error) {
	f.nmu.Lock()
	defer f.nmu.Unlock()
	f.interruptErr = err
}

// failContinues makes each later Continue return err.
func (f *nudgeSessions) failContinues(err error) {
	f.nmu.Lock()
	defer f.nmu.Unlock()
	f.continueErr = err
}

// interruptCount returns how many times Interrupt was called.
func (f *nudgeSessions) interruptCount() int {
	f.nmu.Lock()
	defer f.nmu.Unlock()
	return len(f.interrupted)
}

// continuedTexts returns the texts Continue was called with.
func (f *nudgeSessions) continuedTexts() []string {
	prompts := f.continuedPrompts()
	if len(prompts) == 0 {
		return nil
	}
	texts := make([]string, 0, len(prompts))
	for _, prompt := range prompts {
		texts = append(texts, prompt.Text)
	}
	return texts
}

// continuedPrompts returns a copy of the prompts Continue was called with, less the loop state each carried to the store,
// which the tests read from the store.
func (f *nudgeSessions) continuedPrompts() []StepPrompt {
	f.nmu.Lock()
	defer f.nmu.Unlock()
	prompts := make([]StepPrompt, 0, len(f.continued))
	for _, prompt := range f.continued {
		prompt.Loop = nil
		prompts = append(prompts, prompt)
	}
	return prompts
}

// stepNudgeFixture is a Steps over a real store and writer, with nudgeSessions. It is closed at cleanup.
type stepNudgeFixture struct {
	steps    *Steps
	sessions *nudgeSessions
	store    *store.Store
	writer   *Writer
}

// newStepNudgeFixture returns a fixture with one Steps.
func newStepNudgeFixture(t *testing.T) *stepNudgeFixture {
	t.Helper()
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	sessions := &nudgeSessions{stepStartSessions: &stepStartSessions{writer: writer}}
	steps := NewSteps(StepsConfig{
		Sessions:     sessions,
		Store:        s,
		Writer:       writer,
		Worktrees:    t.TempDir(),
		Environ:      []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		Logger:       slog.New(slog.DiscardHandler),
		GateStateDir: gateShortStateDir(t),
	})
	t.Cleanup(steps.Close)
	return &stepNudgeFixture{steps: steps, sessions: sessions, store: s, writer: writer}
}

// newStepNudgeGateFixture returns a stepNudgeFixture whose Steps runs gates: its pools grant at once, and its
// environment names a config home whose machine pool file declares the pools stepGateFileText's gate needs.
func newStepNudgeGateFixture(t *testing.T) *stepNudgeFixture {
	t.Helper()
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	home := t.TempDir()
	stepGateMachinePoolsFile(t, home, "pool_a", "pool_b", gates.DefaultPool)
	sessions := &nudgeSessions{stepStartSessions: &stepStartSessions{writer: writer}}
	steps := NewSteps(StepsConfig{
		Sessions:     sessions,
		Store:        s,
		Writer:       writer,
		Pools:        &fakeGatePools{},
		Worktrees:    t.TempDir(),
		Environ:      []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + home},
		Logger:       slog.New(slog.DiscardHandler),
		GateStateDir: gateShortStateDir(t),
	})
	t.Cleanup(steps.Close)
	return &stepNudgeFixture{steps: steps, sessions: sessions, store: s, writer: writer}
}

// stepNudgeGate is a gate whose end the test decides: it writes its pid, then blocks reading a FIFO, then prints a line
// and exits with exit. release writes the FIFO's one line, which ends the gate; its open waits for the gate's read to
// open the FIFO, so nothing is timed.
type stepNudgeGate struct {
	pidFile string
	fifo    string
	exit    int
}

// newStepNudgeGate makes the gate's FIFO in a directory of its own. At cleanup the FIFO is opened for writing without
// waiting, which ends a read a failed test left waiting.
func newStepNudgeGate(t *testing.T, exit int) stepNudgeGate {
	t.Helper()
	dir := t.TempDir()
	gate := stepNudgeGate{pidFile: filepath.Join(dir, "gate.pid"), fifo: filepath.Join(dir, "release"), exit: exit}
	if err := syscall.Mkfifo(gate.fifo, 0o600); err != nil {
		t.Fatalf("make the gate's FIFO: %v", err)
	}
	t.Cleanup(func() {
		if f, err := os.OpenFile(gate.fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = f.Close()
		}
	})
	return gate
}

// script returns the gate's shell script.
func (g stepNudgeGate) script() string {
	return fmt.Sprintf(`echo $$ > %q; read line < %q; echo gate ran; exit %d`, g.pidFile, g.fifo, g.exit)
}

// release ends the gate.
func (g stepNudgeGate) release(t *testing.T) {
	t.Helper()
	f, err := os.OpenFile(g.fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open the gate's FIFO: %v", err)
	}
	if _, err = f.WriteString("go\n"); err != nil {
		t.Fatalf("write the gate's FIFO: %v", err)
	}
	if err = f.Close(); err != nil {
		t.Fatalf("close the gate's FIFO: %v", err)
	}
}

// startGated starts a writing step in a fresh linked worktree whose gate is gate, returns its done return at the
// worktree's head, and waits for the gate to start. It returns the step's id.
func (f *stepNudgeFixture) startGated(t *testing.T, gate stepNudgeGate) string {
	t.Helper()
	linked := stepWorktreeTestAddLinked(t, stepGitTestRepo(t))
	gatesFile := filepath.Join(t.TempDir(), "gates.toml")
	stepGateWriteFile(t, gatesFile, stepGateFileText(stepGateShell(t), gate.script(), 300))
	id, err := f.steps.Start(t.Context(), stepGateNamedStart(linked, "unit", gatesFile))
	if err != nil {
		t.Fatalf("Start writing step: %v", err)
	}
	head := stepGitTestRun(t, linked, "rev-parse", "HEAD")
	raw := fmt.Sprintf(`{"status":%q,"commit":%q}`, stepLoopDone, head)
	f.sessions.first(t).Observer.Return(session.TurnEnded{StructuredOutput: []byte(raw)})
	stepCtlAwaitGatePid(t, engineOf(f.steps), gate.pidFile)
	return id
}

// start starts a read-only step at the head of a fresh repository and returns its id.
func (f *stepNudgeFixture) start(t *testing.T) string {
	t.Helper()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	id, err := f.steps.Start(t.Context(), stepStartReadOnly(repo, revision))
	if err != nil {
		t.Fatalf("Start read-only step: %v", err)
	}
	return id
}

// beginTurn reports to the step's observer that its session started a turn.
func (f *stepNudgeFixture) beginTurn(t *testing.T) {
	t.Helper()
	f.sessions.first(t).Observer.Event(session.Started{})
}

// endTurn ends the running turn as the session does: its event first, then its return, a done return. The loop handles
// the return on its own, so a test that acts on the outcome calls settle first.
func (f *stepNudgeFixture) endTurn(t *testing.T, isError bool) {
	t.Helper()
	observer := f.sessions.first(t).Observer
	observer.Event(session.TurnEnded{IsError: isError})
	observer.Return(session.TurnEnded{IsError: isError, StructuredOutput: []byte(stepNudgeDone)})
}

// settle returns once the loop of id has taken every return handed to it and has handled it. The loop takes returns in
// its select and handles each before it selects again, so an owner action that round-trips through the loop after the
// returns channel is empty is handled after the return.
func (f *stepNudgeFixture) settle(t *testing.T, id string) {
	t.Helper()
	f.steps.mu.Lock()
	run := f.steps.runs[id]
	f.steps.mu.Unlock()
	if run == nil {
		t.Fatalf("step %s has no running loop", id)
	}
	stepStartAwait(t, engineOf(f.steps, run), "the loop to take the turn end", func() bool {
		return len(run.returns) == 0
	})
	if err := run.do(t.Context(), func(context.Context) error { return nil }); err != nil {
		t.Fatalf("settle round trip: %v", err)
	}
	if err := f.writer.Commit(t.Context(), id, store.EngineTextClear{ID: id}); err != nil {
		t.Fatalf("settle writer: %v", err)
	}
}

// status returns the step row of id.
func (f *stepNudgeFixture) status(t *testing.T, id string) store.StepRow {
	t.Helper()
	row, err := f.steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	return row
}

// wantNoRound fails the test unless row stores no end, result or check.
func wantNoRound(t *testing.T, row store.StepRow) {
	t.Helper()
	if row.End != "" || row.Result != "" || len(row.Checks) != 0 {
		t.Errorf("stored end %q result %q checks %+v, want no round", row.End, row.Result, row.Checks)
	}
}

// wantContinued fails the test unless the session was continued with exactly want.
func wantContinued(t *testing.T, f *stepNudgeFixture, want []string) {
	t.Helper()
	if got := f.sessions.continuedTexts(); !reflect.DeepEqual(got, want) {
		t.Errorf("Continue texts = %q, want %q", got, want)
	}
}

func TestStepsNudgeHeldTurnEndedResumesWithTextAndNextTurnEndIsARound(t *testing.T) {
	t.Parallel()
	f := newStepNudgeFixture(t)
	id := f.start(t)
	f.beginTurn(t)
	if err := f.steps.Hold(t.Context(), id); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	f.endTurn(t, false)
	f.settle(t, id)

	if err := f.steps.Nudge(t.Context(), id, "owner text"); err != nil {
		t.Fatalf("Nudge of a held step whose turn ended: %v", err)
	}
	wantContinued(t, f, []string{"owner text"})
	if f.steps.Held(id) {
		t.Error("Held = true after Nudge, want false")
	}
	wantNoRound(t, f.status(t, id))

	f.beginTurn(t)
	f.endTurn(t, false)
	stepStartAwait(t, engineOf(f.steps), "the step to end", func() bool { return f.status(t, id).End != "" })
	if end := f.status(t, id).End; end != stepLoopEndDone {
		t.Errorf("end after the next turn end = %q, want an ordinary round ending %q", end, stepLoopEndDone)
	}
}

// TestStepsNudgeHeldTurnEndStillToComeResumesAtThatTurnEnd nudges a held step whose turn has not ended. The turn end
// is no round and is continued with the text, error or not.
func TestStepsNudgeHeldTurnEndStillToComeResumesAtThatTurnEnd(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		isError bool
	}{
		{name: "clean turn end"},
		{name: "error turn end", isError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newStepNudgeFixture(t)
			id := f.start(t)
			f.beginTurn(t)
			if err := f.steps.Hold(t.Context(), id); err != nil {
				t.Fatalf("Hold: %v", err)
			}

			if err := f.steps.Nudge(t.Context(), id, "owner text"); err != nil {
				t.Fatalf("Nudge of a held step: %v", err)
			}
			if got := f.sessions.continuedTexts(); len(got) != 0 {
				t.Fatalf("Continue texts before the held turn ends = %q, want none", got)
			}

			f.endTurn(t, tc.isError)
			f.settle(t, id)
			wantContinued(t, f, []string{"owner text"})
			if f.steps.Held(id) {
				t.Error("Held = true after the held turn ended, want false")
			}
			wantNoRound(t, f.status(t, id))
		})
	}
}

// TestStepsNudgeRunningTurnInterruptsAndContinuesInPlaceOfRound nudges a running turn. The interrupt lands, and the
// turn end, error or not, is continued with the text and stores no round.
func TestStepsNudgeRunningTurnInterruptsAndContinuesInPlaceOfRound(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		isError bool
	}{
		{name: "clean turn end"},
		{name: "error turn end", isError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newStepNudgeFixture(t)
			id := f.start(t)
			f.beginTurn(t)

			if err := f.steps.Nudge(t.Context(), id, "owner text"); err != nil {
				t.Fatalf("Nudge of a running turn: %v", err)
			}
			if got := f.sessions.interruptCount(); got != 1 {
				t.Fatalf("Interrupt calls = %d, want 1", got)
			}
			if f.steps.Held(id) {
				t.Error("Held = true after a nudge, want false")
			}

			f.endTurn(t, tc.isError)
			f.settle(t, id)
			wantContinued(t, f, []string{"owner text"})
			wantNoRound(t, f.status(t, id))

			f.beginTurn(t)
			f.endTurn(t, false)
			stepStartAwait(t, engineOf(f.steps), "the step to end", func() bool { return f.status(t, id).End != "" })
			if end := f.status(t, id).End; end != stepLoopEndDone {
				t.Errorf("end after the next turn end = %q, want %q", end, stepLoopEndDone)
			}
		})
	}
}

// TestStepsNudgeRunningTurnContinuesWithPendingWatchdogTextFirst checks that a turn end continued for an owner nudge
// carries the watchdog's pending text ahead of the owner's.
func TestStepsNudgeRunningTurnContinuesWithPendingWatchdogTextFirst(t *testing.T) {
	t.Parallel()
	f := newStepNudgeFixture(t)
	id := f.start(t)
	f.beginTurn(t)
	const watchdog = "watchdog nudge text"
	f.steps.mu.Lock()
	run := f.steps.runs[id]
	f.steps.mu.Unlock()
	run.nudge = watchdog

	if err := f.steps.Nudge(t.Context(), id, "owner text"); err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	f.endTurn(t, false)
	f.settle(t, id)

	texts := f.sessions.continuedTexts()
	if len(texts) != 1 {
		t.Fatalf("Continue texts = %q, want one continue", texts)
	}
	w := strings.Index(texts[0], watchdog)
	o := strings.Index(texts[0], "owner text")
	if w < 0 || o < 0 || w > o {
		t.Errorf("continued text %q, want the watchdog text then the owner's", texts[0])
	}
	wantNoRound(t, f.status(t, id))
}

func TestStepsNudgeInterruptErrorLeavesNothingPending(t *testing.T) {
	t.Parallel()
	f := newStepNudgeFixture(t)
	id := f.start(t)
	f.beginTurn(t)
	f.sessions.failInterrupts(errHoldInterrupt)

	err := f.steps.Nudge(t.Context(), id, "owner text")
	if !errors.Is(err, errHoldInterrupt) {
		t.Fatalf("Nudge = %v, want the interrupt error", err)
	}
	if f.steps.Held(id) {
		t.Error("Held = true after a failed nudge, want false")
	}

	f.endTurn(t, false)
	wantContinued(t, f, nil)
	stepStartAwait(t, engineOf(f.steps), "the step to end", func() bool { return f.status(t, id).End != "" })
	if end := f.status(t, id).End; end != stepLoopEndDone {
		t.Errorf("end = %q, want the clean turn end to be an ordinary round ending %q", end, stepLoopEndDone)
	}
}

// TestStepsNudgeWithNoTurnRunningStartsItsNextTurn nudges a step that runs no turn and is not held, as a step waiting
// for the steps it started is. Nothing is refused or interrupted: the words are sent at once, as the owner's, which
// starts the step's next turn, and that turn's end is an ordinary round.
func TestStepsNudgeWithNoTurnRunningStartsItsNextTurn(t *testing.T) {
	t.Parallel()
	f := newStepNudgeFixture(t)
	id := f.start(t)

	if err := f.steps.Nudge(t.Context(), id, "owner text"); err != nil {
		t.Fatalf("Nudge with no turn running: %v", err)
	}
	if got := f.sessions.interruptCount(); got != 0 {
		t.Errorf("Interrupt calls = %d, want none", got)
	}
	prompts := f.sessions.continuedPrompts()
	if len(prompts) != 1 || prompts[0].Text != "owner text" || prompts[0].Sender != store.PromptSenderOwner {
		t.Fatalf("Continue prompts = %+v, want the owner's text once", prompts)
	}
	if f.steps.Held(id) {
		t.Error("Held = true after a nudge, want false")
	}
	if row := f.status(t, id); row.LoopOwnerNudge != "" {
		t.Errorf("owner nudge %q left pending, want it sent", row.LoopOwnerNudge)
	}

	f.beginTurn(t)
	f.endTurn(t, false)
	stepStartAwait(t, engineOf(f.steps), "the step to end", func() bool { return f.status(t, id).End != "" })
	if end := f.status(t, id).End; end != stepLoopEndDone {
		t.Errorf("end after the nudge's turn = %q, want an ordinary round ending %q", end, stepLoopEndDone)
	}
}

// TestStepRunNudgeWithATurnEndHandedWaitsForIt nudges a run whose turn end has been handed to it and not yet taken. The
// words wait for that turn end, which is continued with them in place of a round, rather than starting a turn of their
// own ahead of it.
func TestStepRunNudgeWithATurnEndHandedWaitsForIt(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	f.run.returns <- session.TurnEnded{StructuredOutput: []byte(`{"status":"DONE"}`)}
	if err := f.run.nudgeOwner(t.Context(), "owner text"); err != nil {
		t.Fatalf("nudge with a turn end handed: %v", err)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("Continue texts before the turn end is taken = %q, want none", got)
	}
	f.start(t)
	f.loopSettled(t)
	if got := f.sessions.continuedTexts(); !reflect.DeepEqual(got, []string{"owner text"}) {
		t.Fatalf("Continue texts = %q, want the owner's text in place of the round", got)
	}
	wantNoRound(t, f.row(t))
}

func TestStepsNudgeEmptyTextIsRefused(t *testing.T) {
	t.Parallel()
	f := newStepNudgeFixture(t)
	id := f.start(t)
	f.beginTurn(t)

	err := f.steps.Nudge(t.Context(), id, "")
	if !errors.Is(err, ErrEmptyPrompt) {
		t.Fatalf("Nudge with empty text = %v, want ErrEmptyPrompt", err)
	}
	if got := f.sessions.interruptCount(); got != 0 {
		t.Errorf("Interrupt calls = %d, want none", got)
	}
}

func TestStepsNudgeUnknownIDErrorsWithErrNoStep(t *testing.T) {
	t.Parallel()
	f := newStepNudgeFixture(t)

	err := f.steps.Nudge(t.Context(), "no-such-step", "owner text")
	if !errors.Is(err, store.ErrNoStep) {
		t.Fatalf("Nudge of an unknown id = %v, want an error matching store.ErrNoStep", err)
	}
}

// TestStepsNudgeHeldContinueFailureEndsStepFailed checks that a held step's resume that cannot continue ends the step
// failed and returns the error.
func TestStepsNudgeHeldContinueFailureEndsStepFailed(t *testing.T) {
	t.Parallel()
	f := newStepNudgeFixture(t)
	id := f.start(t)
	f.beginTurn(t)
	if err := f.steps.Hold(t.Context(), id); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	f.endTurn(t, false)
	f.settle(t, id)
	f.sessions.failContinues(errNudgeContinue)

	err := f.steps.Nudge(t.Context(), id, "owner text")
	if !errors.Is(err, errNudgeContinue) {
		t.Fatalf("Nudge = %v, want the continue error", err)
	}
	if end := f.status(t, id).End; end != stepLoopEndFailed {
		t.Errorf("end = %q, want %q", end, stepLoopEndFailed)
	}
	// Each loop that ends is removed from loops and runs under mu, and then idle is broadcast, so the wait blocks on that
	// broadcast and checks the maps again after each one.
	f.steps.mu.Lock()
	for {
		_, inLoops := f.steps.loops[id]
		_, inRuns := f.steps.runs[id]
		if !inLoops && !inRuns {
			break
		}
		f.steps.idle.Wait()
	}
	f.steps.mu.Unlock()
}

// TestStepsHoldDropsPendingOwnerText holds a step after an owner nudge has interrupted its turn. The held turn's end
// continues nothing and stores no round.
func TestStepsHoldDropsPendingOwnerText(t *testing.T) {
	t.Parallel()
	f := newStepNudgeFixture(t)
	id := f.start(t)
	f.beginTurn(t)
	if err := f.steps.Nudge(t.Context(), id, "owner text"); err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	if err := f.steps.Hold(t.Context(), id); err != nil {
		t.Fatalf("Hold after the nudge: %v", err)
	}

	f.endTurn(t, false)
	f.settle(t, id)
	wantContinued(t, f, nil)
	wantNoRound(t, f.status(t, id))
	if !f.steps.Held(id) {
		t.Error("Held = false after the held turn ended, want true")
	}
}

// TestStepsHoldDuringGateRefusedPromptlyAndNudgeQueued checks that Hold refuses at once while a step runs its gate, with
// a refusal that names the nudge and the stop, and that Nudge returns at once with the words queued and stored. The gate
// sleeps forever, so a call that waited for the loop would never return.
func TestStepsHoldDuringGateRefusedPromptlyAndNudgeQueued(t *testing.T) {
	t.Parallel()
	f := newStepCtlFixture(t)
	linked := stepWorktreeTestAddLinked(t, stepGitTestRepo(t))
	pidFile := filepath.Join(t.TempDir(), "gate.pid")
	id := f.startGated(t, linked, pidFile)
	stepCtlAwaitGatePid(t, engineOf(f.steps), pidFile)

	err := f.steps.Hold(t.Context(), id)
	if !errors.Is(err, ErrStepGating) {
		t.Fatalf("Hold during the gate = %v, want ErrStepGating", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "nudge") || !strings.Contains(msg, "stop") {
		t.Errorf("Hold refusal %q, want it to name the nudge and the stop", msg)
	}
	if err := f.steps.Nudge(t.Context(), id, "owner text"); err != nil {
		t.Fatalf("Nudge during the gate = %v, want it queued", err)
	}
	if err := f.steps.Nudge(t.Context(), id, "more owner text"); err != nil {
		t.Fatalf("second Nudge during the gate = %v, want it queued", err)
	}
	stepStartAwait(t, engineOf(f.steps), "the queued words to be stored", func() bool {
		row, err := f.steps.Status(t.Context(), id)
		return err == nil && row.LoopOwnerNudge == "owner text\nmore owner text"
	})
	if row, err := f.steps.Status(t.Context(), id); err != nil || row.LoopStage != store.StepStageGate {
		t.Fatalf("stage = %q (%v), want the step still in its gate", row.LoopStage, err)
	}
}

// TestStepsNudgeDuringGateReachesTheStepsNextTurn nudges a step while its gate runs. The words wait for the gate, and once
// the gate's round is stored they continue the step, as the owner's, in place of that round's outcome: after a failed
// gate they follow the failed checks instead of a send-back, and after a passing gate they come instead of the end the
// judge would have given. The round is stored either way.
func TestStepsNudgeDuringGateReachesTheStepsNextTurn(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		exit   int
		failed bool
	}{
		{name: "failed gate", exit: 1, failed: true},
		{name: "passing gate", exit: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newStepNudgeGateFixture(t)
			gate := newStepNudgeGate(t, tc.exit)
			id := f.startGated(t, gate)

			if err := f.steps.Nudge(t.Context(), id, "owner text"); err != nil {
				t.Fatalf("Nudge during the gate: %v", err)
			}
			if got := f.sessions.continuedTexts(); len(got) != 0 {
				t.Fatalf("Continue texts while the gate runs = %q, want none", got)
			}
			gate.release(t)
			stepStartAwait(t, engineOf(f.steps), "the owner's words to reach the step", func() bool {
				return len(f.sessions.continuedPrompts()) > 0
			})
			// The fake records the prompt before it stores the prompt's loop state, so the loop is settled before the row
			// is read.
			f.settle(t, id)

			prompts := f.sessions.continuedPrompts()
			if len(prompts) != 1 || prompts[0].Sender != store.PromptSenderOwner ||
				!strings.HasSuffix(prompts[0].Text, "owner text") {
				t.Fatalf("Continue prompts = %+v, want one owner prompt that ends with the words", prompts)
			}
			if tc.failed != strings.Contains(prompts[0].Text, "Your return failed these checks:") {
				t.Errorf("prompt %q, want the failed checks named only after a failed gate", prompts[0].Text)
			}
			row := f.status(t, id)
			if row.End != "" || row.LoopOwnerNudge != "" || len(row.LoopFailures) != 0 {
				t.Fatalf(
					"end %q, pending words %q, rounds sent back %+v; want the step running, the words sent and no "+
						"send-back stored",
					row.End,
					row.LoopOwnerNudge,
					row.LoopFailures,
				)
			}
			var gateCheck *store.StepCheck
			for i := range row.Checks {
				if row.Checks[i].Name == stepLoopGateName {
					gateCheck = &row.Checks[i]
				}
			}
			if gateCheck == nil || gateCheck.Round != 1 || gateCheck.OK == tc.failed {
				t.Fatalf("checks = %+v, want the gate's round-1 check stored, passing %t", row.Checks, !tc.failed)
			}
		})
	}
}

// TestStepRunOwnerActionWaitingWhenGateBeginsIsRefused checks an owner action already waiting for the loop when a gate
// begins: the loop is not running, so the call can only be released by the gate.
func TestStepRunOwnerActionWaitingWhenGateBeginsIsRefused(t *testing.T) {
	t.Parallel()
	run := newStepRun(stepRunConfig{id: stepLoopID, logger: slog.New(slog.DiscardHandler), host: hostexec.NewLocal()})

	errs := make(chan error, 1)
	go func() {
		errs <- run.do(t.Context(), func(context.Context) error { return nil })
	}()
	run.beginGate()

	err := <-errs
	if !errors.Is(err, ErrStepGating) {
		t.Fatalf("owner action when the gate began = %v, want ErrStepGating", err)
	}
}

// TestStepRunOwnerNudgeWaitingWhenGateBeginsIsQueued checks an owner nudge already waiting for the loop when a gate
// begins: the gate releases it, and the words are queued beside the gate and stored, not refused.
func TestStepRunOwnerNudgeWaitingWhenGateBeginsIsQueued(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	errs := make(chan error, 1)
	go func() { errs <- f.run.deliverOwner(t.Context(), "owner text") }()
	f.run.beginGate()

	if err := <-errs; err != nil {
		t.Fatalf("owner nudge when the gate began = %v, want it queued", err)
	}
	f.settle(t)
	if row := f.row(t); row.LoopOwnerNudge != "owner text" {
		t.Fatalf("stored owner words = %q, want the queued words", row.LoopOwnerNudge)
	}
	if got := f.run.takeAfterRound(); got != "owner text" {
		t.Fatalf("words queued for the gate's round = %q, want the owner's", got)
	}
}

// TestStepRunLoopingVerdictStillNudgesAfterOwnerNudge checks that an owner nudge does not spend the watchdog's one
// nudge: a later looping verdict still interrupts and continues the step with the watchdog's text.
func TestStepRunLoopingVerdictStillNudgesAfterOwnerNudge(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictLooping, watchLoopDoing),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})

	ownerNudge := func(ctx context.Context) error { return f.run.nudgeOwner(ctx, "owner text") }
	if err := f.run.do(t.Context(), ownerNudge); err != nil {
		t.Fatalf("owner nudge: %v", err)
	}
	f.turnEnd(time.Minute, session.TurnEnded{IsError: true})
	if got := f.waitContinue(t); got != "owner text" {
		t.Fatalf("first continue = %q, want the owner's text", got)
	}

	f.event(time.Minute, session.Started{})
	f.tick(t, 6*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripPeriodic, watchVerdictLooping, watchLoopDoing, false, "nudge")
	if got := sessions.interruptedIDs(); len(got) != 2 {
		t.Fatalf("interrupts = %d, want 2: the owner's and the looping verdict's", len(got))
	}

	f.turnEnd(6*time.Minute, session.TurnEnded{IsError: true})
	watchLoopWait(t, f.done, "the watchdog continue", func() bool {
		return len(sessions.continuedTexts()) == 2
	})
	watchLoopWantContains(t, sessions.continuedTexts()[1], "periodic", watchLoopDoing)
}
