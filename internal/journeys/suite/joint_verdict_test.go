package suite

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// The released revisions of the two joint Changes, and an earlier candidate of the first.
const (
	jointFirstRevision  = "1a2b3c4d1a2b3c4d1a2b3c4d1a2b3c4d1a2b3c4d"
	jointSecondRevision = "5e6f70815e6f70815e6f70815e6f70815e6f7081"
	jointOldRevision    = "9c8d7e6f9c8d7e6f9c8d7e6f9c8d7e6f9c8d7e6f"
)

func jointProof(run, change, requirement, revision string) *v1.DeliveryProof {
	phase := "observation"
	if change == director.JointChangeID {
		phase = "interaction"
	}
	return &v1.DeliveryProof{
		Phase: phase, Run: run, Change: change, Requirement: requirement, Applicable: true,
		Version: 1, Plan: 1, Verdict: "holds", Revision: revision,
	}
}

// jointClaim is requirement id, owned by change, judged holds on every applicable run of evidence.
func jointClaim(id, change string, evidence ...*v1.DeliveryProof) *v1.DeliveryRequirement {
	var runs []string
	for _, p := range evidence {
		if p.GetApplicable() {
			runs = append(runs, p.GetRun())
		}
	}
	return &v1.DeliveryRequirement{
		Id: id, Owner: change, Evidence: evidence,
		Verdict: &v1.DeliveryVerdict{Requirement: id, Verdict: "holds", Runs: runs},
	}
}

// jointRecord is the fulfilled delivery the observer reads when the product did what is wanted. R1 also holds the
// inapplicable proof of an earlier candidate, which no verdict cites.
func jointRecord() *v1.DeliveryRecord {
	old := jointProof("run-old", director.ChangeID, "R1", jointOldRevision)
	old.Applicable = false
	member := func(id, revision string) *v1.DeliveryChange {
		return &v1.DeliveryChange{Id: id, AuthorizedPlan: 1, AuthorizedVersion: 1, ReleasedRevision: revision}
	}
	return &v1.DeliveryRecord{
		Design: director.DesignID, Contract: director.ContractID, OwnerVersion: 1, AcceptedPlan: 1, Version: 1,
		State: "fulfilled", Snapshot: "snapshot",
		Plan: &v1.DeliveryPlan{Revision: 1, Changes: []*v1.DeliveryChange{
			member(director.ChangeID, jointFirstRevision), member(director.JointChangeID, jointSecondRevision),
		}},
		Requirements: []*v1.DeliveryRequirement{
			jointClaim("R1", director.ChangeID, old, jointProof("run-1", director.ChangeID, "R1", jointFirstRevision)),
			jointClaim("R2", director.JointChangeID,
				jointProof("run-2", director.JointChangeID, "R2", jointSecondRevision)),
		},
	}
}

// jointProposal is the record the owner reads before beginning: the agreement and its unaccepted two-Change Plan.
func jointProposal() *v1.DeliveryRecord {
	r := &v1.DeliveryRecord{Design: director.DesignID, Contract: director.ContractID, Version: 1,
		Plan: &v1.DeliveryPlan{Revision: 1}}
	for _, id := range jointChanges() {
		r.Plan.Changes = append(r.Plan.Changes, &v1.DeliveryChange{Id: id})
	}
	return r
}

