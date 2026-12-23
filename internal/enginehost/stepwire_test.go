package enginehost

import (
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// stepWireFixture is a Steps configured with a Haiku caller and a clock the test sets by hand.
type stepWireFixture struct {
	steps    *Steps
	sessions *stepStartSessions
	store    *store.Store
	clock    *idleClock
}

// newStepWireFixture returns a fixture whose Steps calls haiku for a step's purpose, with nil meaning none.
func newStepWireFixture(t *testing.T, haiku *Haiku) *stepWireFixture {
	t.Helper()
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	clock := newIdleClock()
	sessions := &stepStartSessions{writer: writer}
	steps := NewSteps(StepsConfig{
		Sessions:  sessions,
		Store:     s,
		Writer:    writer,
		Worktrees: t.TempDir(),
		Environ:   []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		Logger:    slog.New(slog.DiscardHandler),
		Haiku:     haiku,
		Now:       clock.now,
	})
	// Close cancels each loop and each purpose call, and waits for them, so none writes to a directory its test is
	// removing.
	t.Cleanup(steps.Close)
	return &stepWireFixture{steps: steps, sessions: sessions, store: s, clock: clock}
}

// TestStepsStartWiresItsRun checks that a started step's run reads the Steps' clock and holds the start's prompt.
func TestStepsStartWiresItsRun(t *testing.T) {
	t.Parallel()
	f := newStepWireFixture(t, nil)
	f.clock.advance(90 * time.Second)
	start := stepStartWriting(stepWorktreeTestAddLinked(t, stepGitTestRepo(t)))
	start.Prompt = "the first prompt"
	if _, err := f.steps.Start(t.Context(), start); err != nil {
		t.Fatalf("Start: %v", err)
	}
	run, ok := f.sessions.first(t).Observer.(*stepRun)
	if !ok {
		t.Fatal("the step's observer is not a stepRun")
	}
	if got, want := run.now(), f.clock.now(); !got.Equal(want) {
		t.Errorf("run clock reads %v, want the injected clock %v", got, want)
	}
	if run.prompt != "the first prompt" {
		t.Errorf("run prompt is %q, want the start's prompt", run.prompt)
	}
}
