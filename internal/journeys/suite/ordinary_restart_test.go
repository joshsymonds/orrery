package suite

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

const ordinaryRestartCase = "ordinary-restart"

// Interrupt the review after both physical measurements but before the
// verifier can answer. Only that review needs a replacement process.
func ordinaryRestart() journeys.Scenario {
	d := newDelivery()
	return restartReview(d, d.standard, ordinaryCommands)
}

func restartReview(d *delivery, play script, commands func([]journeys.Event) map[string]int) journeys.Scenario {
	finish := d.finish
	var held atomic.Bool
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		if t.role == "verifier" {
			p, err := parseOrdinaryReview(t.Prompt)
			if err != nil {
				return "", err
			}
			first := !held.Swap(true)
			for _, c := range p.claims {
				req := c.request.GetRequest()
				a := restartAssessed{
					Request: c.request.GetId(), Receiver: req.GetReceiver().GetConsumerId(),
					Candidate: p.brief.Candidate, Expectation: c.expectation,
					Phase: req.GetReceiver().GetPhase(), Task: req.GetReceiver().GetTask(),
					Observation: req.GetApplicability().GetObservationId(),
				}
				data, encodeErr := json.Marshal(a)
				if encodeErr != nil || !a.complete() {
					return "", errors.New("incomplete reviewed claim")
				}
				outcome := restartHeld
				if !first {
					outcome = "resumed"
				}
				t.rec.Emit(
					journeys.Event{
						Kind:    journeys.Proof,
						Source:  restartSource,
						Name:    restartJudgment,
						Role:    t.role,
						Attempt: t.Attempt,
						Outcome: outcome,
						Data:    data,
					},
				)
			}
			if first {
				t.Hold = true
				return "", nil
			}
		}
		return play(ctx, t)
	}
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		event, err := rec.Await(ctx, func(e journeys.Event) bool {
			return e.Kind == journeys.Prompt && e.Phase == "end" && (e.Role == "verifier" || e.Outcome != "ok")
		})
		if err != nil || !held.Load() || event.Outcome != "ok" {
			return errors.New("review never reached both measurements")
		}
		for _, name := range []string{blockedNodeName, blockedDaemonName} {
			if err := d.rt.Stop(ctx, name); err != nil {
				return err
			}
		}
		if err := d.noPublication(ctx); err != nil {
			return err
		}
		for _, name := range []string{blockedDaemonName, blockedNodeName} {
			if err := d.rt.Restart(ctx, name); err != nil {
				return err
			}
		}
		return finish(ctx, rec)
	}
	sc := d.scenario()
	sc.Name = ordinaryRestartCase
	sc.Smoke = false
	sc.Sad = true
	sc.Required = append(
		slices.Concat(sc.Required, gateRequired(), policyRequired()),
		"restart-review",
		"restart-budget",
		"assessment-reads",
	)
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		budget := commands(events)
		budget["start/verifier"]++
		budget["prompt/verifier"]++
		return append(slices.Concat(check(events), gateChecks(events), policyChecks(events)),
			journeys.Check{Name: "restart-review", Pass: ordinaryResumed(events)},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
			journeys.Check{Name: "restart-budget", Pass: withinDeliveryBudget(events, budget)})
	}
	return sc
}

func ordinaryResumed(events []journeys.Event) bool {
	var seen []restartSeen
	var exit, ready int
	var counts released.Counts
	for i, e := range events {
		switch {
		case e.Source == restartSource && e.Name == restartJudgment:
			var a restartAssessed
			if json.Unmarshal(e.Data, &a) != nil || !a.complete() {
				return false
			}
			seen = append(seen, restartSeen{i, e, a})
		case e.Source == "fixture" && e.Name == blockedDaemonName && e.Phase == "exit" && exit == 0:
			exit = i
		case e.Source == "fixture" && e.Name == blockedDaemonName && e.Phase == "ready":
			ready = i
		case e.Source == "observer" && e.Name == "publication":
			if json.Unmarshal(e.Data, &counts) != nil {
				return false
			}
		}
	}
	if len(seen) != 4 || seen[0].e.Attempt != seen[1].e.Attempt || seen[1].at >= exit || exit >= ready ||
		ready >= seen[2].at ||
		seen[2].e.Attempt != seen[3].e.Attempt ||
		seen[1].e.Attempt == seen[2].e.Attempt ||
		seen[0].a.Receiver == seen[1].a.Receiver {
		return false
	}
	for _, held := range seen[:2] {
		if !slices.ContainsFunc(seen[2:], func(resumed restartSeen) bool {
			return held.a.sameClaim(resumed.a) && held.a.Observation == resumed.a.Observation
		}) {
			return false
		}
	}
	return counts == (released.Counts{Published: 1, Checked: 2, Discover: 14, Run: 4, Gates: 1})
}
