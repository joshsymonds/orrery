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
}
