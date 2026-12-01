package evidence

import "testing"

// TestGreenJudgedWithExitPassesOnItsVerdict checks the verdicts a judged run passes on. Passed takes no exit, so a
// green run whose capture exited non-zero passes on verdict holds and not on fails, and red stays as it was: it passes
// only on fails. A verdict of undetermined passes neither phase.
func TestGreenJudgedWithExitPassesOnItsVerdict(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		phase   string
		verdict string
		want    bool
	}{
		{name: "green holds passes", phase: PhaseGreen, verdict: VerdictHolds, want: true},
		{name: "green fails does not pass", phase: PhaseGreen, verdict: VerdictFails, want: false},
		{name: "green undetermined does not pass", phase: PhaseGreen, verdict: VerdictUndetermined, want: false},
		{name: "red fails passes", phase: PhaseRed, verdict: VerdictFails, want: true},
		{name: "red holds does not pass", phase: PhaseRed, verdict: VerdictHolds, want: false},
		{name: "red undetermined does not pass", phase: PhaseRed, verdict: VerdictUndetermined, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Passed(tc.phase, "", tc.verdict); got != tc.want {
				t.Errorf("Passed(%q, \"\", %q) = %t, want %t", tc.phase, tc.verdict, got, tc.want)
			}
		})
	}
}
