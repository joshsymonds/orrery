package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// clashRound returns the recorded round of task 2 of the test batch at round that clashed with explanation, whose step ran.
func clashRound(round int64, explanation string) store.IntegrateRound {
	record := recordedRound(round, RoundClash, "", "", "")
	record.Explanation = explanation
	return record
}

// endedRound returns the recorded round of task 2 of the test batch at round whose step ended with explanation.
func endedRound(round int64, explanation string) store.IntegrateRound {
	record := recordedRound(round, RoundEnded, "", "", "")
	record.Explanation = explanation
	return record
}

// ranStep returns the row of the step of round of task 2 of the test batch, which ended done.
func ranStep(round int64) store.StepRow {
	return store.StepRow{ID: stepWork(2, round), End: "done"}
}

// TestIntegratorClashEndingNamesHowTheRoundsEnded: the rounds of a conflicting task end with the explanation of the round
// that clashed, or with the round that ended as the round before it did with no change and what it met. A clash after a
// failed round names the clash, the round it ended the rounds at.
func TestIntegratorClashEndingNamesHowTheRoundsEnded(t *testing.T) {
	t.Parallel()
	run := batchNode("cand-1", conflictLeftOut(), true).Run
	cases := []struct {
		name   string
		rounds []store.IntegrateRound
		steps  []store.StepRow
		want   string
	}{
		{
			name:   "a clash names its explanation",
			rounds: []store.IntegrateRound{clashRound(1, "both sides decide the title")},
			steps:  []store.StepRow{ranStep(1)},
			want:   "task integrator round 1 clashed: both sides decide the title",
		},
		{
			name: "a round with no verdict as the one before names the repeat",
			rounds: []store.IntegrateRound{
				signedRound(endedRound(1, "task integrator ended stopped"), "end stopped"),
				signedRound(endedRound(2, "task integrator ended stopped"), "end stopped"),
			},
			steps: []store.StepRow{ranStep(1), ranStep(2)},
			want: "task integrator round 2 ended as round 1 did, with no change: round 2 gave no verdict: " +
				"task integrator ended stopped",
		},
		{
			name: "a failed round as an earlier one names the repeat and its failure",
			rounds: []store.IntegrateRound{
				signedRound(recordedRound(1, RoundMerged, "m1", outcomeFailed, "one"), "gate test exit 1"),
				signedRound(
					recordedRound(2, RoundMerged, "m2", outcomeFailed, "lint failed at m2"),
					"gate lint exit 1",
				),
				signedRound(
					recordedRound(3, RoundMerged, "m3", outcomeFailed, "lint failed at m3"),
					"gate lint exit 1",
				),
			},
			steps: []store.StepRow{ranStep(1), ranStep(2), ranStep(3)},
			want:  "task integrator round 3 ended as round 2 did, with no change: lint failed at m3",
		},
		{
			name: "a clash after a failed round names the clash",
			rounds: []store.IntegrateRound{
				recordedRound(1, RoundMerged, "m1", outcomeFailed, "one"),
				clashRound(2, "both sides decide the title"),
			},
			steps: []store.StepRow{ranStep(1), ranStep(2)},
			want:  "task integrator round 2 clashed: both sides decide the title",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := TaskEnding(Rows{Rounds: tc.rounds, Steps: tc.steps}, run, 2)
			if got != tc.want {
				t.Errorf("TaskEnding = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestIntegratorClashEndingLeavesOutRoundsThatGoOn: no ending is named while the rounds go on, as when they are
// undecided, when a round gave no verdict or failed differently from the one before, when the task was composed, and
// when the rounds ended on a repeated round whose step never started, which leaves the task out as it was before.
func TestIntegratorClashEndingLeavesOutRoundsThatGoOn(t *testing.T) {
	t.Parallel()
	run := batchNode("cand-1", conflictLeftOut(), true).Run
	cases := []struct {
		name   string
		rounds []store.IntegrateRound
		steps  []store.StepRow
	}{
		{name: "no round is recorded"},
		{
			name: "a failed round is followed by an undecided one",
			rounds: []store.IntegrateRound{
				recordedRound(1, RoundMerged, "m1", outcomeFailed, "one"),
				recordedRound(2, RoundMerged, "m2", "", ""),
			},
			steps: []store.StepRow{ranStep(1), ranStep(2)},
		},
		{
			name:   "a round that composed the task is no ending",
			rounds: []store.IntegrateRound{recordedRound(1, RoundMerged, "m1", "composed", "")},
			steps:  []store.StepRow{ranStep(1)},
		},
		{
			name:   "one round that gave no verdict is no ending",
			rounds: []store.IntegrateRound{endedRound(1, "the task integrator did not start: no state directory")},
		},
		{
			name: "a repeated round whose step never started is no ending",
			rounds: []store.IntegrateRound{
				signedRound(endedRound(1, "the task integrator did not start: no state directory"), RoundNotStarted),
				signedRound(endedRound(2, "the task integrator did not start: no state directory"), RoundNotStarted),
			},
		},
		{
			name: "three failed rounds that each differ are no ending",
			rounds: []store.IntegrateRound{
				recordedRound(1, RoundMerged, "m1", outcomeFailed, "one"),
				recordedRound(2, RoundMerged, "m2", outcomeFailed, "two"),
				recordedRound(3, RoundMerged, "m3", outcomeFailed, "three"),
			},
			steps: []store.StepRow{ranStep(1), ranStep(2), ranStep(3)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := TaskEnding(Rows{Rounds: tc.rounds, Steps: tc.steps}, run, 2); got != "" {
				t.Errorf("TaskEnding = %q, want none", got)
			}
		})
	}
}
