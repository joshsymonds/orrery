package planner

import (
	"context"
	"errors"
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
	}, nil
}

func TestCommissionWithoutPlanningRole(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "fresh", true: "interrupted"}[restart], func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := openRunnerStore(t)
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
		})
	}
}
