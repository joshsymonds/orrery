package delivery

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
)

func TestCaptureWithoutExitRemainsUnknown(t *testing.T) {
	f := newCheckFixture(t, "exit 0", nil)
	s := f.state(t)
	s.Agreements[0].Repository = t.TempDir()
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	f.startCapture(t)
	f.settle(t)
	s = f.state(t)
	if s.Observations[0].GetExitCode() != capture.NoExit {
		t.Fatal("expected no execution")
	}
	if s.Attempts[0].Status.Phase != uncertain {
		t.Fatal(s.Attempts)
	}
}
