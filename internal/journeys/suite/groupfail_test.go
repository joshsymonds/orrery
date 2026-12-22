package suite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

const (
	groupfailName  = "delivery-group-failure"
	groupfailWait  = "a farewell corrected against the released greeting"
	groupfailReply = "The farewell pins the old greeting. Correct it against the released main before publishing it."
)

// The farewell pins the greeting text on its base. It fails before its own
// edit, passes after it, and fails once the corrected greeting is present.
const groupfailWitness = `package main

import "testing"

func TestFarewell(t *testing.T) {
	if got := farewell(); got != "before, goodbye" {
		t.Errorf("farewell() = %q, want %q", got, "before, goodbye")
	}
}
`

// Two green Changes fail only together. The Shipper sees the failure and
// isolates the greeting. A neighbor lands before that answer returns, so the
// greeting needs a new decision, merge, gate and review. The farewell then
// fails its own fresh interaction and stays unpublished.
func groupfailCase() journeys.Scenario {
	d := overlapDelivery()
	d.files["farewell.witness"] = groupfailWitness
	d.participant = d.groupfailTurn
	d.finish = d.observeGroupfail
	d.configure = func() error { return os.Mkdir(mergeGateDir, 0o700) }
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = groupfailName, false, true, []string{"delivery-publication"}
	sc.Required = append(
		sc.Required,
		"concurrent-writers",
		"shipper-decisions",
		"isolated",
		"verification-work",
		"delivery-work",
	)
	verdict := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(verdict(events), func(c journeys.Check) bool { return c.Name == "proposal" })
		return append(
			checks,
			journeys.Check{Name: "proposal", Pass: jointOffered(events)},
			journeys.Check{Name: "concurrent-writers", Pass: overlappingWriters(events)},
			journeys.Check{Name: "shipper-decisions", Pass: groupfailDecisions(events)},
			journeys.Check{Name: "isolated", Pass: movedHead(events, "greeting-isolated") != "" &&
				movedHead(events, "greeting-isolated") == movedHead(events, "merge-checked")},
			journeys.Check{Name: "delivery-work", Pass: repairWork(events, groupfailBudget())},
			journeys.Check{Name: "verification-work", Pass: publicationWork(events, groupfailCounts())},
		)
	}
	return countGoWork(sc, map[string]int{
		"greeting-capture": 2, "farewell-capture": 2, "farewell-reproduction": 1, "direct": 1,
		"gate": 6, "recipe": 2, "checkout": 1,
	})
}

// Wait, group, reconsider the refusal, refresh after a concurrent push,
// and consider the remaining member. Only one Change reaches review.
func groupfailBudget() map[string]int {
	b := overlapBudget()
	b["start/judge"], b["prompt/judge"] = 5, 5
	b["start/planner"], b["prompt/planner"] = 3, 3
	b["start/integrator"], b["prompt/integrator"], b["integrator/git"] = 2, 2, 8
	b["start/verifier"], b["prompt/verifier"] = 1, 1
	b["verifier/git"], b["verifier/orrery"] = 5, 17
	b["prompt/director"], b["director/orrery"] = 3, 4
	delete(b, "event/director/judgment")
	return b
}

// Two integration gates, one refused gate per member on the group, then one
// gate for each later merge. Only the greeting reaches release proof, whose
// two runs take eight discoveries. The two task starts take the other four.
func groupfailCounts() released.Counts {
	return released.Counts{Published: 1, Checked: 2, Gates: 6, Run: 2, Discover: 12}
}

// Each decision follows the event that required it.
func groupfailDecisions(events []journeys.Event) bool {
	last := -1
	for _, name := range []string{
		"group-wait", "greeting-tip", "group-refused", "target-advanced", "greeting-chosen", "merge-commit",
		"merge-checked", "farewell-chosen", "farewell-merge", "farewell-refused",
		"farewell-planned", "farewell-held",
	} {
		i := jointOne(events, jointNamed(name))
		if i <= last {
			return false
		}
		last = i
	}
	return true
}

