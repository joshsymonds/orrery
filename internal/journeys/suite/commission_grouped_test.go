package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
)

func TestCommissionGroupedFulfillment(t *testing.T) {
	t.Parallel()
	record := func() *v1.DeliveryRecord {
		r := jointRecord()
		r.Plan.Changes[0].ReleasedRevision = jointSecondRevision
		p := r.Requirements[0].Evidence[1]
		p.Revision, p.Phase = jointSecondRevision, "interaction"
		return r
	}
	if pairFulfilled(record(), true) == nil || jointFulfilled(record()) != nil ||
		pairFulfilled(jointRecord(), true) != nil {
		t.Fatal("lost independent interaction proofs at a single shared revision")
	}
	for name, change := range map[string]func(*v1.DeliveryRecord){
		"missing peer": func(r *v1.DeliveryRecord) { r.Plan.Changes[1].ReleasedRevision = "" },
		"stale":        func(r *v1.DeliveryRecord) { r.Requirements[0].Evidence[1].Revision = jointFirstRevision },
		"other owner":  func(r *v1.DeliveryRecord) { r.Requirements[1].Evidence[0].Change = r.Plan.Changes[0].Id },
		"local only":   func(r *v1.DeliveryRecord) { r.Requirements[0].Evidence[1].Phase = "observation" },
	} {
		r := record()
		change(r)
		if pairFulfilled(r, true) != nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func groupedCase() journeys.Scenario {
	d := overlapDelivery()
	d.participant = d.groupedTurn
	d.finish = d.observeGroup
	return groupedScenario(d, groupedBudget)
}

func groupedScenario(d *delivery, budget func() map[string]int) journeys.Scenario {
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Groups = "commission-grouped", false, []string{"commissioning"}
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := os.Mkdir(mergeGateDir, 0700); err != nil {
			return err
		}
		return setup(ctx, rec)
	}
	sc.Required = append(
		sc.Required,
		"concurrent-writers",
		"independent-reviews",
		"group-receipts",
		"combined",
		"delivery-work",
		"verification-work",
	)
	verdict := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(verdict(events), func(c journeys.Check) bool { return c.Name == "proposal" })
		r := jointDelivered(events)
		head := jointReleasedAt(r, director.ChangeID)
		first, notices := jointNotices(events)
		hi := max(first[director.ChangeID], first[director.JointChangeID])
		// Same proof work as overlap. Each member gates its own tip and
		// the shared commit. Only the publisher runs the two effects.
		want := released.Counts{Published: 1, Checked: 2, Discover: 32, Run: 8, Gates: 4}
		return append(
			checks,
			journeys.Check{Name: "proposal", Pass: jointOffered(events)},
			journeys.Check{Name: "concurrent-writers", Pass: overlappingWriters(events)},
			journeys.Check{Name: "independent-reviews", Pass: groupReviews(events, head)},
			journeys.Check{
				Name: "group-receipts",
				Pass: head != "" && head == jointReleasedAt(r, director.JointChangeID) &&
					head == movedHead(events, "receipts-checked"),
			},
			journeys.Check{
				Name: "combined",
				Pass: jointRecorded(events, hi, notices) && pairFulfilled(r, true) != nil && combinedReady(r),
			},
			journeys.Check{Name: "delivery-work", Pass: jointAssessmentWork(events, budget())},
			journeys.Check{Name: "verification-work", Pass: publicationWork(events, want)},
		)
	}
	return countGoWork(sc, map[string]int{
		"direct": 1, "greeting-capture": 2, "recipe": 6, "gate": 4, "checkout": 1,
		"farewell-capture": 2, "farewell-reproduction": 1, "farewell-recipe": 2,
	})
}

