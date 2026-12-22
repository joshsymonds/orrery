package suite

import (
	"encoding/json"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

func correctedProofOf(run, change, revision string, plan int64) *v1.DeliveryProof {
	return &v1.DeliveryProof{
		Version:    1,
		Run:        run,
		Change:     change,
		Phase:      "interaction",
		Revision:   revision,
		Plan:       plan,
		Verdict:    "holds",
		Applicable: true,
	}
}

func correctedRequirement(id, owner, verdict string, proofs ...*v1.DeliveryProof) *v1.DeliveryRequirement {
	runs := make([]string, 0, len(proofs))
	for _, p := range proofs {
		p.Requirement = id
		runs = append(runs, p.GetRun())
	}
	return &v1.DeliveryRequirement{
		Id:       id,
		Owner:    owner,
		Evidence: proofs,
		Verdict:  &v1.DeliveryVerdict{Requirement: id, Verdict: verdict, Runs: runs},
	}
}

func correctedDecisions(made ...[2]string) []*v1.DeliveryDecision {
	out := make([]*v1.DeliveryDecision, 0, len(made))
	for _, d := range made {
		out = append(out, &v1.DeliveryDecision{Actor: d[0], Action: d[1]})
	}
	return out
}

// correctedRecords are the delivery as rejected at first and as fulfilled once second shipped.
func correctedRecords() (rejected, final *v1.DeliveryRecord) {
	first, second := wakeMerge, wakeCandidate
	greeting := &v1.DeliveryChange{
		Id: director.ChangeID, ReleasedRevision: first, AuthorizedVersion: 1, AuthorizedPlan: 1,
	}
	farewell := &v1.DeliveryChange{
		Id: director.JointChangeID, ReleasedRevision: first, AuthorizedVersion: 1, AuthorizedPlan: 1,
	}
	decisions := [][2]string{{"director", "plan"}, {"owner", "begin"}, {"judge", "judge"},
		{"director", "plan"}, {"judge", "judge"}}
	rejected = &v1.DeliveryRecord{
		Contract: director.ContractID, State: "needs_work", Snapshot: "old", Judgment: "twice", Version: 1,
		OwnerVersion: 1, AcceptedPlan: 1, Decisions: correctedDecisions(decisions[:3]...),
		Plan: &v1.DeliveryPlan{Revision: 1, Changes: []*v1.DeliveryChange{greeting, farewell}},
		Requirements: []*v1.DeliveryRequirement{
			correctedRequirement("R1", director.ChangeID, "holds",
				correctedProofOf("old-greeting", director.ChangeID, first, 1)),
			correctedRequirement("R2", director.JointChangeID, "fails",
				correctedProofOf("old-farewell", director.JointChangeID, first, 1)),
		},
	}
	final = &v1.DeliveryRecord{
		Contract: director.ContractID, State: "fulfilled", Snapshot: "new", Judgment: "same", Version: 1,
		OwnerVersion: 1, AcceptedPlan: 1,
		Decisions: correctedDecisions(decisions...),
		Plan: &v1.DeliveryPlan{Revision: 2, Changes: []*v1.DeliveryChange{{
			Id: director.CorrectiveChangeID, ReleasedRevision: second, AuthorizedVersion: 1, AuthorizedPlan: 2,
		}}},
		Requirements: []*v1.DeliveryRequirement{
			correctedRequirement("R1", director.CorrectiveChangeID, "holds",
				correctedProofOf("shared", director.CorrectiveChangeID, second, 2),
				correctedProofOf("greeting", director.CorrectiveChangeID, second, 2)),
			correctedRequirement("R2", director.CorrectiveChangeID, "holds",
				correctedProofOf("shared", director.CorrectiveChangeID, second, 2),
				correctedProofOf("correction", director.CorrectiveChangeID, second, 2)),
		},
	}
	return proto.CloneOf(rejected), proto.CloneOf(final)
}

func TestCorrectedRejection(t *testing.T) {
	t.Parallel()
	rejected, final := correctedRecords()
	if !rejectedPair(rejected, wakeMerge) {
		t.Fatal("lost a recorded rejection")
	}
	if rejectedPair(rejected, wakeCandidate) || rejectedPair(final, wakeMerge) || rejectedPair(nil, wakeMerge) {
		t.Fatal("accepted another revision, a fulfilled delivery or no record as the rejection")
	}
	rejected.Requirements[1].Verdict.Verdict = "holds"
	if rejectedPair(rejected, wakeMerge) {
		t.Fatal("accepted a rejection whose farewell holds")
	}
}

func TestCorrectedCombination(t *testing.T) {
	t.Parallel()
	_, final := correctedRecords()
	if !correctedDelivery(final, wakeMerge, wakeCandidate) {
		t.Fatal("lost the fulfilled correction")
	}
	for name, change := range map[string]func(*v1.DeliveryRecord){
		"still rejected":          func(r *v1.DeliveryRecord) { r.State = "needs_work" },
		"first Plan":              func(r *v1.DeliveryRecord) { r.Plan.Revision = 1 },
		"duplicate":               func(r *v1.DeliveryRecord) { r.Requirements[0].Verdict.Runs = []string{"shared", "shared"} },
		"new owner agreement":     func(r *v1.DeliveryRecord) { r.OwnerVersion = 2 },
		"changed authority":       func(r *v1.DeliveryRecord) { r.Plan.Changes[0].AuthorizedPlan = 1 },
		"no successor":            func(r *v1.DeliveryRecord) { r.Plan.Changes = r.Plan.Changes[1:] },
		"correction not released": func(r *v1.DeliveryRecord) { r.Plan.Changes[0].ReleasedRevision = "" },
		"old owner":               func(r *v1.DeliveryRecord) { r.Requirements[1].Owner = director.JointChangeID },
		"no citation":             func(r *v1.DeliveryRecord) { r.Requirements[0].Verdict.Runs = nil },
		"unknown run":             func(r *v1.DeliveryRecord) { r.Requirements[1].Verdict.Runs[0] = "other" },
		"correction uncited":      func(r *v1.DeliveryRecord) { r.Requirements[1].Verdict.Runs = []string{"farewell"} },
		"old greeting":            func(r *v1.DeliveryRecord) { r.Requirements[0].Evidence[0].Revision = wakeMerge },
		"proof of the first Plan": func(r *v1.DeliveryRecord) { r.Requirements[0].Evidence[0].Plan = 1 },
		"inapplicable proof":      func(r *v1.DeliveryRecord) { r.Requirements[1].Evidence[0].Applicable = false },
		"failing proof":           func(r *v1.DeliveryRecord) { r.Requirements[1].Evidence[0].Verdict = "fails" },
		"proof of the defect":     func(r *v1.DeliveryRecord) { r.Requirements[1].Evidence[0].Revision = wakeMerge },
		"no interaction":          func(r *v1.DeliveryRecord) { r.Requirements[1].Evidence[0].Phase = "observation" },
	} {
		_, r := correctedRecords()
		change(r)
		if correctedDelivery(r, wakeMerge, wakeCandidate) {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestCorrectedHistory(t *testing.T) {
	t.Parallel()
	rejected, final := correctedRecords()
	if !correctedHistory(rejected, proto.CloneOf(rejected), final) {
		t.Fatal("lost the unchanged history")
	}
	for name, change := range map[string]func(filed, final *v1.DeliveryRecord){
		"rewritten judgment":  func(f, _ *v1.DeliveryRecord) { f.Judgment = "fine" },
		"rewritten verdict":   func(f, _ *v1.DeliveryRecord) { f.Requirements[1].Verdict.Verdict = "holds" },
		"rewritten Plan":      func(f, _ *v1.DeliveryRecord) { f.Plan.Changes[1].AuthorizedPlan = 2 },
		"lost requirement":    func(f, _ *v1.DeliveryRecord) { f.Requirements = f.Requirements[:1] },
		"lost rejection":      func(_, n *v1.DeliveryRecord) { n.Decisions = slices.Delete(n.Decisions, 2, 3) },
		"second owner answer": func(_, n *v1.DeliveryRecord) { n.Decisions[3].Actor = "owner" },
	} {
		filed, last := proto.CloneOf(rejected), proto.CloneOf(final)
		change(filed, last)
		if correctedHistory(rejected, filed, last) {
			t.Errorf("accepted %s", name)
		}
	}
}

func correctedSteps() []journeys.Event {
	judged := func(which, outcome string) journeys.Event {
		return journeys.Event{Source: "director", Name: jointJudgment, Data: []byte(which), Outcome: outcome}
	}
	return []journeys.Event{
		wakeFact("receipts-checked", wakeMerge),
		judged(correctedRejected, "ok"),
		wakeFact("correction-planned", wakeMerge),
		judged(correctedUnshipped, "refused"),
		wakeFact("correction-reviewed", wakeCandidate),
		judged(correctedSuperseded, "refused"),
		wakeFact("corrected-behavior", wakeCandidate),
		judged(jointCombined, "ok"),
	}
}

func TestCorrectedOrder(t *testing.T) {
	t.Parallel()
	if !correctedOrder(correctedSteps()) {
		t.Fatal("lost the ordered correction")
	}
	for i, step := range correctedSteps() {
		if correctedOrder(slices.Delete(correctedSteps(), i, i+1)) {
			t.Errorf("accepted the correction without %s %s", step.Name, step.Data)
		}
		if correctedOrder(append(correctedSteps(), step)) {
			t.Errorf("accepted %s %s twice", step.Name, step.Data)
		}
	}
	old := correctedSteps()
	old[5].Outcome = "ok"
	early := correctedSteps()
	early[7], early[6] = early[6], early[7]
	if correctedOrder(old) || correctedOrder(early) {
		t.Fatal("accepted a judgment on old proof or one before the correction shipped")
	}
}

func TestCorrectedPublications(t *testing.T) {
	t.Parallel()
	published := func(change func([]jointRelease) []jointRelease) []journeys.Event {
		first, second := correctedCounts()
		releases := change([]jointRelease{
			{director.ChangeID, wakeMerge, first}, {director.CorrectiveChangeID, wakeCandidate, second},
		})
		events := make([]journeys.Event, 0, len(releases))
		for _, r := range releases {
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			events = append(events, journeys.Event{
				Source: "observer", Kind: journeys.Proof, Name: jointPublication, Outcome: "ok", Data: data,
			})
		}
		return events
	}
	same := func(r []jointRelease) []jointRelease { return r }
	if !correctedPublications(published(same), wakeMerge, wakeCandidate) {
		t.Fatal("lost the two releases")
	}
	if correctedPublications(published(same), wakeMerge, wakeMerge) {
		t.Fatal("accepted a correction that shipped nothing")
	}
	for name, change := range map[string]func([]jointRelease) []jointRelease{
		"no correction":       func(r []jointRelease) []jointRelease { return r[:1] },
		"a repeated release":  func(r []jointRelease) []jointRelease { return append(r, r[1]) },
		"an unproved release": func(r []jointRelease) []jointRelease { r[1].Counts.Run--; return r },
		"extra discovery":     func(r []jointRelease) []jointRelease { r[1].Counts.Discover++; return r },
		"an ungated release":  func(r []jointRelease) []jointRelease { r[1].Counts.Gates = 0; return r },
		"a repeated greeting": func(r []jointRelease) []jointRelease {
			r[1].Counts.Run++
			r[1].Counts.Discover++
			return r
		},
	} {
		if correctedPublications(published(change), wakeMerge, wakeCandidate) {
			t.Errorf("accepted %s", name)
		}
	}
}

// A second greeting run can pass and support a sound judgment. It still is not the reuse decision both claims share.
func TestCorrectedReuse(t *testing.T) {
	t.Parallel()
	_, final := correctedRecords()
	data, err := proto.Marshal(final)
	if err != nil {
		t.Fatal(err)
	}
	delivered := journeys.Event{Source: "observer", Name: jointDelivery, Data: data}
	decided := func(raw string) journeys.Event {
		return journeys.Event{Source: "reviewer", Name: "assessment", Attempt: "verifier", Data: []byte(raw)}
	}
	reuse := decided(`{"action":"reuse","observation":"shared"}`)
	if !correctedReuse([]journeys.Event{reuse, delivered}) {
		t.Fatal("lost the shared greeting measurement")
	}
	for name, events := range map[string][]journeys.Event{
		"no decision":          {delivered},
		"a new run":            {decided(`{"action":"run","observation":"shared"}`), delivered},
		"one claim's own run":  {decided(`{"action":"reuse","observation":"greeting"}`), delivered},
		"no named measurement": {decided(`{"action":"reuse"}`), delivered},
		"two decisions":        {reuse, reuse, delivered},
		"no delivery":          {reuse},
	} {
		if correctedReuse(events) {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestCorrectedReceipts(t *testing.T) {
	t.Parallel()
	passes := "exit 0, " + workflow.ShippedWitnessPasses + "\n"
	red, green := "red receipt "+passes, "green receipt "+passes
	const repro = "Reproduction R2 (overlay x) exit 1, farewell 2 = \"hello, goodbye, goodbye\""
	const preserved = "Reproduction R1 (overlay x) exit 0, --- PASS: TestGreeting\n"
	if repeatedReceipts(red + green + repro) {
		t.Fatal("lost the greeting control")
	}
	green += preserved
	if !repeatedReceipts(red + green + repro) {
		t.Fatal("lost the reproduced failure")
	}
	for name, text := range map[string]string{
		"no reproduction":       red + green,
		"no overlay":            red + green + "Reproduction R2 exit 1, farewell 2 = ",
		"passing reproduction":  red + green + "Reproduction R2 (overlay x) exit 0, farewell 2 = ",
		"another failure":       red + green + repro + " farewell 1 = ",
		"failing shipped test":  "red receipt exit 1, " + workflow.ShippedWitnessPasses + "\n" + green + repro,
		"no candidate receipt":  red + repro,
		"candidate test absent": red + "green receipt exit 0,\n" + repro,
	} {
		if repeatedReceipts(text) {
			t.Errorf("accepted %s", name)
		}
	}
}
