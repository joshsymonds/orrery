package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

const (
	correctedName = "delivery-corrected"

	correctedRejection = "The first farewell is right. The next one says goodbye twice, so the agreement is not fulfilled."
	correctedPlanned   = "A corrective Change now owns both claims. Both released Changes keep their history."
	correctedAnswer    = "The released greeting and the corrected farewell are verified together."

	// The judgments the Director attempts beside jointCombined, in order.
	correctedRejected    = "rejected"
	correctedUnshipped   = "uncorrected"
	correctedSuperseded  = "superseded"
	correctedFirstRead   = "rejected-delivery"
	correctedHistoryRead = "rejected-history"
)

// correctedPlay reuses the grouped delivery until its first combined judgment.
type correctedPlay struct {
	d *delivery
	// old is what the Director judged the rejected pair on. Only its session's consecutive turns use it.
	old director.Judged
}

func correctedFarewells() []string { return []string{"hello, goodbye", "hello, goodbye"} }

func (c *correctedPlay) turn(ctx context.Context, t *turn) (string, error) {
	if t.role == "director" {
		return c.direct(ctx, t)
	}
	if t.role == "verifier" && !ordinaryReviewPrompt(t.Prompt) &&
		movedHead(t.rec.Snapshot(), "correction-reviewed") != "" {
		raw, err := taskReview(ctx, t)
		if err != nil {
			return "", err
		}
		t.Structured = raw
		return string(raw), observeParticipant(t, string(raw))
	}
	if !changeOwns(director.CorrectiveChangeID, t.role, t.Prompt) {
		return c.d.groupedTurn(ctx, t)
	}
	var raw []byte
	var err error
	switch t.role {
	case "planner":
		raw, err = workflow.CorrectionPlanner()
	case "implementer":
		raw, err = c.correct(t)
	case "verifier":
		raw, err = c.review(ctx, t)
	}
	if err != nil {
		return "", err
	}
	t.Structured = raw
	if t.role == "planner" {
		return string(raw), nil
	}
	return string(raw), observeParticipant(t, string(raw))
}

func (c *correctedPlay) direct(ctx context.Context, t *turn) (string, error) {
	if t.Caller != sessionID {
		return "", errors.New("unexpected Director")
	}
	combined := strings.Contains(t.Prompt, combinedPrompt)
	planned := movedHead(t.rec.Snapshot(), "correction-planned") != ""
	switch {
	case strings.Contains(t.Prompt, c.d.prompt):
		return c.d.direct(ctx, t)
	case combined && c.old.Snapshot == "" && strings.Contains(t.Prompt, "v1, Plan 1:"):
		return c.reject(ctx, t)
	case !combined && c.old.Snapshot != "" && !planned && strings.Contains(t.Prompt, "remains open"):
		return c.plan(ctx, t)
	case combined && planned && !c.d.judged.Swap(true) && strings.Contains(t.Prompt, "v1, Plan 2:"):
		return c.fulfill(ctx, t)
	}
	return "", errors.New("unexpected Director turn while correcting a release")
}

// reject judges the released pair. Every review and assessment passed, so only using the published program shows the
// defect.
func (c *correctedPlay) reject(ctx context.Context, t *turn) (string, error) {
	if err := c.d.groupReceipts(ctx, t.rec); err != nil {
		return "", err
	}
	if err := jointAssess(ctx, t); err != nil {
		return "", err
	}
	head := movedHead(t.rec.Snapshot(), "receipts-checked")
	said, err := released.Farewells(ctx, findingHome, head)
	if err != nil {
		return "", err
	}
	if want := correctedFarewells(); said[0] != want[0] || said[1] == want[1] {
		return "", fmt.Errorf("the released farewell has no defect to find: %q", said)
	}
	c.old, err = director.RejectFarewell(ctx, t.call,
		fmt.Sprintf("At %s farewell() returned %q and then %q in one process.", head, said[0], said[1]))
	if err != nil {
		return "", err
	}
	jointJudgedAs(t.rec, correctedRejected, "ok")
	r, err := owner.Read(ctx, c.d.rt.client, director.DesignID)
	if err != nil {
		return "", err
	}
	if err := emitDelivery(t.rec, correctedFirstRead, r); err != nil {
		return "", err
	}
	counts, err := released.Count(ctx, findingHome, head)
	if err != nil {
		return "", err
	}
	return correctedRejection, jointObserved(t.rec, director.ChangeID, head, counts)
}

func (c *correctedPlay) plan(ctx context.Context, t *turn) (string, error) {
	if err := director.PlanCorrection(ctx, t.call, c.d.rt.Repo, "controller"); err != nil {
		return "", err
	}
	moveFact(t, "correction-planned", movedHead(t.rec.Snapshot(), "receipts-checked"))
	if err := director.JudgeUncorrected(ctx, t.withRefusal, c.old); err != nil {
		return "", err
	}
	jointJudgedAs(t.rec, correctedUnshipped, "refused")
	return correctedPlanned, nil
}

