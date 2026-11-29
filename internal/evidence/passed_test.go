package evidence

import "testing"

func TestPassed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		phase       string
		notCaptured string
		verdict     string
		want        bool
	}{
		{
			name:    "red with fails passes",
			phase:   PhaseRed,
			verdict: VerdictFails,
			want:    true,
		},
		{
			name:    "red with holds fails",
			phase:   PhaseRed,
			verdict: VerdictHolds,
			want:    false,
		},
		{
			name:    "green with holds passes",
			phase:   PhaseGreen,
			verdict: VerdictHolds,
			want:    true,
		},
		{
			name:    "green with fails fails",
			phase:   PhaseGreen,
			verdict: VerdictFails,
			want:    false,
		},
		{
			name:    "red with an empty verdict fails",
			phase:   PhaseRed,
			verdict: "",
			want:    false,
		},
		{
			name:    "green with an empty verdict fails",
			phase:   PhaseGreen,
			verdict: "",
			want:    false,
		},
		{
			name:    "red with an unknown verdict fails",
			phase:   PhaseRed,
			verdict: "maybe",
			want:    false,
		},
		{
			name:    "green with an unknown verdict fails",
			phase:   PhaseGreen,
			verdict: "maybe",
			want:    false,
		},
		{
			name:        "red not captured fails whatever the verdict",
			phase:       PhaseRed,
			notCaptured: "could not start",
			verdict:     VerdictFails,
			want:        false,
		},
		{
			name:        "green not captured fails whatever the verdict",
			phase:       PhaseGreen,
			notCaptured: "killed at its limit",
			verdict:     VerdictHolds,
			want:        false,
		},
		{
			name:    "unknown phase fails",
			phase:   "blue",
			verdict: VerdictFails,
			want:    false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Passed(tc.phase, tc.notCaptured, tc.verdict); got != tc.want {
				t.Errorf("Passed(%q, %q, %q) = %t, want %t",
					tc.phase, tc.notCaptured, tc.verdict, got, tc.want)
			}
		})
	}
}

// TestGreenPassesOnVerdict checks that green passes on the verdict alone. The capture's exit is no input of Passed, so a
// green run whose judge finds the conclusion holds passes whether its capture exited 0 or 1, as a capture that answers
// several briefs exits for all of their tests together. A green run whose conclusion fails does not pass, nor does a
// green run that was not captured, and red keeps passing on fails alone.
func TestGreenPassesOnVerdict(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		phase       string
		notCaptured string
		verdict     string
		want        bool
	}{
		{
			name:    "green with holds passes whether the capture exited 0 or 1",
			phase:   PhaseGreen,
			verdict: VerdictHolds,
			want:    true,
		},
		{
			name:    "green with fails does not pass",
			phase:   PhaseGreen,
			verdict: VerdictFails,
			want:    false,
		},
		{
			name:        "green not captured with holds does not pass",
			phase:       PhaseGreen,
			notCaptured: "killed at its limit",
			verdict:     VerdictHolds,
			want:        false,
		},
		{
			name:    "red with fails passes",
			phase:   PhaseRed,
			verdict: VerdictFails,
			want:    true,
		},
		{
			name:    "red with holds does not pass",
			phase:   PhaseRed,
			verdict: VerdictHolds,
			want:    false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Passed(tc.phase, tc.notCaptured, tc.verdict); got != tc.want {
				t.Errorf("Passed(%q, %q, %q) = %t, want %t",
					tc.phase, tc.notCaptured, tc.verdict, got, tc.want)
			}
		})
	}
}
