package suite

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// The smoke and private report names exercise the same direct assignment.
func ordinaryDelivery() journeys.Scenario {
	sc := proposal()
	sc.Name, sc.Smoke = "ordinary-delivery", false
	return sc
}

func proposal() journeys.Scenario {
	d := newDelivery()
	d.propose = director.Commission("")
	return assignedProposal(d, assignmentCommands)
}

func assignmentCommands(events []journeys.Event) map[string]int {
	calls := ordinaryCommands(events)
	delete(calls, "start/planner")
	delete(calls, "prompt/planner")
	return calls
}

func assignedProposal(d *delivery, budget func([]journeys.Event) map[string]int) journeys.Scenario {
	finish := d.finish
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		if err := finish(ctx, rec); err != nil {
			return err
		}
		// A synthetic turn starts no model and would pass the role counts.
		h, err := d.rt.client.Epics.History(
			ctx,
			connect.NewRequest(&v1.EpicsHistoryRequest{Id: director.ChangeID, Limit: 200}),
		)
		if err != nil {
			return err
		}
		if len(h.Msg.GetEntries()) == 0 || h.Msg.GetNext() != "" {
			return errors.New("missing or incomplete assignment history")
		}
		for _, entry := range h.Msg.GetEntries() {
			if entry.GetTurn() != nil || entry.GetTrigger().GetId() == "created" {
				return errors.New("direct assignment went through planning")
			}
		}
		return nil
	}
	return checkDecisions(d, true, budget, func(events []journeys.Event) bool {
		return deliveryDecisions(events, "director", "implementer", "verifier", "director")
	})
}

func checkedProposal(d *delivery, budget func([]journeys.Event) map[string]int) journeys.Scenario {
	return checkDecisions(d, true, budget, ordinaryDecisions)
}

func checkDecisions(
	d *delivery, engineered bool,
	budget func([]journeys.Event) map[string]int,
	decisions func([]journeys.Event) bool,
) journeys.Scenario {
	sc := d.scenario()
	sc.Required = slices.Concat(
		sc.Required,
		gateRequired(),
		policyRequired(),
		[]string{"ordinary-decisions", "assessment-reads", "delivery-work", "verification-work", "owner-conversation"},
	)
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(
			slices.Concat(check(events), gateChecks(events), acceptanceChecks(events, engineered)),
			journeys.Check{Name: "owner-conversation", Pass: conversationFor(events, d.prompt)},
			journeys.Check{Name: "ordinary-decisions", Pass: decisions(events)},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
			journeys.Check{Name: "delivery-work", Pass: withinDeliveryBudget(events, budget(events))},
			journeys.Check{Name: "verification-work", Pass: ordinaryProofWork(events)},
		)
	}
	return sc
}

func (d *delivery) standard(ctx context.Context, t *turn) (string, error) {
	if t.role == "director" && strings.Contains(t.Prompt, d.prompt) {
		return d.direct(ctx, t)
	}
	if t.role == "director" && strings.Contains(t.Prompt, "verify the combined delivered result.") && !d.judged.Load() {
		candidate, err := approvedCandidate(t.rec.Snapshot())
		if err != nil {
			return "", err
		}
		if err := released.Published(ctx, findingHome, candidate); err != nil {
			return "", err
		}
		if err := d.checkMetrics(t); err != nil {
			return "", err
		}
		return d.ordinaryFulfill(ctx, t)
	}
	if t.role == "planner" {
		if d.planned.Swap(true) {
			return "", errors.New("unexpected replan")
		}
		plan, err := workflow.Planner()
		t.Structured = plan
		return string(plan), err
	}
	if t.role == "implementer" {
		raw, err := ordinaryWrite(ctx, t, t.call)
		if err != nil {
			return "", err
		}
		t.Structured = raw
		return string(raw), observeParticipant(t, string(raw))
	}
	if t.role == "verifier" {
		if !ordinaryReviewPrompt(t.Prompt) {
			return "", errors.New("unexpected separate judgment")
		}
		if err := d.noPublication(ctx); err != nil {
			return "", err
		}
		raw, err := ordinaryReview(ctx, t)
		if err != nil {
			return "", err
		}
		t.Structured = raw
		return string(raw), observeParticipant(t, string(raw))
	}
	return "", errors.New("unexpected ordinary participant")
}

// Record the actual process identities even for interrupted starts. Each
// handoff consumes one successful answer to the preceding request.
func ordinaryDecisions(events []journeys.Event) bool {
	return deliveryDecisions(events, "director", "planner", "implementer", "verifier", "director")
}

func deliveryDecisions(events []journeys.Event, roles ...string) bool {
	started := map[string]string{}
	attempts := map[string]string{}
	var pending string
	var count int
	for _, e := range events {
		switch {
		case e.Kind == journeys.Intervention || e.Kind == journeys.Recovery || e.Kind == journeys.Ruling:
			return false
		case e.Kind == journeys.Process && e.Name == "model" && e.Phase == "start":
			if e.Source != "peer" || e.Attempt == "" || e.Role == "" || started[e.Attempt] != "" ||
				attempts[e.Role] != "" {
				return false
			}
			started[e.Attempt], attempts[e.Role] = e.Role, e.Attempt
		case e.Kind == journeys.Prompt:
			if e.Source != "peer" || e.Name != "turn" || count >= len(roles) || e.Role != roles[count] ||
				started[e.Attempt] != e.Role {
				return false
			}
			switch e.Phase {
			case "start":
				if pending != "" || e.ID == "" {
					return false
				}
				pending = e.ID
			case "end":
				if pending == "" || e.Cause != pending || e.Outcome != "ok" {
					return false
				}
				pending = ""
				count++
			default:
				return false
			}
		}
	}
	return count == len(roles) && len(started) == len(roles)-1
}

func (d *delivery) checkMetrics(t *turn) error {
	// The package gate and the three engine captures have different argv.
	// Read both through the Director's own permissions before the turn ends.
	capture := []string{"/usr/bin/env", "go", "test", "-count=1", "-v", "-run", "^" + workflow.TestName + "$", "."}
	for _, command := range []struct {
		name string
		argv []string
	}{
		{gateSizesEvent, []string{gateCheckScript}},
		{captureGrantsEvent, capture},
	} {
		e := gateObserved(command.name)
		metrics, err := gateMetrics(t, d.rt.Repo, command.argv)
		if err == nil {
			e.Data, err = json.Marshal(metrics)
		}
		if err == nil {
			e.Outcome = "ok"
		}
		t.rec.Emit(e)
		if err != nil {
			return err
		}
	}
	return nil
}