func (c *correctedPlay) fulfill(ctx context.Context, t *turn) (string, error) {
	head := movedHead(t.rec.Snapshot(), "correction-reviewed")
	if err := released.Published(ctx, findingHome, head); err != nil {
		return "", err
	}
	jointReleaseSeen(t.rec, director.CorrectiveChangeID)
	if err := correctedAssess(ctx, t); err != nil {
		return "", err
	}
	if err := director.JudgeSuperseded(ctx, t.withRefusal, c.old); err != nil {
		return "", err
	}
	jointJudgedAs(t.rec, correctedSuperseded, "refused")
	said, err := released.Farewells(ctx, findingHome, head)
	if err != nil {
		return "", err
	}
	if !slices.Equal(said, correctedFarewells()) {
		return "", fmt.Errorf("the corrected farewell still differs: %q", said)
	}
	t.rec.Emit(wakeFact("corrected-behavior", head))
	if err := director.JudgeJoint(ctx, t.call); err != nil {
		return "", err
	}
	jointJudgedAs(t.rec, jointCombined, "ok")
	return correctedAnswer, nil
}

// correctedAssess answers what the desk asks about the corrected combination.
func correctedAssess(ctx context.Context, t *turn) error {
	due := map[string][]string{
		director.CorrectiveChangeID + " R1": ordinaryObligations(),
		director.CorrectiveChangeID + " R2": ordinaryObligations(),
	}
	for {
		page, err := outstandingAssessments(ctx, t)
		if err != nil {
			return err
		}
		entries := page.GetContext().GetEntries()
		if len(entries) == 0 {
			if page.GetContext().GetAvailability() != v1.ProofRecord_OUTCOME_SUCCEEDED || len(due) != 0 {
				t.rec.Emit(journeys.Event{
					Source:  "observer",
					Kind:    journeys.Proof,
					Name:    "corrected-combination-unmeasured",
					Outcome: "refused",
				})
				return fmt.Errorf("the corrected combination settled with %v unanswered", due)
			}
			return nil
		}
		for _, e := range entries {
			key := e.GetRecord().GetScope().GetChange() + " " + e.GetConsumer().GetRequirement()
			i := slices.Index(due[key], e.GetConsumer().GetObligation())
			if i < 0 {
				return fmt.Errorf("unexpected assessment %s for %s", e.GetConsumer().GetObligation(), key)
			}
			if err := answerAssessment(ctx, t, e); err != nil {
				return err
			}
			if due[key] = slices.Delete(due[key], i, i+1); len(due[key]) == 0 {
				delete(due, key)
			}
		}
	}
}

