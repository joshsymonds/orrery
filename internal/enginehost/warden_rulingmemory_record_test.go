package enginehost

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// rulingRecordStore is the warden's store in the ruling-record tests: the warden's fake store, with the run rulings the
// warden writes recorded in order. addErr, when set, is what AddRunRuling returns instead.
type rulingRecordStore struct {
	*wardenFakeStore
	rulingMu sync.Mutex
	rulings  []store.RunRuling
	addErr   error
}

// AddRunRuling records ruling, or returns addErr and records nothing.
func (s *rulingRecordStore) AddRunRuling(_ context.Context, ruling store.RunRuling) (int64, error) {
	s.rulingMu.Lock()
	defer s.rulingMu.Unlock()
	if s.addErr != nil {
		return 0, s.addErr
	}
	s.rulings = append(s.rulings, ruling)
	return int64(len(s.rulings)), nil
}

// rulingsRecorded returns the run rulings the warden wrote, in order.
func (s *rulingRecordStore) rulingsRecorded() []store.RunRuling {
	s.rulingMu.Lock()
	defer s.rulingMu.Unlock()
	return slices.Clone(s.rulings)
}

// rulingCommands is the command runs of the ruling-record tests: each Stop succeeds.
type rulingCommands struct{}

// Stop ends command run id as stopped, and returns nil.
func (rulingCommands) Stop(context.Context, string, string) error { return nil }

// newRulingRecordWarden returns the warden of newWardenTest, whose store records the run rulings the warden writes, and
// the fakes it acts on.
func newRulingRecordWarden(t *testing.T) (*Warden, *wardenTestFakes, *rulingRecordStore) {
	t.Helper()
	w, f := newWardenTest(t)
	records := &rulingRecordStore{wardenFakeStore: f.wardenStore}
	w.cfg.Store = records
	w.cfg.Commands = rulingCommands{}
	return w, f, records
}

// TestRulingMemoryRecordWardenRulingStoredOnce checks that each let_run, rerun, move and stop the warden carries out on
// a run with no task is stored once: who is the warden, the run's epic, the failure point that woke it, the choice and
// its reason. A let_run's next look is its delay after the wake; the others have none.
func TestRulingMemoryRecordWardenRulingStoredOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		run      grants.BoardRun
		result   string
		choice   WardenChoice
		reason   string
		nextLook time.Time
	}{
		{
			name: "let_run",
			run:  choiceRun("g-warden", []string{"go", "test", "./..."}),
			result: `{"status":"done","choice":"let_run","run":"g-warden","nextCheckSeconds":120,` +
				`"reason":"still moving"}`,
			choice:   WardenLetRun,
			reason:   "still moving",
			nextLook: wardenTestTime().Add(2 * time.Minute),
		},
		{
			name: "rerun",
			run:  choiceRun("g-warden", []string{"go", "test", "./..."}),
			result: `{"status":"done","choice":"rerun","run":"g-warden",` +
				`"reason":"the run hung on a lock the host holds"}`,
			choice: WardenRerun,
			reason: "the run hung on a lock the host holds",
		},
		{
			name: "move",
			run:  choiceRun("g-warden", []string{"go", "test", "./..."}),
			result: `{"status":"done","choice":"move","run":"g-warden","host":"other",` +
				`"reason":"box has no memory left for this run"}`,
			choice: WardenMove,
			reason: "box has no memory left for this run",
		},
		{
			name:   "stop",
			run:    commandRulingRun("g-warden", "c1", []string{"make", "check"}),
			result: `{"status":"done","choice":"stop","run":"g-warden","reason":"the run hung"}`,
			choice: WardenStop,
			reason: "the run hung",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w, f, records := newRulingRecordWarden(t)
			f.broker.running = []grants.BoardRun{tc.run}
			f.steps.queue(wardenDoneRow(tc.result))
			wakeExceptionalRun(t, w, "g-warden")
			want := []store.RunRuling{{
				Grant: "g-warden", Epic: "epic-a", At: wardenTestTime(), Who: WardenMaker,
				Woke: "the failure point, 8m0s after its start", Choice: string(tc.choice), Reason: tc.reason,
				NextLook: tc.nextLook,
			}}
			if got := records.rulingsRecorded(); !slices.Equal(got, want) {
				t.Errorf("run rulings = %+v, want %+v", got, want)
			}
		})
	}
}

// TestRulingMemoryRecordWardenRefusedRulingStoresNothing checks that a let_run the broker refuses is not carried out,
// so it stores no run ruling, and that the refusal is the outcome the next step is told.
func TestRulingMemoryRecordWardenRefusedRulingStoresNothing(t *testing.T) {
	t.Parallel()
	w, f, records := newRulingRecordWarden(t)
	f.broker.running = []grants.BoardRun{choiceRun("g-warden", []string{"go", "test", "./..."})}
	f.broker.refuse = errors.New("grant g-warden: run not running")
	f.steps.queue(wardenDoneRow(
		`{"status":"done","choice":"let_run","run":"g-warden","nextCheckSeconds":120,"reason":"still moving"}`,
	))
	wakeExceptionalRun(t, w, "g-warden")
	expectLastOutcome(t, w, f, "let_run refused: grant g-warden: run not running")
	if got := records.rulingsRecorded(); len(got) != 0 {
		t.Errorf("run rulings = %+v, want none for a refused let_run", got)
	}
}

// TestRulingMemoryRecordWardenFailedWriteChangesNothing checks that a run ruling the store cannot write is logged and
// changes nothing about the let_run carried out: the broker looks at the run again, and the next step is told it did.
func TestRulingMemoryRecordWardenFailedWriteChangesNothing(t *testing.T) {
	t.Parallel()
	w, f, records := newRulingRecordWarden(t)
	records.addErr = errors.New("database is locked")
	f.broker.running = []grants.BoardRun{choiceRun("g-warden", []string{"go", "test", "./..."})}
	f.steps.queue(wardenDoneRow(
		`{"status":"done","choice":"let_run","run":"g-warden","nextCheckSeconds":120,"reason":"still moving"}`,
	))
	wakeExceptionalRun(t, w, "g-warden")
	if want := []wardenLookAgain{{grant: "g-warden", after: 2 * time.Minute}}; !slices.Equal(f.broker.looked(), want) {
		t.Errorf("looks = %+v, want %+v", f.broker.looked(), want)
	}
	expectLastOutcome(t, w, f, "let_run: g-warden looked at again in 2m0s")
	if got := records.rulingsRecorded(); len(got) != 0 {
		t.Errorf("run rulings = %+v, want none when the write fails", got)
	}
}
