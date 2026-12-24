package delivery

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/knowledge"
)

func TestCheckWithoutExitRemainsUnknown(t *testing.T) {
	f := newCheckFixture(t, "exit 0", nil)
	s := f.state(t)
	s.Agreements[0].Repository = t.TempDir()
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	s = f.state(t)
	if s.Observations[0].GetExitCode() != capture.NoExit {
		t.Fatal("expected no execution")
	}
	cond := knowledge.WithConditions(s.Design).Changes[0].Conditions
	if cond[len(cond)-1].Value != nil {
		t.Errorf(
			"no execution projected as %v, observation %v",
			cond[len(cond)-1],
			s.Observations[0].Evidence.Limitations,
		)
	}
}
