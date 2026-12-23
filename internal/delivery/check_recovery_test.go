package delivery

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestRecoveryAmendInterrupted(t *testing.T) {
	f := newCheckFixture(t, "exit 0", nil)
	s := f.state(t)
	// Stopped controller left a started check. The owner has since amended the agreement.
	s.Candidates[0].RunningCheck = "check/fixed/0"
	s.History = append(s.History, &v1.HistoryEntry{Cause: checkStarted, Detail: "check/fixed/0", Generation: 1})
	command := s.agreement().Checks[0]
	s.Generation = 2
	s.Execution = paused
	s.Agreements = append(
		s.Agreements,
		&v1.AgreeRequest{
			DesignId:           s.id,
			Repository:         s.agreement().Repository,
			Base:               s.agreement().Base,
			ExpectedGeneration: 1,
		},
	)
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	s = f.state(t)
	if err := f.stopWork(t.Context(), s, "check/fixed/0"); err != nil {
		t.Fatal(err)
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	f.settle(t)
	f.wantRuns(t, 0)
	o := f.outcome(t)
	if o.Generation != 1 || len(o.Argv) != 3 || o.Argv[2] != command || o.GetExitCode() >= 0 {
		t.Fatal("incorrect interrupted outcome", o)
	}
}