func (d *delivery) groupfailTurn(ctx context.Context, t *turn) (string, error) {
	events := t.rec.Snapshot()
	moved, merged := movedHead(events, "target-advanced"), movedHead(events, "merge-checked")
	switch t.role {
	case "planner":
		if head := movedHead(events, "farewell-merge"); head != "" {
			return groupfailRecovery(t, events, head)
		}
		return d.overlapTurn(ctx, t)
	case "implementer":
		raw, err := d.overlapWrite(ctx, t, farewellOwns(t.role, t.Prompt), "group-wait")
		if err != nil {
			return "", err
		}
		t.Structured = raw
		return string(raw), observeParticipant(t, string(raw))
	case "judge":
		return d.groupfailShipping(ctx, t, events)
	case "integrator":
		if merged == "" {
			return neighbor(false).mergeInto(t, movedHead(events, "greeting-tip"), moved, groupfailGates(events)...)
		}
		both := neighborChange{file: "greeting.go\ngreeting_test.go\nneighbor.txt"}
		return both.mergeAs(t, "farewell-merge", movedHead(events, "farewell-tip"), merged, groupfailGates(events)...)
	case "verifier":
		return d.groupfailReview(ctx, t, events)
	case "director":
		if strings.Contains(t.Prompt, d.prompt) {
			return d.direct(ctx, t)
		}
		return groupfailHandoff(t, events)
	}
	return "", errors.New("unexpected participant after a failed group")
}

// groupfailGates lists every gate result the events so far account for.
func groupfailGates(events []journeys.Event) []string {
	gates := []string{movedHead(events, "greeting-tip") + " 0", movedHead(events, "farewell-tip") + " 0"}
	if group := movedHead(events, "group-refused"); group != "" {
		gates = append(gates, group+" 1", group+" 1")
	}
	if head := movedHead(events, "merge-commit"); head != "" {
		gates = append(gates, head+" 0")
	}
	if head := movedHead(events, "farewell-merge"); head != "" {
		gates = append(gates, head+" 1")
	}
	return gates
}

func (d *delivery) groupfailShipping(ctx context.Context, t *turn, events []journeys.Event) (string, error) {
	if movedHead(events, "farewell-tip") == "" {
		return d.groupShipping(t)
	}
	_, observations, _ := strings.Cut(t.Prompt, "Observed Git heads by Change:\n")
	heads, _, found := strings.Cut(observations, "Shipping instructions:")
	at := func(head string) bool { return found && strings.Contains(heads, "refs/heads/main at "+head) }
	moved, merged := movedHead(events, "target-advanced"), movedHead(events, "merge-checked")
	member, why := director.ChangeID, "The pair fails together. Ship the greeting alone and leave the farewell to be corrected."
	switch {
	case moved == "":
		group, err := groupfailRefused(events)
		if err != nil {
			return "", err
		}
		if err := d.noPublication(ctx); err != nil {
			return "", err
		}
		if !at(*d.initial.Load()) || !strings.Contains(t.Prompt, group) || !strings.Contains(t.Prompt, "TestFarewell") {
			return "", errors.New("the Shipper was not told why its group came back")
		}
		moveFact(t, "group-refused", group)
		head, err := neighbor(false).advanceDestination(ctx, *d.initial.Load())
		if err != nil {
			return "", err
		}
		moveFact(t, "target-advanced", head)
	case merged == "":
		if !at(moved) {
			return "", errors.New("an answer about the old main was used after it moved")
		}
		moveFact(t, "greeting-chosen", moved)
	default:
		if !at(merged) {
			return "", errors.New("the farewell was offered on a superseded main")
		}
		member, why = director.JointChangeID, "The greeting is released. Check the farewell against it."
		moveFact(t, "farewell-chosen", merged)
	}
	raw, err := json.Marshal(map[string]any{"status": "done", "members": []string{member}, "reason": why})
	t.Structured = raw
	return string(raw), err
}