// Both writers have committed before the Shipper can select the pair.
// Hold the farewell result through the first queue observation so the
// second decision must be triggered by a real arrival.
func (d *delivery) groupedTurn(ctx context.Context, t *turn) (string, error) {
	var raw []byte
	var err error
	switch t.role {
	case "planner":
		return d.overlapTurn(ctx, t)
	case "director":
		if strings.Contains(t.Prompt, d.prompt) {
			return d.direct(ctx, t)
		}
		if !strings.Contains(t.Prompt, combinedPrompt) || d.judged.Swap(true) {
			return "", errors.New("unexpected group wake")
		}
		if err := d.groupReceipts(ctx, t.rec); err != nil {
			return "", err
		}
		return judgePair(ctx, t)
	case "implementer":
		raw, err = d.overlapWrite(ctx, t, farewellOwns(t.role, t.Prompt), "group-wait")
	case "judge":
		return d.groupShipping(t)
	case "verifier":
		raw, err = d.groupReview(ctx, t)
	default:
		return "", errors.New("unexpected grouped participant")
	}
	if err != nil {
		return "", err
	}
	t.Structured = raw
	return string(raw), observeParticipant(t, string(raw))
}

var groupOffer = regexp.MustCompile(`(?m)^(\S+) ready=(true|false)(?: effects=(\S+) tip=(\S+))? `)

func (d *delivery) groupShipping(t *turn) (string, error) {
	_, observations, found := strings.Cut(t.Prompt, "Observed Git heads by Change:\n")
	heads, _, _ := strings.Cut(observations, "Shipping instructions:")
	if !found || !strings.Contains(heads, "refs/heads/main at "+*d.initial.Load()) {
		return "", errors.New("missing current publication head")
	}
	rows := groupOffer.FindAllStringSubmatch(t.Prompt, -1)
	offers := map[string][]string{}
	for _, row := range rows {
		offers[row[1]] = row
	}
	a, b := offers[director.ChangeID], offers[director.JointChangeID]
	if !strings.Contains(t.Prompt, "Choose what to ship") || len(rows) != 2 || a == nil || b == nil || a[2] != "true" ||
		!findingCommitID.MatchString(a[4]) {
		return "", errors.New("missing greeting and farewell queue")
	}
	events := t.rec.Snapshot()
	members := jointChanges()
	why := "Ship both ready contributions to the same checkout and check their shared greeting interface together."
	var reconsider int64
	if b[2] == "false" {
		if slices.ContainsFunc(events, jointNamed("group-wait")) {
			return "", errors.New("repeated wait")
		}
		members = []string{}
		why = "Wait for the concurrent farewell so the shared interface can ship together."
		// The other writer can arrive before the wait is stored.
		// Keep the fallback deadline outside this world's lifetime.
		reconsider = time.Now().Add(worldTimeout).Unix()
		moveFact(t, "group-wait", a[4])
	} else {
		if movedHead(events, "group-wait") != a[4] || a[3] != b[3] || a[3] == "-" ||
			!findingCommitID.MatchString(b[4]) ||
			a[4] == b[4] {
			return "", errors.New("incompatible group offer")
		}
		moveFact(t, "greeting-tip", a[4])
		moveFact(t, "farewell-tip", b[4])
	}
	answer := map[string]any{"status": "done", "members": members, "reason": why}
	if len(members) == 0 {
		answer["reconsider"] = reconsider
	}
	raw, err := json.Marshal(answer)
	t.Structured = raw
	return string(raw), err
}

