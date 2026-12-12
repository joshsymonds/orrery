package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestRulingStopTestRunEndSaysStopped: a test run a ruling stopped ends as stopped by that ruling, with its reason, and
// not as having run past its limit, though it was killed and timed out. A run whose output was not kept says so. A test
// run that timed out with no ruling still says it ran past its limit.
func TestRulingStopTestRunEndSaysStopped(t *testing.T) {
	t.Parallel()
	const reason = "its holder went quiet"
	killed := store.NodeCheck{State: store.NodeEnded, Limit: 60, Exit: -1, TimedOut: true}
	for _, tc := range []struct {
		name  string
		check store.NodeCheck
		want  string
	}{
		{
			name:  "a stopped run with its output kept",
			check: withStopped(killed, reason, "dump after quit\n"),
			want:  "Stopped by a ruling: its holder went quiet.",
		},
		{
			name:  "a stopped run with no output kept",
			check: withStopped(killed, reason, ""),
			want:  "Stopped by a ruling: its holder went quiet. No output was kept.",
		},
		{
			name:  "a run past its limit with no ruling",
			check: killed,
			want:  "Ran past its limit of 60 seconds and was killed.",
		},
	} {
		if got := testRunEnd(tc.check); got != tc.want {
			t.Errorf("%s: testRunEnd = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// withStopped returns check stopped by a ruling with reason, which keeps stdout as its output.
func withStopped(check store.NodeCheck, reason, stdout string) store.NodeCheck {
	check.Stopped = reason
	check.Stdout = stdout
	return check
}
