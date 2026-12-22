package planner

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

type assignedStore struct{ *store.Store }

func (assignedStore) Assignment(context.Context, string) (*enginev1.EngineerAssignment, error) {
	return &enginev1.EngineerAssignment{
		Writer:       "feature",
		WriterReason: "One script with one observation",
		Gate:         "check",
		Files:        []string{"runner.go"},
		AdditionalEvidence: []*enginev1.EvidenceItem{{
			Kind: "capture", Capture: []string{"scripts/bench"}, Limit: 60,
			Conclusion: "the runner stays fast", Judge: "a judge", BaselineShows: "ok",
		}},
	}, nil
}

func TestCommissionWithoutPlanningRole(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "fresh", true: "interrupted"}[restart], func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := openRunnerStore(t)
			repeated := runnerEvidenceItem()
			repeated.Conclusion = "the runner runs twice"
			if err := s.CreateEpic(
				ctx,
				store.ChangeRow{
					ID:         runnerEpicID,
					Repository: runnerRepo,
					Title:      "Commission",
					Approved:   "approved",
					Intent:     "Run",
					Approach:   "One command",
					Phase:      "accepted",
					Created:    claimedAt().Add(-time.Minute),
					Changed:    claimedAt(),
					Requirements: []store.ChangeRequirement{
						{ID: "R1", Text: "Command works", Item: runnerEvidenceItem()},
						{ID: "R2", Text: "Command repeats", Item: repeated},
					},
				},
			); err != nil {
				t.Fatal(err)
			}
			steps := newFakeSteps()
			cfg := recoverConfig(s, steps, func() (string, error) { return "", errors.New("no planner role") })
			cfg.Store = assignedStore{s}
			r := New(cfg)
			if restart {
				if _, err := s.ClaimTurn(ctx, runnerEpicID, claimedAt()); err != nil {
					t.Fatal(err)
				}
				r.Recover(ctx)
			}
			r.Pass(ctx)
			r.WaitTurns()
			row := epicOf(t, s)
			if len(steps.started()) != 0 || len(row.Turns) != 1 || !row.Turns[0].Assigned() || len(row.Tasks) != 1 ||
				row.Tasks[0].Writer != "feature" || row.Parked != "" {
				t.Fatalf(
					"commission did not settle once: %+v, %d tasks, park %s",
					row.Turns,
					len(row.Tasks),
					row.Parked,
				)
			}
			// The supplementary proof follows every required one and claims no Requirement.
			task := row.Tasks[0]
			conclusions := make([]string, 1, 1+len(task.AdditionalEvidence))
			conclusions[0] = task.Evidence.Conclusion
			for _, item := range task.AdditionalEvidence {
				conclusions = append(conclusions, item.Conclusion)
			}
			want := []string{"the runner runs", "the runner runs twice", "the runner stays fast"}
			if !slices.Equal(conclusions, want) || !slices.Equal(task.Requirements, []string{"R1", "R2"}) {
				t.Fatalf("proofs %q for Requirements %q", conclusions, task.Requirements)
			}
		})
	}
}