func (d *delivery) groupReview(ctx context.Context, t *turn) ([]byte, error) {
	if err := d.noPublication(ctx); err != nil {
		return nil, err
	}
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	b := p.brief
	events := t.rec.Snapshot()
	name := "greeting"
	if b.Change == director.JointChangeID {
		name = "farewell"
	}
	tip := movedHead(events, name+"-tip")
	if !slices.Contains(jointChanges(), b.Change) || tip == "" || b.Origin != *d.initial.Load() ||
		b.AgreementBase != b.Origin ||
		!strings.Contains(b.BeforeAfter, "Original integration at "+tip+".") ||
		!strings.Contains(b.BeforeAfter, "Admitted Done gate check passed on "+b.Candidate) {
		return nil, errors.New("group review lacks original integration or merged gate")
	}
	if _, err := fanoutGit(t, "diff", "--exit-code", movedHead(events, name+"-written"), tip, "--"); err != nil {
		return nil, err
	}
	if _, err := fanoutGit(t, "merge-base", "--is-ancestor", tip, b.Candidate); err != nil {
		return nil, err
	}
	paths, err := fanoutGit(t, "diff", "--name-only", b.Origin, b.Candidate, "--")
	if err != nil || paths != "farewell.go\nfarewell_test.go\ngreeting.go\ngreeting_test.go" {
		return nil, errors.New("unexpected group scope")
	}
	raw, err := reviewWithChanges(ctx, t, p, func(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
		return d.contributionChanges(call, b, tip)
	})
	if err == nil {
		moveFact(t, name+"-reviewed", b.Candidate)
	}
	return raw, err
}

func groupReviews(events []journeys.Event, head string) bool {
	if head == "" || head != movedHead(events, "greeting-reviewed") || head != movedHead(events, "farewell-reviewed") {
		return false
	}
	// The two contributions have the same candidate and obligation names.
	// Bind each approval to the attempt that actually checked that Change.
	owners := map[string]string{}
	for _, e := range events {
		if e.Source != "observer" {
			continue
		}
		switch e.Name {
		case "greeting-reviewed":
			owners[e.Attempt] = director.ChangeID
		case "farewell-reviewed":
			owners[e.Attempt] = director.JointChangeID
		}
	}
	attempts, observations := map[string]bool{}, map[string]bool{}
	callers := map[string]bool{}
	for _, e := range events {
		if e.Name != ordinaryReviewEvent {
			continue
		}
		candidate, err := approvedCandidate([]journeys.Event{e})
		var review ordinaryReviewed
		if err != nil || candidate != head || e.Attempt == "" || attempts[e.Attempt] ||
			json.Unmarshal(e.Data, &review) != nil ||
			review.Caller == "" || callers[review.Caller] || review.Change == "" || owners[e.Attempt] != review.Change || len(review.Observations) != 2 {
			return false
		}
		attempts[e.Attempt], callers[review.Caller] = true, true
		for _, id := range review.Observations {
			if id == "" || observations[id] {
				return false
			}
			observations[id] = true
		}
	}
	return len(attempts) == 2
}

// The participant's launch identifies the step. The controller must list
// that completed verifier under the Change whose brief the participant saw.
func groupReviewer(events []journeys.Event, id string, steps []*v1.EpicStep) bool {
	for _, e := range events {
		var review ordinaryReviewed
		if e.Name != ordinaryReviewEvent || json.Unmarshal(e.Data, &review) != nil || review.Change != id {
			continue
		}
		return slices.ContainsFunc(steps, func(s *v1.EpicStep) bool {
			return s.GetAgent() == "verifier" && s.GetReadOnly() && s.GetEnd() == "done" &&
				review.Caller != "" && s.GetId() == review.Caller
		})
	}
	return false
}

func (d *delivery) groupReceipts(ctx context.Context, rec journeys.Recorder) error {
	events := rec.Snapshot()
	head := movedHead(events, "greeting-reviewed")
	if !groupReviews(events, head) {
		return errors.New("missing independent group reviews")
	}
	if err := released.Published(ctx, findingHome, head); err != nil {
		return err
	}
	for _, id := range jointChanges() {
		response, err := d.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: id}))
		if err != nil {
			return err
		}
		if !groupReviewer(events, id, response.Msg.GetSteps()) {
			return fmt.Errorf("missing completed verifier of %s", id)
		}
		if response.Msg.GetEpic().GetId() != id || !groupSteps(response.Msg.GetReleases(), head) {
			return fmt.Errorf("missing shared publication receipts for %s", id)
		}
		jointReleaseSeen(rec, id)
	}
	rec.Emit(wakeFact("receipts-checked", head))
	return nil
}