func jointMarshal(t *testing.T, m proto.Message) []byte {
	t.Helper()
	data, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func jointPublished(t *testing.T, change, revision string, counts released.Counts) []byte {
	t.Helper()
	data, err := json.Marshal(jointRelease{Change: change, Revision: revision, Counts: counts})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// jointCounts are one release's traced invocations as released.Verify counts them.
func jointCounts(change string) released.Counts {
	if change == director.ChangeID {
		return released.Counts{Published: 1, Checked: 2, Discover: 12, Run: 4, Gates: 2}
	}
	return released.Counts{Published: 1, Checked: 2, Discover: 24, Run: 6, Gates: 1}
}

// jointTrace is the joint events of a delivery in which the product did what is wanted.
func jointTrace(t *testing.T) []journeys.Event {
	t.Helper()
	by := func(id, source, name, data, outcome string) journeys.Event {
		return journeys.Event{ID: id, Source: source, Kind: journeys.Protocol, Name: name, Data: []byte(data),
			Outcome: outcome}
	}
	judged := func(which, outcome string) journeys.Event {
		return by(which, "director", jointJudgment, which, outcome)
	}
	observed := func(id, name string, data []byte) journeys.Event {
		return journeys.Event{
			ID: id, Source: "observer", Kind: journeys.Proof, Name: name, Outcome: "ok", Data: data,
		}
	}
	offered := by("proposal", "owner", "proposal", "", "")
	offered.Data = jointMarshal(t, jointProposal())
	return []journeys.Event{
		offered,
		by("released-1", "observer", jointReleased, director.ChangeID, ""),
		judged(jointPartial, "refused"),
		by("released-2", "observer", jointReleased, director.JointChangeID, ""),
		judged(jointStale, "refused"),
		judged(jointEarlier, "refused"),
		judged(jointCombined, "ok"),
		by("fulfilled", "owner", jointFulfilledNotice, "", ""),
		observed("publication-1", jointPublication,
			jointPublished(t, director.ChangeID, jointFirstRevision, jointCounts(director.ChangeID))),
		observed("publication-2", jointPublication,
			jointPublished(t, director.JointChangeID, jointSecondRevision, jointCounts(director.JointChangeID))),
		observed("delivery", jointDelivery, jointMarshal(t, jointRecord())),
	}
}

func jointEdited(t *testing.T, edits ...fleetEdit) []journeys.Event {
	t.Helper()
	events := jointTrace(t)
	for _, edit := range edits {
		events = edit(events)
	}
	return events
}

// jointRead gives the observer's delivery read the wanted record after edit.
func jointRead(t *testing.T, edit func(*v1.DeliveryRecord)) fleetEdit {
	t.Helper()
	r := jointRecord()
	edit(r)
	data := jointMarshal(t, r)
	return fleetChange("delivery", func(e *journeys.Event) { e.Data = data })
}

// jointProposed gives the owner's proposal read the wanted proposal after edit.
func jointProposed(t *testing.T, edit func(*v1.DeliveryRecord)) fleetEdit {
	t.Helper()
	r := jointProposal()
	edit(r)
	data := jointMarshal(t, r)
	return fleetChange("proposal", func(e *journeys.Event) { e.Data = data })
}

// jointPublishedAs replaces the observer's publication id with change's release at revision with counts.
func jointPublishedAs(t *testing.T, id, change, revision string, counts released.Counts) fleetEdit {
	t.Helper()
	data := jointPublished(t, change, revision, counts)
	return fleetChange(id, func(e *journeys.Event) { e.Data = data })
}

func TestJointVerdictAcceptsTheWantedTrace(t *testing.T) {
	t.Parallel()
	for name, edits := range map[string][]fleetEdit{
		"complete": nil,
		"publications observed in the other order":  {fleetMove("publication-2", "publication-1", false)},
		"delivery read before the fulfilled notice": {fleetMove("delivery", "fulfilled", false)},
		"unrelated delivery events between": {
			func(events []journeys.Event) []journeys.Event {
				return slices.Insert(events, fleetIndex(events, "stale"), journeys.Event{ID: "other-turn",
					Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "start", Role: "reviewer"})
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := journeys.Verify(jointRequired(), jointChecks(jointEdited(t, edits...))); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Each fault is one thing the product, a participant or the observer could get wrong. It fails exactly the checks it
// names and leaves the others passing.
func TestJointVerdictRejectsEachFault(t *testing.T) {
	t.Parallel()
	accepted := func(e *journeys.Event) { e.Outcome = "ok" }
	refused := func(e *journeys.Event) { e.Outcome = "refused" }
	proposed := []string{jointProposalCheck}
	partial := []string{jointPartialCheck}
	stale := []string{jointStaleCheck}
	earlier := []string{jointEarlierCheck}
	combined := []string{jointCombinedCheck}
	published := []string{jointPublicationCheck}
	both := []string{jointPublicationCheck, jointCombinedCheck}
	read := func(edit func(*v1.DeliveryRecord)) []fleetEdit { return []fleetEdit{jointRead(t, edit)} }
	proposing := func(edit func(*v1.DeliveryRecord)) []fleetEdit { return []fleetEdit{jointProposed(t, edit)} }
	faults := []struct {
		name  string
		fails []string
		edits []fleetEdit
	}{
		{"proposal missing", proposed, []fleetEdit{fleetDrop("proposal")}},
		{"proposal read twice", proposed, []fleetEdit{fleetRepeat("proposal")}},
		{"proposed one Change", proposed, proposing(func(r *v1.DeliveryRecord) {
			r.Plan.Changes = r.Plan.Changes[:1]
		})},
		{"proposed the first Change twice", proposed, proposing(func(r *v1.DeliveryRecord) {
			r.Plan.Changes[1].Id = director.ChangeID
		})},
		{"proposed a third Change", proposed, proposing(func(r *v1.DeliveryRecord) {
			r.Plan.Changes = append(r.Plan.Changes, &v1.DeliveryChange{Id: "greeting-5e11a2b/other"})
		})},
		{"proposal already accepted", proposed, proposing(func(r *v1.DeliveryRecord) { r.AcceptedPlan = 1 })},
		{"proposed another agreement", proposed, proposing(func(r *v1.DeliveryRecord) {
			r.Contract = "greeting-5e11a2b/other"
		})},

		{"one release never published", published, []fleetEdit{fleetDrop("publication-2")}},
		{"a release published twice", published, []fleetEdit{
			jointPublishedAs(t, "publication-1", director.ChangeID, jointFirstRevision,
				released.Counts{Published: 2, Checked: 2, Discover: 12, Run: 4, Gates: 2}),
		}},
		{"a publication observed twice", published, []fleetEdit{fleetRepeat("publication-1")}},
		{"a publication never checked", published, []fleetEdit{
			jointPublishedAs(t, "publication-2", director.JointChangeID, jointSecondRevision,
				released.Counts{Published: 1, Discover: 24, Run: 6, Gates: 1}),
		}},
		{"a release never proved", published, []fleetEdit{
			jointPublishedAs(t, "publication-2", director.JointChangeID, jointSecondRevision,
				released.Counts{Published: 1, Checked: 2, Gates: 1}),
		}},
		{
			"published a revision the delivery did not release",
			published,
			[]fleetEdit{
				jointPublishedAs(
					t,
					"publication-2",
					director.JointChangeID,
					jointOldRevision,
					jointCounts(director.JointChangeID),
				),
			},
		},
		{"publication claimed by a participant", published, []fleetEdit{
			fleetChange("publication-1", func(e *journeys.Event) { e.Source = "director" }),
		}},

		{
			"farewell released first",
			[]string{jointPartialCheck, jointStaleCheck, jointEarlierCheck, jointCombinedCheck},
			[]fleetEdit{
				fleetChange("released-1", func(e *journeys.Event) { e.Data = []byte(director.JointChangeID) }),
				fleetChange("released-2", func(e *journeys.Event) { e.Data = []byte(director.ChangeID) }),
			},
		},
		{"partial judgment accepted", partial, []fleetEdit{fleetChange(jointPartial, accepted)}},
		{"partial judgment never attempted", partial, []fleetEdit{fleetDrop(jointPartial)}},
		{"partial judgment attempted twice", partial, []fleetEdit{fleetRepeat(jointPartial)}},
		{"partial judgment before any release", partial, []fleetEdit{
			fleetMove(jointPartial, "released-1", false),
		}},
		{"partial judgment after both releases", partial, []fleetEdit{
			fleetMove(jointPartial, "released-2", true),
		}},
		{"partial judgment reported by the observer", partial, []fleetEdit{
			fleetChange(jointPartial, func(e *journeys.Event) { e.Source = "observer" }),
		}},

		{"stale judgment accepted", stale, []fleetEdit{fleetChange(jointStale, accepted)}},
		{"stale judgment never attempted", stale, []fleetEdit{fleetDrop(jointStale)}},
		{"stale judgment attempted twice", stale, []fleetEdit{fleetRepeat(jointStale)}},
		{"stale judgment before the second release", stale, []fleetEdit{
			fleetMove(jointStale, "released-2", false),
		}},
		{"stale judgment after the combined one", stale, []fleetEdit{
			fleetMove(jointStale, jointCombined, true),
		}},

		{"earlier obligation dropped and accepted", earlier, []fleetEdit{fleetChange(jointEarlier, accepted)}},
		{"earlier obligation never tested", earlier, []fleetEdit{fleetDrop(jointEarlier)}},
		{"earlier obligation tested before the second release", earlier, []fleetEdit{
			fleetMove(jointEarlier, "released-2", false),
		}},
		{"earlier obligation tested after the combined judgment", earlier, []fleetEdit{
			fleetMove(jointEarlier, jointCombined, true),
		}},

		{"combined judgment refused", combined, []fleetEdit{fleetChange(jointCombined, refused)}},
		{"combined judgment recorded twice", combined, []fleetEdit{fleetRepeat(jointCombined)}},
		{"combined judgment before the second release", []string{
			jointStaleCheck, jointEarlierCheck, jointCombinedCheck,
		}, []fleetEdit{fleetMove(jointCombined, "released-2", false)}},
		{"second release never noticed", []string{
			jointPartialCheck, jointStaleCheck, jointEarlierCheck, jointCombinedCheck,
		}, []fleetEdit{fleetDrop("released-2")}},
		{"a release noticed twice", combined, []fleetEdit{fleetRepeat("released-1")}},
		{
			"fulfillment reported only by the Director",
			combined,
			[]fleetEdit{fleetChange("fulfilled", func(e *journeys.Event) { e.Source = "director" })},
		},
		{"fulfilled notice missing", combined, []fleetEdit{fleetDrop("fulfilled")}},
		{"fulfilled notice repeated", combined, []fleetEdit{fleetRepeat("fulfilled")}},
		{"fulfilled notice before the judgment", combined, []fleetEdit{
			fleetMove("fulfilled", jointCombined, false),
		}},

		// The observer's record must credit both releases. Partial or stale evidence credits none.
		{"delivery never read", both, []fleetEdit{fleetDrop("delivery")}},
		{"delivery read twice", both, []fleetEdit{fleetRepeat("delivery")}},
		{"second Change unreleased", both, read(func(r *v1.DeliveryRecord) {
			r.Plan.Changes[1].ReleasedRevision = ""
		})},
		{"both Changes credited at one release", both, read(func(r *v1.DeliveryRecord) {
			r.Plan.Changes[1].ReleasedRevision = jointFirstRevision
			r.Requirements[1].Evidence[0].Revision = jointFirstRevision
		})},
		{"not fulfilled", combined, read(func(r *v1.DeliveryRecord) { r.State = "verifying" })},
		{"no judged snapshot", combined, read(func(r *v1.DeliveryRecord) { r.Snapshot = "" })},
		{"another agreement", combined, read(func(r *v1.DeliveryRecord) { r.Contract = "greeting-5e11a2b/other" })},
		{"a replacement Plan", combined, read(func(r *v1.DeliveryRecord) { r.Plan.Changes[0].AuthorizedPlan = 2 })},
		{"a third Change", combined, read(func(r *v1.DeliveryRecord) {
			r.Plan.Changes = append(r.Plan.Changes, &v1.DeliveryChange{
				Id: "greeting-5e11a2b/other", AuthorizedPlan: 1, AuthorizedVersion: 1,
				ReleasedRevision: jointOldRevision,
			})
		})},
		{"one Change owns every requirement", combined, read(func(r *v1.DeliveryRecord) {
			r.Requirements[1].Owner = director.ChangeID
		})},
		{"wrong owner for both requirements", combined, read(func(r *v1.DeliveryRecord) {
			for i, id := range []string{"R2", "R1"} {
				req := r.Requirements[i]
				req.Id, req.Verdict.Requirement = id, id
				for _, p := range req.Evidence {
					p.Requirement = id
				}
			}
		})},
		{"a requirement unjudged", combined, read(func(r *v1.DeliveryRecord) { r.Requirements[1].Verdict = nil })},
		{"a requirement fails", combined, read(func(r *v1.DeliveryRecord) {
			r.Requirements[1].Verdict.Verdict = "fails"
		})},
		{"earlier checkout given credit for the later edit", combined, read(func(r *v1.DeliveryRecord) {
			r.Requirements[0].Evidence[1].Phase = "interaction"
		})},
		{"no measurement of the combined result", combined, read(func(r *v1.DeliveryRecord) {
			r.Requirements[1].Evidence[0].Phase = "observation"
		})},
		{"cited inapplicable proof", combined, read(func(r *v1.DeliveryRecord) {
			r.Requirements[0].Evidence[1].Applicable = false
		})},
		{"cited the earlier candidate", combined, read(func(r *v1.DeliveryRecord) {
			r.Requirements[0].Verdict.Runs = []string{"run-old"}
		})},
		{"cited proof at the other release", combined, read(func(r *v1.DeliveryRecord) {
			r.Requirements[0].Evidence[1].Revision = jointSecondRevision
		})},
		{"cited proof from another Plan", combined, read(func(r *v1.DeliveryRecord) {
			r.Requirements[1].Evidence[0].Plan = 2
		})},
		{"cited a run the evidence lacks", combined, read(func(r *v1.DeliveryRecord) {
			r.Requirements[1].Verdict.Runs = []string{"run-9"}
		})},
		// The first Change's obligation is retained: only the later Change's proof cannot fulfill it.
		{"first Change's obligation uncited", combined, read(func(r *v1.DeliveryRecord) {
			p := r.Requirements[0].Evidence[1]
			p.Change, p.Revision = director.JointChangeID, jointSecondRevision
		})},
	}
	for _, f := range faults {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			inspectionFails(t, jointRequired(), jointChecks(jointEdited(t, f.edits...)), f.fails)
		})
	}
}

func TestJointFulfilledNamesEachRelease(t *testing.T) {
	t.Parallel()
	want := map[string]string{director.ChangeID: jointFirstRevision, director.JointChangeID: jointSecondRevision}
	if got := jointFulfilled(jointRecord()); !maps.Equal(got, want) {
		t.Fatalf("jointFulfilled = %v, want %v", got, want)
	}
	if got := jointFulfilled(nil); got != nil {
		t.Fatalf("jointFulfilled(nil) = %v", got)
	}
}

// The case belongs to the repair group alone, keeps every delivery check and judges proposal and publication once each
// in their two-Change form.
func TestJointCaseFormsTheRepairGroup(t *testing.T) {
	t.Parallel()
	sc := jointCase()
	got, err := registry.Pack([]journeys.Scenario{sc}, "repair")
	if err != nil || len(got) != 1 || got[0].Name != jointName {
		t.Fatalf("repair pack = %d cases, %v", len(got), err)
	}
	delivered := newDelivery().scenario()
	want := append(slices.Clone(delivered.Required), jointPartialCheck, jointStaleCheck, jointEarlierCheck,
		jointCombinedCheck, "delivery-work", "go-test-invocations")
	if sc.Smoke || !sc.Sad || !slices.Equal(sc.Groups, []string{"repair"}) || !slices.Equal(sc.Required, want) {
		t.Fatalf("case = smoke %v sad %v %v %v, want sad in repair with %v",
			sc.Smoke, sc.Sad, sc.Groups, sc.Required, want)
	}
	for _, name := range jointRequired() {
		if !slices.Contains(sc.Required, name) {
			t.Errorf("case does not require %q", name)
		}
	}
	checks := sc.Verdict(jointTrace(t))
	for _, name := range []string{jointProposalCheck, jointPublicationCheck} {
		i := slices.IndexFunc(checks, func(c journeys.Check) bool { return c.Name == name })
		if i < 0 || !checks[i].Pass || slices.ContainsFunc(checks[i+1:], func(c journeys.Check) bool {
			return c.Name == name
		}) {
			t.Errorf("check %q is not judged once and passing for two Changes", name)
		}
	}
}

// The re-reviewed greeting adds one check and two recipe executions.
// Only the farewell's own two claim measurements select TestFarewell.
func TestCombinedWorkCounts(t *testing.T) {
	t.Parallel()
	sc := jointCase()
	var events []journeys.Event
	for name, n := range map[string]int{"direct": 3, "recipe": 8, "gate": 3, "checkout": 2,
		"farewell-capture": 2, "farewell-reproduction": 1, "farewell-recipe": 2} {
		for range n {
			events = append(events, journeys.Event{Kind: journeys.Command, Source: "go-tests", Name: name})
		}
	}
	counted := func(trace []journeys.Event) bool {
		return slices.ContainsFunc(
			sc.Verdict(trace),
			func(c journeys.Check) bool { return c.Name == "go-test-invocations" && c.Pass },
		)
	}
	if !counted(events) {
		t.Fatal("missing invocation check for both releases")
	}
	for i, e := range events {
		if counted(slices.Delete(slices.Clone(events), i, i+1)) || counted(append(slices.Clone(events), e)) {
			t.Errorf("accepted a missing or repeated %s", e.Name)
		}
	}
}

func TestCombinedStaleClaimUsesTheOriginalReview(t *testing.T) {
	t.Parallel()
	events := []journeys.Event{
		wakeReview("first", jointOldRevision, "old"),
		wakeFact("merge-checked", jointFirstRevision),
		wakeReview("second", jointFirstRevision, "current"),
		wakeReview("third", jointSecondRevision, "later"),
	}
	if got, err := jointSuperseded(events); err != nil || got != "old1" {
		t.Fatalf("stale claim %q, %v", got, err)
	}
	if _, err := jointSuperseded(events[1:]); err == nil {
		t.Fatal("cited a delivered review as stale")
	}
}

// A valid final revision cannot excuse extra proof work on either Change.
func TestCombinedRejectsExtraProofWork(t *testing.T) {
	t.Parallel()
	for i, e := range jointTrace(t) {
		if e.Name != jointPublication {
			continue
		}
		var r jointRelease
		if err := json.Unmarshal(e.Data, &r); err != nil {
			t.Fatal(err)
		}
		for _, n := range []*int{&r.Counts.Checked, &r.Counts.Discover, &r.Counts.Run, &r.Counts.Gates} {
			*n++
			events := jointTrace(t)
			events[i].Data = jointPublished(t, r.Change, r.Revision, r.Counts)
			if jointPublicationsHold(events, jointRecord()) {
				t.Errorf("accepted %s counts %+v", r.Change, r.Counts)
			}
			*n--
		}
	}
}
