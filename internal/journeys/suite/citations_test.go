package suite

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

const citationCase = "delivery-citations"

func TestFulfillmentCitationSelection(t *testing.T) {
	t.Parallel()
	for _, selector := range []string{"case-" + citationCase, "delivery-fulfillment"} {
		cases, err := selectCases(selector, true)
		if err != nil || !slices.ContainsFunc(cases, func(c journeys.Scenario) bool {
			return c.Name == citationCase && slices.Contains(c.Required, "citation-refusals") &&
				slices.Contains(c.Required, "filed-judgment") && slices.Contains(c.Required, "delivery-work")
		}) {
			t.Fatalf("%s missing citation and work checks: %v", selector, err)
		}
	}
}

func TestFulfillmentDuplicateCitation(t *testing.T) {
	t.Parallel()
	r := jointRecord()
	v := r.GetRequirements()[0].GetVerdict()
	v.Runs = append(v.Runs, v.Runs[0])
	if jointFulfilled(r) != nil {
		t.Fatal("accepted the same citation twice")
	}
	r = jointRecord()
	req := r.GetRequirements()[0]
	req.Evidence = append(
		req.Evidence,
		&v1.DeliveryProof{Run: req.GetVerdict().GetRuns()[0], Applicable: true, Verdict: "fails"},
	)
	if jointFulfilled(r) != nil {
		t.Fatal("accepted conflicting applicable evidence for the same citation")
	}
}

func citationScenario() journeys.Scenario {
	d := overlapDelivery()
	d.participant = d.citationTurn
	d.finish = d.filedJudgment
	sc := groupedScenario(d, func() map[string]int {
		b := groupedBudget()
		// Summary, two claims and four refused decisions with status reads.
		b["director/orrery"] += 3 + 4*2
		return b
	})
	sc.Name, sc.Groups, sc.Sad = citationCase, []string{"delivery-fulfillment"}, true
	sc.Required = append(sc.Required, "citation-refusals", "filed-judgment")
	base := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := base(events)
		before := jointOne(events, jointNamed("citation-refusals"))
		accepted := jointOne(events, jointJudged(jointCombined))
		filed := jointOne(events, jointNamed("filed-judgment"))
		current := jointDelivered(events)
		historical := new(v1.DeliveryRecord)
		return append(checks,
			journeys.Check{Name: "citation-refusals", Pass: before >= 0 && before < accepted &&
				events[before].Source == "observer" && events[before].Outcome == "ok" &&
				len(events[before].Data) > 0 && string(events[before].Data) != current.GetSnapshot()},
			journeys.Check{Name: "filed-judgment", Pass: filed >= 0 && filed > accepted &&
				events[filed].Source == "owner" && events[filed].Outcome == "ok" &&
				proto.Unmarshal(events[filed].Data, historical) == nil && sameFiledPair(current, historical)})
	}
	return sc
}

func (d *delivery) citationTurn(ctx context.Context, t *turn) (string, error) {
	if t.role != "director" || !strings.Contains(t.Prompt, combinedPrompt) {
		return d.groupedTurn(ctx, t)
	}
	if t.Caller != sessionID || d.judged.Swap(true) {
		return "", errors.New("unexpected fulfillment turn")
	}
	if err := d.groupReceipts(ctx, t.rec); err != nil {
		return "", err
	}
	before, err := owner.Read(ctx, d.rt.client, director.DesignID)
	if err != nil {
		return "", err
	}
	if err := jointAssess(ctx, t); err != nil {
		return "", err
	}
	if err := director.ChallengeCitations(ctx, t.withRefusal, before.GetSnapshot()); err != nil {
		return "", err
	}
	t.rec.Emit(wakeFact("citation-refusals", before.GetSnapshot()))
	if err := director.JudgeJoint(ctx, t.call); err != nil {
		return "", err
	}
	jointJudgedAs(t.rec, jointCombined, "ok")
	return jointAnswer, nil
}

func (d *delivery) filedJudgment(ctx context.Context, rec journeys.Recorder) error {
	if err := d.observeGroup(ctx, rec); err != nil {
		return err
	}
	current := jointDelivered(rec.Snapshot())
	if current.GetSnapshot() == "" {
		return errors.New("missing filed snapshot")
	}
	resp, err := d.rt.client.Delivery.Get(ctx, connect.NewRequest(&v1.DeliveryGetRequest{
		Contract: current.GetContract(),
		Version:  current.GetVersion(),
		Plan:     current.GetPlan().GetRevision(),
		Snapshot: current.GetSnapshot(),
	}))
	if err != nil {
		return err
	}
	data, err := proto.Marshal(resp.Msg.GetRecord())
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Proof, Name: "filed-judgment", Outcome: "ok", Data: data})
	return nil
}

func sameFiledPair(current, filed *v1.DeliveryRecord) bool {
	live := pairFulfilled(current, true)
	if live == nil || !maps.Equal(live, pairFulfilled(filed, true)) || current.GetJudgment() == "" ||
		current.GetSnapshot() != filed.GetSnapshot() ||
		current.GetJudgment() != filed.GetJudgment() || len(current.GetRequirements()) != len(filed.GetRequirements()) {
		return false
	}
	for i, req := range current.GetRequirements() {
		if !proto.Equal(req, filed.GetRequirements()[i]) {
			return false
		}
	}
	return true
}

func TestFulfillmentConflictingSpecification(t *testing.T) {
	t.Parallel()
	r := jointRecord()
	req := r.Requirements[0]
	dup := proto.CloneOf(req.Evidence[1])
	req.Evidence = append(req.Evidence, dup)
	if jointFulfilled(r) == nil {
		t.Fatal("rejected independent witnesses sharing one applicable observation")
	}
	dup.Specification += " (other)"
	if jointFulfilled(r) != nil {
		t.Fatal("accepted the same run under conflicting specifications")
	}
}

func TestFulfillmentFiledPair(t *testing.T) {
	t.Parallel()
	current := jointRecord()
	current.Plan.Changes[0].ReleasedRevision = jointSecondRevision
	proof := current.Requirements[0].Evidence[1]
	proof.Revision, proof.Phase = jointSecondRevision, "interaction"
	current.Judgment = "Observed both releases"
	if !sameFiledPair(current, proto.CloneOf(current)) {
		t.Fatal("identical filed evidence rejected")
	}
	for name, mutate := range map[string]func(*v1.DeliveryRecord){
		"snapshot":          func(r *v1.DeliveryRecord) { r.Snapshot = "different" },
		"authority":         func(r *v1.DeliveryRecord) { r.Plan.Changes[0].AuthorizedPlan++ },
		"judgment":          func(r *v1.DeliveryRecord) { r.Judgment = "" },
		"archived evidence": func(r *v1.DeliveryRecord) { r.Requirements[0].Evidence = r.Requirements[0].Evidence[1:] },
		"verdict":           func(r *v1.DeliveryRecord) { r.Requirements[0].Verdict.Verdict = "fails" },
	} {
		filed := proto.CloneOf(current)
		mutate(filed)
		if sameFiledPair(current, filed) || sameFiledPair(filed, current) {
			t.Errorf("accepted mismatched %s", name)
		}
	}
	current.Judgment = ""
	if sameFiledPair(current, proto.CloneOf(current)) {
		t.Fatal("accepted missing judgment")
	}
}