func groupSteps(runs []*v1.EpicReleaseRun, head string) bool {
	want := []string{"1 Fast-forward origin's main", "2 Publish the release candidate"}
	var attempt int64
	next := 0
	for _, r := range runs {
		if r.GetPart() != "release" {
			continue
		}
		if next == 0 {
			attempt = r.GetAttempt()
		}
		if next >= len(want) || !strings.HasPrefix(r.GetStep(), want[next]) || r.GetPosition() != int64(next+1) ||
			!r.GetPassed() || r.GetStart() != head || r.GetHead() != head || r.GetAttempt() != attempt {
			return false
		}
		next++
	}
	return next == len(want)
}

func (d *delivery) observeGroup(ctx context.Context, rec journeys.Recorder) error {
	if err := d.awaitPair(ctx, rec); err != nil {
		return err
	}
	r, err := owner.Read(ctx, d.rt.client, director.DesignID)
	if err != nil {
		return err
	}
	events := rec.Snapshot()
	head := movedHead(events, "receipts-checked")
	counts, err := released.VerifyGrouped(ctx, findingHome, head)
	if err != nil {
		return err
	}
	if !observedGateResults(
		mergeGateDir,
		movedHead(events, "greeting-tip")+" 0",
		movedHead(events, "farewell-tip")+" 0",
		head+" 0",
		head+" 0",
	) {
		return errors.New("missing original or shared gate results")
	}
	if err := gateFacts(ctx, d.rt, rec); err != nil {
		return err
	}
	data, err := json.Marshal(counts)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok", Data: data})
	data, err = proto.Marshal(r)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: jointDelivery, Outcome: "ok", Data: data})
	return nil
}

// A wait request and a selection replace the solo decision. The controller
// composes the group directly. Each reviewer also compares the writer
// tree, checks ancestry and inspects the combined diff.
func groupedBudget() map[string]int {
	b := overlapBudget()
	b["start/judge"], b["prompt/judge"] = 2, 2
	delete(b, "start/integrator")
	delete(b, "prompt/integrator")
	delete(b, "integrator/git")
	b["verifier/git"] = 2 * (4 + 3)
	return b
}

func TestCommissionGroupedReceipts(t *testing.T) {
	t.Parallel()
	push := &v1.EpicReleaseRun{
		Part: "release", Step: "1 Fast-forward origin's main", Position: 1, Attempt: 1,
		Start: wakeMerge, Head: wakeMerge, Passed: true,
	}
	publish := &v1.EpicReleaseRun{
		Part: "release", Step: "2 Publish the release candidate", Position: 2, Attempt: 1,
		Start: wakeMerge, Head: wakeMerge, Passed: true,
	}
	runs := []*v1.EpicReleaseRun{push, publish}
	if !groupSteps(runs, wakeMerge) {
		t.Fatal("lost complete receipts")
	}
	if groupSteps(runs[:1], wakeMerge) || groupSteps([]*v1.EpicReleaseRun{push, publish, publish}, wakeMerge) ||
		groupSteps(runs, wakeCandidate) {
		t.Fatal("accepted incomplete, repeated or superseded publication")
	}
	publish.Attempt++
	if groupSteps(runs, wakeMerge) {
		t.Fatal("accepted receipts from different attempts")
	}
}

func TestCommissionGroupIndex(t *testing.T) {
	t.Parallel()
	rows := groupOffer.FindAllStringSubmatch("a ready=true effects=a tip=left releasing\nb ready=false building\n", -1)
	if len(rows) != 2 || rows[0][3] != "a" || rows[0][4] != "left" || rows[1][2] != "false" || rows[1][4] != "" {
		t.Fatalf("missing offer or approaching contribution: %v", rows)
	}
}
