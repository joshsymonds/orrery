package delivery

import (
	"errors"
	"os"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// A result that could not be saved is still owed after withdrawal. No
// publication, model or second command is authorized by recording it.
func TestWithdrawalKeepsAnOutstandingCapture(t *testing.T) {
	f := newCheckFixture(t, "echo seen", nil)
	f.startCapture(t)
	f.writes.Fail(func(store.Call) bool { _, err := os.Stat(f.runs); return err == nil }, errors.New("write lost"))
	f.settle(t)
	f.wantRecovery(t, true)
	s := f.state(t)
	s.Invocations[0].State = ended
	if err := s.execution(withdrawn); err != nil {
		t.Fatal(err)
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	f.wantRuns(t, 1)
	final := f.state(t)
	if len(final.Invocations) != 1 || len(final.Releases) != 0 || len(final.Observations) != 1 ||
		final.Observations[0].Evidence.Text != "seen\n" {
		t.Fatalf("after withdrawal: %v", final.Design)
	}
}