// groupfailRefused reads the one commit both members' gates refused from the
// gates' own records.
func groupfailRefused(events []journeys.Event) (string, error) {
	entries, err := os.ReadDir(mergeGateDir)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		raw, err := os.ReadFile(mergeGateDir + "/" + entry.Name())
		if err != nil {
			return "", err
		}
		if head, refused := strings.CutSuffix(string(raw), " 1"); refused &&
			observedGateResults(mergeGateDir, append(groupfailGates(events), head+" 1", head+" 1")...) {
			return head, nil
		}
	}
	return "", errors.New("missing a refused gate per member on one combined commit")
}

func (d *delivery) groupfailReview(ctx context.Context, t *turn, events []journeys.Event) (string, error) {
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return "", err
	}
	b, moved, head := p.brief, movedHead(events, "target-advanced"), movedHead(events, "merge-commit")
	refs, err := originHeads(ctx)
	if err != nil || !untouchedOrigin(moved, refs) || noPublishScript() != nil {
		return "", errors.New("the destination changed before approval")
	}
	if b.Change != director.ChangeID || head == "" || b.Candidate != head || b.Origin != moved ||
		b.AgreementBase != *d.initial.Load() ||
		!strings.Contains(b.BeforeAfter, "Admitted Done gate check passed on "+head) ||
		strings.Contains(b.BeforeAfter, movedHead(events, "group-refused")) ||
		!observedGateResults(mergeGateDir, groupfailGates(events)...) {
		return "", errors.New("review lacks a fresh gate on the isolated merge or cites the failed group")
	}
	moveFact(t, "merge-checked", head)
	raw, err := reviewWithChanges(ctx, t, p, d.overlapChanges)
	if err != nil {
		return "", err
	}
	t.Structured = raw
	return string(raw), observeParticipant(t, string(raw))
}

func groupfailHandoff(t *turn, events []journeys.Event) (string, error) {
	head := movedHead(events, "farewell-merge")
	if planned := movedHead(events, "farewell-planned"); planned != "" && strings.Contains(t.Prompt, groupfailWait) &&
		!slices.ContainsFunc(events, jointNamed("farewell-held")) {
		moveFact(t, "farewell-held", planned)
		return groupfailReply, nil
	}
	if head == "" || slices.ContainsFunc(events, jointNamed("farewell-refused")) ||
		!strings.Contains(t.Prompt, `id="epic:`+director.JointChangeID+`:tell:`) ||
		!strings.Contains(t.Prompt, workflow.FarewellTest) || strings.Contains(t.Prompt, combinedPrompt) ||
		!observedGateResults(mergeGateDir, groupfailGates(events)...) {
		return "", errors.New("expected one handoff for the farewell's own failed merge")
	}
	moveFact(t, "farewell-refused", head)
	return groupfailReply, nil
}

// groupfailRecovery answers the farewell's planner once. It must be told of the
// Change's own failed merge, and leaves the correction for later work.
func groupfailRecovery(t *turn, events []journeys.Event, head string) (string, error) {
	if !farewellOwns(t.role, t.Prompt) || slices.ContainsFunc(events, jointNamed("farewell-planned")) ||
		!strings.Contains(t.Prompt, head) || !strings.Contains(t.Prompt, workflow.FarewellTest) {
		return "", errors.New("expected one recovery decision for the farewell's own failed merge")
	}
	moveFact(t, "farewell-planned", head)
	raw, err := json.Marshal(map[string]any{
		"status": "done", "outcome": "wait", "decisions": []string{groupfailReply},
		"tasks": []any{}, "questions": []any{},
		"actions": []map[string]string{
			{"kind": "wait", "args": `{"for":"` + groupfailWait + `"}`, "reason": groupfailReply},
		},
	})
	t.Structured = raw
	return string(raw), err
}

