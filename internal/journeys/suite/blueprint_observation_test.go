package suite

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

const observedHello = "I ran the published CLI and saw exactly hello."

// The registered owner exercises the actual published program before answering.
// Reuse that checkout rather than repeating the same command after judgment.
func blueprintObservation() journeys.Scenario {
	d := newDelivery()
	d.observation = true
	terminalProject(d, "hello")
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		if t.role == "director" && strings.Contains(t.Prompt, observedHello) {
			t.rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Protocol, Name: "answer-wake"})
			if _, err := d.terminalReference(t); err != nil {
				return "", err
			}
			return d.judgeTerminal(ctx, t)
		}
		return d.terminalTurn(ctx, t)
	}
	d.finish = d.observePublished
	sc := d.scenario()
	sc.Name, sc.Smoke = "blueprint-observation", false
	sc.Required = append(sc.Required, "owner-observed", "observation-budget")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		b := blueprintCommands(events)
		b["prompt/director"]++
		b["director/orrery"] += 4 // summary and question, then refreshed progress and reference.
		var actions []string
		for _, e := range events {
			if e.Name == "asked" || e.Name == "observed" || e.Name == "answer-wake" || e.Name == "combined" {
				actions = append(actions, e.Name)
			}
		}
		return append(
			check(events),
			journeys.Check{
				Name: "owner-observed",
				Pass: strings.Join(actions, ",") == "asked,observed,answer-wake,combined",
			},
			journeys.Check{
				Name: "observation-budget",
				Pass: withinDeliveryBudget(events, b) && ordinaryProofWork(events),
			},
		)
	}
	return sc
}

func (d *delivery) observePublished(ctx context.Context, rec journeys.Recorder) error {
	asked := false
	event, err := rec.Await(ctx, func(e journeys.Event) bool {
		if e.Name == "asked" {
			asked = true
		}
		return e.Name == "turn" && e.Phase == "end" && (e.Outcome != "ok" || asked && e.Role == "director")
	})
	if err != nil || !asked || event.Outcome != "ok" {
		return errors.New("owner question did not arrive")
	}
	c := d.rt.client
	r, err := owner.Read(ctx, c, director.DesignID)
	if err != nil || r.GetPendingSeq() == 0 || fulfilledRevision(r) != "" || len(r.GetPlan().GetChanges()) != 1 {
		return errors.New("no outstanding owner observation")
	}
	rev := r.GetPlan().GetChanges()[0].GetReleasedRevision()
	pin, err := c.Delivery.Get(
		ctx,
		connect.NewRequest(
			&v1.DeliveryGetRequest{
				Contract:  r.GetContract(),
				Version:   r.GetVersion(),
				Reference: &v1.DeliveryGetRequest_Reference{Blueprint: "terminal", Index: new(uint32)},
			},
		),
	)
	if err != nil || string(pin.Msg.GetReference()) != "$ greeting\nhello\n" {
		return errors.New("owner did not receive the original")
	}
	counts, err := released.Verify(ctx, findingHome, rev)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "observed"})
	_, err = c.Delivery.Decide(
		ctx,
		connect.NewRequest(
			&v1.DeliveryDecideRequest{
				Contract:   r.GetContract(),
				Version:    r.GetVersion(),
				Plan:       r.GetPlan().GetRevision(),
				PendingSeq: r.GetPendingSeq(),
				Action:     "accept",
				Reason:     observedHello,
			},
		),
	)
	if err != nil {
		return errors.New("owner could not answer")
	}
	if waitErr := d.rt.awaitJudgment(ctx, rec); waitErr != nil {
		return waitErr
	}
	result, err := owner.Read(ctx, c, director.DesignID)
	if err != nil || fulfilledRevision(result) != rev || !combinedReady(result) {
		return errors.New("owner-reviewed release not fulfilled")
	}
	data, err := json.Marshal(counts)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Name: "publication", Kind: journeys.Proof, Outcome: "ok", Data: data})
	return nil
}
