package enginehost

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestWatchMeasuredDurationsInTheMonitorPrompt makes a monitor call for a step offered escalate and asserts the monitor's
// input holds the repository's measured command durations under their own heading, one line each, and the rulings the
// escalation gives, and that the policy no longer calls a command running a few minutes churn. A repository with no
// measured durations has the line that says None.
func TestWatchMeasuredDurationsInTheMonitorPrompt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		durations []string
		want      string
	}{
		{
			name:      "durations given",
			durations: []string{"go test ./internal/enginehost/: 3m10s", "make integration: 7m40s"},
			want: "<measured_durations>\nThis repository's measured command durations:\n" +
				"go test ./internal/enginehost/: 3m10s\nmake integration: 7m40s\n</measured_durations>",
		},
		{
			name: "no durations",
			want: "<measured_durations>\nThis repository's measured command durations:\nNone.\n</measured_durations>",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rulings := []string{"T3 rerun (escalated): make integration cut at 9m"}
			escalation := func(context.Context) (StepEscalation, error) {
				return StepEscalation{Offered: true, Rulings: rulings, Durations: tc.durations}, nil
			}
			clock := &watchLoopClock{at: watchEpoch()}
			haiku := watchEvidenceProgressing(1)
			r := watchEvidenceRun(clock, haiku, stepRunConfig{escalation: escalation})
			clock.set(time.Minute)
			input := watchEvidenceCall(t, r, haiku)
			watchLoopWantContains(t, input,
				tc.want,
				"<rulings>\nT3 rerun (escalated): make integration cut at 9m\n</rulings>",
			)
			if strings.Contains(input, "few minutes") {
				t.Fatalf("the monitor's policy still calls a command running a few minutes churn:\n%s", input)
			}
		})
	}
}