func (d *delivery) observeGroupfail(ctx context.Context, rec journeys.Recorder) error {
	held := false
	e, err := rec.Await(ctx, func(e journeys.Event) bool {
		held = held || e.Name == "farewell-held"
		return jointTurnFailed(e) || held && e.Name == "turn" && e.Role == "director" && e.Phase == "end"
	})
	if err != nil || e.Outcome != "ok" {
		return errors.New("the failed group did not settle")
	}
	if err := d.rt.settleDirector(ctx, rec); err != nil {
		return err
	}
	r, err := owner.Read(ctx, d.rt.client, director.DesignID)
	if err != nil {
		return err
	}
	events := rec.Snapshot()
	head := movedHead(events, "merge-checked")
	if err := groupfailRecord(r, head); err != nil {
		return err
	}
	if !observedGateResults(mergeGateDir, groupfailGates(events)...) {
		return errors.New("unaccounted gate results")
	}
	git := func(args ...string) error {
		_, err := fanoutGitIn(ctx, findingGitHost(), findingHome+"/origin.git", args...)
		return err
	}
	if err := git("merge-base", "--is-ancestor", movedHead(events, "target-advanced"), head); err != nil {
		return errors.New("lost the neighbor's push")
	}
	for _, name := range []string{"farewell-tip", "group-refused", "farewell-merge"} {
		if movedHead(events, name) == "" {
			return errors.New("missing private revision: " + name)
		}
		if git("cat-file", "-e", movedHead(events, name)+"^{commit}") == nil {
			return errors.New(name + " reached the private origin")
		}
	}
	counts, err := released.Verify(ctx, findingHome, head)
	if err != nil {
		return err
	}
	data, err := json.Marshal(counts)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok", Data: data})
	rec.Emit(wakeFact("greeting-isolated", jointReleasedAt(r, director.ChangeID)))
	return gateFacts(ctx, d.rt, rec)
}

// groupfailRecord holds when only the greeting is credited, at the revision
// that was checked alone.
func groupfailRecord(r *v1.DeliveryRecord, head string) error {
	if head == "" || jointReleasedAt(r, director.ChangeID) != head || jointReleasedAt(r, director.JointChangeID) != "" {
		return errors.New("wrong release credit")
	}
	found := false
	for _, c := range r.GetPlan().GetChanges() {
		if c.GetId() == director.JointChangeID {
			found = true
		}
		if c.GetId() == director.JointChangeID && c.GetPhase() != "stopped" {
			return errors.New("the farewell did not stop at its own failure")
		}
	}
	if !found {
		return errors.New("missing farewell in delivery plan")
	}
	if r.GetState() == "fulfilled" {
		return errors.New("a partial delivery was fulfilled")
	}
	return nil
}

func TestGroupFailureSelection(t *testing.T) {
	t.Parallel()
	for _, proof := range []string{"case-" + groupfailName, "delivery-publication"} {
		cases, err := selectCases(proof, true)
		if err != nil ||
			!slices.ContainsFunc(cases, func(sc journeys.Scenario) bool { return sc.Name == groupfailName }) {
			t.Fatalf("%s does not select %s: %v", proof, groupfailName, err)
		}
	}
}

func TestGroupFailureCredit(t *testing.T) {
	t.Parallel()
	record := func() *v1.DeliveryRecord {
		return &v1.DeliveryRecord{Plan: &v1.DeliveryPlan{Changes: []*v1.DeliveryChange{
			{Id: director.ChangeID, Phase: "released", ReleasedRevision: wakeMerge},
			{Id: director.JointChangeID, Phase: "stopped"},
		}}}
	}
	if err := groupfailRecord(record(), wakeMerge); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*v1.DeliveryRecord){
		"missing peer":         func(r *v1.DeliveryRecord) { r.Plan.Changes = r.Plan.Changes[:1] },
		"failed peer credited": func(r *v1.DeliveryRecord) { r.Plan.Changes[1].ReleasedRevision = wakeMerge },
		"other revision":       func(r *v1.DeliveryRecord) { r.Plan.Changes[0].ReleasedRevision = wakeCandidate },
		"peer still releasing": func(r *v1.DeliveryRecord) { r.Plan.Changes[1].Phase = "releasing" },
		"fulfilled":            func(r *v1.DeliveryRecord) { r.State = "fulfilled" },
	} {
		r := record()
		change(r)
		if groupfailRecord(r, wakeMerge) == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