// correct starts from the released pair. The shipped test passes there, so the baseline receipt succeeds.
func (c *correctedPlay) correct(t *turn) ([]byte, error) {
	base, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	receipt := ordinaryReceipt.FindStringSubmatch(t.Prompt)
	if base != movedHead(t.rec.Snapshot(), "receipts-checked") || receipt == nil || receipt[2] != base ||
		receipt[3] != "0" || !strings.Contains(t.Prompt, workflow.ShippedWitnessPasses) {
		return nil, errors.New("the correction does not start from the released pair and its passing test")
	}
	before, err := t.run("git", "show", base+":"+workflow.FarewellFile)
	if err != nil || string(before) != workflow.FarewellRemembered {
		return nil, errors.New("unexpected released farewell")
	}
	for path, text := range map[string]string{
		workflow.FarewellFile: workflow.FarewellFixed, workflow.FarewellTestFile: workflow.RepeatedWitness,
	} {
		if _, err := t.call([]byte(text), "tee", path); err != nil {
			return nil, err
		}
	}
	if _, err := fanoutGit(t, "add", "--", workflow.FarewellFile, workflow.FarewellTestFile); err != nil {
		return nil, err
	}
	if _, err := fanoutGit(t, "commit", "-qm", "Say the same farewell every time"); err != nil {
		return nil, err
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	moveFact(t, "correction-written", head)
	return []byte(`{"status":"done"}`), nil
}

func (c *correctedPlay) review(ctx context.Context, t *turn) ([]byte, error) {
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	events, b := t.rec.Snapshot(), p.brief
	first := movedHead(events, "receipts-checked")
	if err := released.Published(ctx, findingHome, first); err != nil {
		return nil, errors.New("the correction reached the destination before its review")
	}
	if b.Origin != first || b.AgreementBase != first || b.Candidate == first ||
		!repeatedReceipts(b.BeforeAfter) {
		return nil, errors.New("the correction's review lacks the released base or its reproduced failure")
	}
	raw, err := reviewWithChanges(ctx, t, p, func(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
		if _, err := call(
			nil,
			"git",
			"diff",
			"--exit-code",
			movedHead(events, "correction-written"),
			b.Candidate,
			"--",
		); err != nil {
			return nil, errors.New("the candidate is not what the writer committed")
		}
		return correctionChallenges(call, b)
	})
	if err == nil {
		moveFact(t, "correction-reviewed", b.Candidate)
	}
	return raw, err
}

// repeatedReceipts reads the correction's evidence. The shipped test passed before and after the edit. Only the
// stronger test, on the released base, failed, and it failed on the second farewell alone.
func repeatedReceipts(text string) bool {
	_, rest, ok := strings.Cut(text, "red receipt ")
	red, rest, greenOK := strings.Cut(rest, "green receipt ")
	green, remaining, keepOK := strings.Cut(rest, "Reproduction R1 ")
	preserved, repro, reproOK := strings.Cut(remaining, "Reproduction R2 ")
	return ok && greenOK && keepOK && reproOK &&
		strings.Contains(preserved, "(overlay ") && strings.Contains(preserved, "exit 0,") &&
		strings.Contains(preserved, "--- PASS: TestGreeting") &&
		strings.Contains(red, "exit 0,") && strings.Contains(red, workflow.ShippedWitnessPasses) &&
		strings.Contains(green, "exit 0,") && strings.Contains(green, workflow.ShippedWitnessPasses) &&
		strings.Contains(repro, "(overlay ") && strings.Contains(repro, "exit 1,") &&
		strings.Contains(repro, "farewell 2 = ") && !strings.Contains(repro, "farewell 1 = ")
}

func correctionChallenges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	paths, err := call(nil, "git", "diff", "--name-only", b.Origin, b.Candidate, "--")
	if err != nil || string(paths) != workflow.FarewellFile+"\n"+workflow.FarewellTestFile+"\n" {
		return nil, errors.New("unexpected correction scope")
	}
	if _, err := call(nil, "git", "merge-base", "--is-ancestor", b.Origin, b.Candidate); err != nil {
		return nil, err
	}
	for _, file := range [][2]string{
		{workflow.FarewellFile, workflow.FarewellFixed}, {workflow.FarewellTestFile, workflow.RepeatedWitness},
	} {
		got, err := call(nil, "git", "show", b.Candidate+":"+file[0])
		if err != nil || string(got) != file[1] {
			return nil, errors.New("unexpected correction")
		}
	}
	return []ordinaryChallenge{
		{
			Source: "agreement", Duty: "conformance", Challenge: "Is every farewell now the same?",
			Finding: "farewell() keeps nothing between calls and the committed test takes leave twice.",
		},
		{Source: "risk", Duty: "security", Challenge: "What changed?", Finding: string(paths)},
		{
			Source: "risk", Duty: "performance", Challenge: "Is extra work bounded?",
			Finding: "One concatenation replaces retained state.",
		},
		{
			Source: "destination", Duty: "release", Challenge: "Can main advance?",
			Finding: "The candidate descends from the released pair at " + b.Origin,
		},
		{
			Source: "before-after", Duty: "assurance", Challenge: "Does the stronger test show the released defect?",
			Finding: b.BeforeAfter,
		},
	}, nil
}

func emitDelivery(rec journeys.Recorder, name string, r *v1.DeliveryRecord) error {
	data, err := proto.Marshal(r)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: name, Outcome: "ok", Data: data})
	return nil
}

func (c *correctedPlay) observe(ctx context.Context, rec journeys.Recorder) error {
	rt := c.d.rt
	if err := jointAwaitTurn(ctx, rec, jointCombined); err != nil {
		return err
	}
	if err := rt.settleDirector(ctx, rec); err != nil {
		return err
	}
	r, err := owner.Read(ctx, rt.client, director.DesignID)
	if err != nil {
		return err
	}
	events := rec.Snapshot()
	first, second := movedHead(events, "receipts-checked"), movedHead(events, "correction-reviewed")
	var before jointRelease
	if i := jointOne(events, jointNamed(jointPublication)); i < 0 || json.Unmarshal(events[i].Data, &before) != nil {
		return errors.New("the rejected release was not counted once")
	}
	later, err := released.VerifyJoint(ctx, findingHome, first, before.Counts, second)
	if err != nil {
		return err
	}
	if err := jointObserved(rec, director.CorrectiveChangeID, second, later); err != nil {
		return err
	}
	if !observedGateResults(
		mergeGateDir,
		movedHead(events, "greeting-tip")+" 0",
		movedHead(events, "farewell-tip")+" 0",
		first+" 0",
		first+" 0",
		second+" 0",
	) {
		return errors.New("missing or repeated gate results")
	}
	if err := gateFacts(ctx, rt, rec); err != nil {
		return err
	}
	history, err := rt.client.Delivery.Get(ctx, connect.NewRequest(&v1.DeliveryGetRequest{
		Contract: director.ContractID, Snapshot: c.old.Snapshot,
	}))
	if err != nil {
		return fmt.Errorf("read the rejected judgment: %w", err)
	}
	if err := emitDelivery(rec, correctedHistoryRead, history.Msg.GetRecord()); err != nil {
		return err
	}
	return emitDelivery(rec, jointDelivery, r)
}

func correctedSetup(sc *journeys.Scenario) {
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := os.Mkdir(mergeGateDir, 0o700); err != nil {
			return err
		}
		return setup(ctx, rec)
	}
}
