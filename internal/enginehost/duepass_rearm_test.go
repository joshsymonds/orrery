package enginehost

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// addLimitedProbeStep stores an open step row of id that a limit with no known reset holds since since, in the loop
// stage a limit sets, so its probe row is due and the store holds the step limited with no reset.
func addLimitedProbeStep(t *testing.T, st *store.Store, id string, since time.Time) {
	t.Helper()
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepAdd{
			ID: id, Agent: "implementer", Prompt: "synthetic prompt", Schema: "{}", Workspace: duePassRepo,
			ReadOnly: true, DoneValue: "done",
		},
		store.StepLoop{ID: id, Limited: true, Stage: store.StepStageLimited},
	}, since); err != nil {
		t.Fatalf("add limited step %s: %v", id, err)
	}
}

// endingSteps is the DueSteps of a step that ends while its probe resume is in flight: its ProbeResume ends the step in
// the store, then answers not running, as a step that ended by then would.
type endingSteps struct {
	st    *store.Store
	at    time.Time
	calls int
}

// AutoResume answers not running: the tests of endingSteps use probe rows only.
func (e *endingSteps) AutoResume(context.Context, string, time.Time) error {
	return ErrStepNotRunning
}

// ProbeResume counts the call, ends the step in the store, and answers not running.
func (e *endingSteps) ProbeResume(ctx context.Context, id string, _ time.Time) error {
	e.calls++
	if err := e.st.ApplyEngine(ctx, []store.EngineOp{
		store.StepEnd{ID: id, End: "done", Status: "passed"},
	}, e.at); err != nil {
		return err
	}
	return ErrStepNotRunning
}

// TestDuePassRearmsProbeRow covers R4: a probe row whose step a resume finds not running or not limited stays due while
// the store holds the step limited with no known reset, and is tried again through its backoff, while a row whose step
// has ended closes.
func TestDuePassRearmsProbeRow(t *testing.T) {
	t.Parallel()
	answers := []struct {
		name string
		err  error
	}{
		{name: "not running", err: ErrStepNotRunning},
		{name: "not limited", err: ErrStepNotLimited},
	}
	for _, answer := range answers {
		t.Run(answer.name+" on an open limited row keeps it due at its backoff, then resumes", func(t *testing.T) {
			t.Parallel()
			st, _ := openStore(t)
			since := time.Unix(duePassStamp, 0)
			addLimitedProbeStep(t, st, duePassStep, since)
			steps := &scriptedDueSteps{err: answer.err}
			firstAt := since.Add(callRetryWait(1))
			at := firstAt
			pass := probePass(st, steps, &at, &fixedReadings{readings: []ledger.Reading{}})

			next, due := pass.pass(t.Context())
			if len(steps.calls) != 1 {
				t.Fatalf("probe resumes at the first backoff = %+v, want one", steps.calls)
			}
			rows := allDueRows(t, st)
			if len(rows) != 1 || rows[0].Since.Unix() != firstAt.Unix() || rows[0].Chain != 2 {
				t.Fatalf("due rows after the refused resume = %+v, want one probe row since %d at chain 2",
					rows, firstAt.Unix())
			}
			wantNext := firstAt.Add(callRetryWait(2))
			if !due || !next.Equal(wantNext) {
				t.Fatalf("next pass = %v, %v; want %v, true", next, due, wantNext)
			}

			at = wantNext.Add(-time.Second)
			pass.Pass(t.Context())
			if len(steps.calls) != 1 {
				t.Fatalf("probe resumes before the next backoff = %+v, want none more", steps.calls)
			}
			at = wantNext
			steps.err = nil
			pass.Pass(t.Context())
			want := dueStepCall{id: duePassStep, resets: firstAt.Unix(), probe: true}
			if len(steps.calls) != 2 || steps.calls[1] != want {
				t.Fatalf("probe resumes at the next backoff = %+v, want a second probe resume %+v", steps.calls, want)
			}
		})
	}

	t.Run("ended step closes its row", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		since := time.Unix(duePassStamp, 0)
		addLimitedProbeStep(t, st, duePassStep, since)
		firstAt := since.Add(callRetryWait(1))
		steps := &endingSteps{st: st, at: firstAt}
		at := firstAt
		pass := probePass(st, steps, &at, &fixedReadings{readings: []ledger.Reading{}})

		pass.Pass(t.Context())
		if steps.calls != 1 {
			t.Fatalf("probe resumes of a step that ends in flight = %d, want one", steps.calls)
		}
		if rows := allDueRows(t, st); len(rows) != 0 {
			t.Fatalf("due rows after the ended step's resume = %+v, want none", rows)
		}
		at = firstAt.Add(callRetryWait(2))
		pass.Pass(t.Context())
		if steps.calls != 1 {
			t.Fatalf("probe resumes after the backoff of the closed row = %d, want one", steps.calls)
		}
	})
}
