package suite

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// Stop at the independent handoffs. Issuing the request must neither
// stop the original writer nor let the Planner authorize a new Change.
func extractCase() journeys.Scenario {
	d := newDelivery()
	// Before a gate starts its scripts have not yet created the trace directory.
	d.configure = func() error { return os.MkdirAll(gateEffects, 0o700) }
	d.prompt, d.propose = director.RepairPrompt, director.ProposeRepair
	d.files["nonempty_test.go"] = `package main

import "testing"

func TestNonempty(t *testing.T) {
	if len(greeting()) < 0 { t.Fatal("empty") }
}
`
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch {
		case t.role == "planner" && !d.planned.Swap(true):
			var err error
			t.Structured, err = extractPlan()
			return string(t.Structured), err
		case t.role == "director" && strings.Contains(t.Prompt, "Planner requests review of "+director.ContractID):
			before, err := owner.Read(ctx, d.rt.client, director.DesignID)
			if err != nil || before.GetPlan().GetRevision() != 1 || len(before.GetPlan().GetChanges()) != 1 {
				return "", errors.New("request alone changed Plan")
			}
			if err := director.ExtractRepair(ctx, t.call, d.rt.Repo); err != nil {
				return "", err
			}
			moveFact(t, "director-replanned", "")
			return "The two Changes can proceed independently.", nil
		case t.role == "planner" && strings.Contains(t.Prompt, director.RepairTitle):
			t.Hold = true
			t.afterHold = func() { moveFact(t, "repair-planning", "") }
			return "", nil
		case t.role == "implementer":
			t.Hold = true
			t.afterHold = func() { moveFact(t, "original-writing", "") }
			return "", nil
		default:
			return d.standard(ctx, t)
		}
	}
	d.finish = func(ctx context.Context, r journeys.Recorder) error {
		for _, name := range []string{"director-replanned", "repair-planning", "original-writing"} {
			if err := awaitOmission(ctx, r, name); err != nil {
				return err
			}
		}
		got, err := owner.Read(ctx, d.rt.client, director.DesignID)
		if err != nil {
			return err
		}
		data, err := proto.Marshal(got)
		if err != nil {
			return err
		}
		r.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "replanned", Data: data})
		return errors.Join(d.noPublication(ctx), gateFacts(ctx, d.rt, r))
	}
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = "delivery-detour-extract", false, true, []string{"repair", "detours"}
	end := append(inspectionRequired(), "publication")
	sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return slices.Contains(end, s) })
	sc.Required = append(sc.Required, "extracted", "extract-work")
	base := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		kept := slices.DeleteFunc(base(events), func(c journeys.Check) bool { return slices.Contains(end, c.Name) })
		counts := map[string]int{}
		var before, after v1.DeliveryRecord
		for _, e := range events {
			if k := commissionKey(e); k != "" {
				counts[k]++
			}
			if e.Source == "owner" && e.Name == "proposal" {
				if proto.Unmarshal(e.Data, &before) != nil {
					return kept
				}
			}
			if e.Source == "owner" && e.Name == "replanned" {
				if proto.Unmarshal(e.Data, &after) != nil {
					return kept
				}
			}
		}
		want := map[string]int{"start/director": 1, "prompt/director": 2, "director/orrery": 8, "director/tee": 1,
			"start/planner": 2, "prompt/planner": 2, "start/implementer": 1, "prompt/implementer": 1,
			"gate/gate-observation": 1}
		return append(kept, journeys.Check{Name: "extracted", Pass: extracted(&before, &after)},
			journeys.Check{Name: "extract-work", Pass: maps.Equal(counts, want)})
	}
	return sc
}

func extracted(before, after *v1.DeliveryRecord) bool {
	changes := after.GetPlan().GetChanges()
	if after.GetVersion() != 1 || after.GetOwnerVersion() != 1 || after.GetPlan().GetRevision() != 2 ||
		after.GetPendingSeq() != 0 || after.GetBody() != before.GetBody() || len(changes) != 2 ||
		len(before.GetPlan().GetChanges()) != 1 {
		return false
	}
	a, b := changes[0], changes[1]
	return a.GetId() == director.ChangeID && b.GetId() == director.RepairID && a.GetAuthorizedPlan() == 1 &&
		b.GetAuthorizedPlan() == 2 && a.GetSpecification() == before.GetPlan().GetChanges()[0].GetSpecification() &&
		slices.Equal(a.GetOwns(), []string{"R1"}) && slices.Equal(b.GetContributes(), a.GetOwns()) &&
		len(a.GetAfter())+len(b.GetAfter())+len(b.GetOwns()) == 0
}

func extractPlan() ([]byte, error) {
	raw, err := workflow.Planner()
	if err != nil {
		return nil, err
	}
	var plan map[string]any
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nil, err
	}
	plan["actions"] = []map[string]string{{"kind": "request_plan_review", "args": "{}",
		"reason": "An empty greeting has length zero, never negative. Can TestNonempty be corrected independently?"}}
	return json.Marshal(plan)
}
