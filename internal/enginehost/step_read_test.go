package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Drive the loop's retry without sending another turn or waking the caller.
func stepReadClock(f *stepLoopFixture) *retryClock {
	clock := &retryClock{armed: make(chan armedRetry, 2)}
	f.run.afterReadError = func(d time.Duration) <-chan time.Time {
		fire, _ := clock.newTimer(d)
		return fire
	}
	return clock
}

func stepReadRetry(t *testing.T, f *stepLoopFixture, clock *retryClock) chan time.Time {
	t.Helper()
	f.loopSettled(t)
	if row := f.row(t); row.End != "" || len(f.sessions.continuedTexts()) != 0 {
		t.Fatalf("read failure ended or continued step: %+v", row)
	}
	select {
	case retry := <-clock.armed:
		if retry.d != callerEventRetry {
			t.Fatalf("retry after %v, want %v", retry.d, callerEventRetry)
		}
		return retry.fire
	default:
		t.Fatal("failed read left step open without a retry")
		return nil
	}
}

func TestStepReadRetryYield(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	f.run.goals = &Goals{DB: f.store, Wake: func() {}}
	// An unreadable open schedule makes the wake check fail.
	key := wakeKey(stepLoopID, wakeExplicit, "yield")
	f.commit(t, store.WakeWrite{Key: key, Version: 1, Data: []byte(`"unreadable"`)})
	clock := stepReadClock(f)
	f.start(t)
	f.run.Return(session.TurnEnded{})
	fire := stepReadRetry(t, f, clock)
	if row := f.row(t); row.LoopRound != 0 || len(row.Checks) != 0 {
		t.Fatalf("checked yield before reading wakes: %+v", row)
	}
	f.commit(t, store.WakeWrite{Key: key, Version: 2, Data: []byte("{}"), Finished: true})
	fire <- fixedClock()
	waitUntil(t, engineOf(f.run), "yield to reach schema check", func() bool {
		return len(f.sessions.continuedTexts()) != 0
	})
	f.loopSettled(t)
	row := f.row(t)
	if row.End != "" || row.LoopRound != 1 || len(row.Checks) != 1 || row.Checks[0].OK ||
		row.Checks[0].Name != stepLoopSchemaName || len(f.sessions.continuedTexts()) != 1 {
		t.Fatalf("want exactly one schema correction after recovery, got %+v", row)
	}
	clock.noRetryArmed(t)
}

func TestStepReadRetryGoal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, data string }{
		{"load", `"unreadable"`},
		{"observe", `{"id":"g","session":"` + stepLoopID + `","status":"waiting","wakeId":"missing"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newStepLoopFixture(t, nil)
			f.run.goals = &Goals{DB: f.store, Wake: func() {}}
			f.commit(t, store.GoalWrite{ID: stepLoopID, Version: 1, Active: true, Data: []byte(tc.data)})
			clock := stepReadClock(f)
			_, done := f.start(t)
			raw := json.RawMessage(`{"status":"DONE"}`)
			f.run.Return(session.TurnEnded{StructuredOutput: raw})
			fire := stepReadRetry(t, f, clock)
			f.commit(t, store.GoalWrite{ID: stepLoopID, Version: 2, Data: []byte(`{"id":"g","status":"complete"}`)})
			fire <- fixedClock()
			waitRunEnd(t, done)
			row := f.row(t)
			if row.End != stepLoopEndDone || row.Result != string(raw) || row.LoopRound != 1 ||
				len(row.Checks) != 1 || !row.Checks[0].OK {
				t.Fatalf("want original done return checked once, got %+v", row)
			}
			clock.noRetryArmed(t)
		})
	}
}

type failingPendingSteps struct {
	StepStore
	failures int
}

func (s *failingPendingSteps) PendingSteps(ctx context.Context, id string) ([]store.PendingStep, error) {
	if s.failures > 0 {
		s.failures--
		return nil, errors.New("pending steps unavailable")
	}
	return s.StepStore.PendingSteps(ctx, id)
}

func TestStepReadRetryStoredReturn(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	f.run.store = &failingPendingSteps{StepStore: f.store, failures: 2}
	const result = `{"status":"blocked"}`
	row := f.commit(t,
		store.StepReturn{ID: stepLoopID, Result: result, Checks: []store.StepCheck{
			{Round: 1, Name: stepLoopSchemaName, OK: true},
		}},
		store.StepLoop{ID: stepLoopID, Round: 1},
	)
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Returned: true}, Found: true})
	clock := stepReadClock(f)
	_, done := f.start(t)
	stepReadRetry(t, f, clock) <- fixedClock()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case second := <-clock.armed:
		if second.d != callerEventRetry {
			t.Fatalf("second retry after %v, want %v", second.d, callerEventRetry)
		}
		second.fire <- fixedClock()
	case <-done:
		t.Fatal("step ended before the second retry")
	case <-guard:
		t.Fatal("second PendingSteps failure did not arm another retry")
	}
	waitRunEnd(t, done)
	got := f.row(t)
	if got.End != stepLoopEndReturned || got.Status != "blocked" || got.Result != result ||
		got.LoopRound != 1 || len(got.Checks) != 1 {
		t.Fatalf("want stored return settled without another round, got %+v", got)
	}
	clock.noRetryArmed(t)
}

func TestStepReadRetrySupersededByNudge(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	f.run.store = &failingPendingSteps{StepStore: f.store, failures: 1}
	clock := stepReadClock(f)
	_, done := f.start(t)
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"blocked"}`)})
	fire := stepReadRetry(t, f, clock)
	if err := f.run.do(t.Context(), func(ctx context.Context) error {
		return f.run.nudgeOwner(ctx, "continue")
	}); err != nil {
		t.Fatal(err)
	}
	// No turn has started yet. The prompt alone must retire the retry.
	if err := f.run.do(t.Context(), func(context.Context) error {
		if f.run.retryAt != nil {
			return errors.New("retry still armed after owner prompt")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fire <- fixedClock()
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	waitRunEnd(t, done)
	row := f.row(t)
	texts := f.sessions.continuedTexts()
	if row.End != stepLoopEndDone || row.LoopRound != 1 || len(texts) != 1 || texts[0] != "continue" {
		t.Fatalf("want only owner prompt and new turn, got %q and %+v", texts, row)
	}
	clock.noRetryArmed(t)
}
