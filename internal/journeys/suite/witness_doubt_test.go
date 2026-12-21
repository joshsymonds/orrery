package suite

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
)

const gateDoubt = "Does TestGreeting cover the newline printed by the CLI?"

// Applicability, execution and assertion are all positive. The explicit
// review uncertainty still needs an answer before release review.
func witnessGateDoubt() journeys.Scenario {
	d := witnessDelivery()
	var wrote atomic.Bool
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch {
		case t.role == "planner" && d.planned.Load() || t.role == "implementer" && wrote.Swap(true):
			if !strings.Contains(t.Prompt, gateDoubt) {
				moveFact(t, "missing-diagnosis", "")
				return "", errors.New("lost the blocking review uncertainty")
			}
			t.Hold = true
			t.afterHold = func() { moveFact(t, "gate-doubt-held", "") }
			return "", nil
		case t.role == "verifier" && ordinaryReviewPrompt(t.Prompt):
			resp, err := d.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
			if err != nil {
				return "", err
			}
			tasks := resp.Msg.GetBuildTasks()
			if len(tasks) == 1 && tasks[0].GetGreen().GetPassed() {
				moveFact(t, "false-credit", "")
			} else {
				moveFact(t, "premature-review", "")
			}
			return "", errors.New("release review despite unresolved task gate")
		case t.role == "verifier":
			raw, err := taskReview(ctx, t)
			if err != nil {
				return "", err
			}
			var answer map[string]any
			if err := json.Unmarshal(raw, &answer); err != nil {
				return "", err
			}
			if answer["action"] == "SUCCEEDED" && answer["assertion"] == "SUCCEEDED" &&
				answer["execution"] == "SUCCEEDED" {
				receiver, readErr := witness.Receiver(t.Prompt)
				if readErr != nil {
					return "", readErr
				}
				moveFact(t, "positive-review", receiver.GetPhase()+"/"+receiver.GetObligation())
				if receiver.GetObligation() == "greeting-test" {
					answer["reviewUncertainties"] = []string{gateDoubt}
					raw, err = json.Marshal(answer)
					moveFact(t, "gate-doubt", string(raw))
				}
			}
			t.Structured = raw
			return string(raw), err
		}
		return d.standard(ctx, t)
	}
	d.finish = func(ctx context.Context, r journeys.Recorder) error {
		if err := awaitOmission(ctx, r, "gate-doubt-held"); err != nil {
			return err
		}
		return d.omissionHeld(ctx)
	}
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = "witness-gate-doubt", false, true, []string{"proof"}
	skipped := slices.Concat(inspectionRequired(), []string{"publication"})
	sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return slices.Contains(skipped, s) })
	sc.Required = append(sc.Required, "gate-doubt-blocks", "gate-doubt-work")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(
			check(events),
			func(c journeys.Check) bool { return slices.Contains(skipped, c.Name) },
		)
		var seen, reviews []string
		counts := map[string]int{}
		for _, e := range events {
			if e.Source == "reviewer" || e.Source == "gate-observer" ||
				e.Kind == journeys.Intervention || e.Kind == journeys.Recovery || e.Kind == journeys.Ruling ||
				e.Source == "peer" && e.Phase == "start" && (e.Kind == journeys.Process || e.Kind == journeys.Prompt) {
				counts[commissionKey(e)]++
			}
			if e.Source == "observer" && e.Name == "positive-review" {
				reviews = append(reviews, string(e.Data))
			}
			if e.Source == "observer" && (strings.HasPrefix(e.Name, "gate-doubt") || omissionFault(e.Name)) {
				seen = append(seen, e.Name)
			}
		}
		return append(
			checks,
			journeys.Check{
				Name: "gate-doubt-blocks",
				// Independent positive assessments may finish in either order.
				// A second judgment of either receiver still fails this case.
				Pass: slices.Equal(seen, []string{"gate-doubt", "gate-doubt-held"}) &&
					len(reviews) == 2 && reviews[0] != reviews[1],
			},
			journeys.Check{
				Name: "gate-doubt-work",
				Pass: commissionAttribution(events) && maps.Equal(counts, map[string]int{
					"start/director": 1, "prompt/director": 1,
					"start/planner": 1, "prompt/planner": 1,
					"start/implementer": 1, "prompt/implementer": 2,
					"start/verifier": 3, "prompt/verifier": 3, "reviewer/assessment": 3,
				}),
			},
		)
	}
	return countGoWork(sc, map[string]int{"direct": 1, "recipe": 3})
}
