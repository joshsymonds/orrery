package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

const (
	jointQuestion = "Does the first release alone fulfill our agreement?"
	jointWait     = "Only the greeting has shipped. The farewell is still due."
	jointAnswer   = "The released greeting and farewell are verified together."
)

type jointPlay struct {
	later    *farewell
	d        *delivery
	greeting script
}

func (j *jointPlay) direct(ctx context.Context, t *turn) (string, error) {
	if t.Caller != sessionID {
		return "", errors.New("unexpected Director")
	}
	switch {
	case strings.Contains(t.Prompt, j.d.prompt):
		return j.d.direct(ctx, t)
	case strings.Contains(t.Prompt, jointQuestion):
		if err := director.JudgePartial(ctx, t.withRefusal); err != nil {
			return "", err
		}
		jointJudgedAs(t.rec, jointPartial, "refused")
		return jointWait, nil
	case strings.Contains(t.Prompt, combinedPrompt) && !j.d.judged.Swap(true):
		return j.judge(ctx, t)
	default:
		return "", errors.New("unexpected joint Director turn")
	}
}

func jointJudgedAs(rec journeys.Recorder, which, outcome string) {
	rec.Emit(
		journeys.Event{
			Source:  "director",
			Kind:    journeys.Protocol,
			Name:    jointJudgment,
			Data:    []byte(which),
			Outcome: outcome,
		},
	)
}

// Check the live release vector before answering the desk. The first
// candidate's real, independently reviewed claim was superseded by a merge.
func (j *jointPlay) judge(ctx context.Context, t *turn) (string, error) {
	r, err := owner.Read(ctx, j.d.rt.client, director.DesignID)
	if err != nil {
		return "", err
	}
	first, second := jointReleasedAt(r, director.ChangeID), jointReleasedAt(r, director.JointChangeID)
	events := t.rec.Snapshot()
	if first == "" || first != movedHead(events, "merge-checked") || second == "" ||
		!independentApprovals(events, first, second) {
		return "", errors.New("missing independent reviews of the original, merge and farewell")
	}
	if err := released.Published(ctx, findingHome, second); err != nil {
		return "", err
	}
	jointReleaseSeen(t.rec, director.JointChangeID)
	if err := jointAssess(ctx, t); err != nil {
		return "", err
	}
	stale, err := jointSuperseded(events)
	if err != nil {
		return "", err
	}
	if err := director.JudgeStale(ctx, t.withRefusal, stale); err != nil {
		return "", err
	}
	jointJudgedAs(t.rec, jointStale, "refused")
	if err := director.JudgeWithoutEarlier(ctx, t.withRefusal); err != nil {
		return "", err
	}
	jointJudgedAs(t.rec, jointEarlier, "refused")
	if err := director.JudgeJoint(ctx, t.call); err != nil {
		return "", err
	}
	jointJudgedAs(t.rec, jointCombined, "ok")
	return jointAnswer, nil
}

// Take the obsolete observation from the first review. A release claim
// need not appear in the later fulfillment projection of R1.
func jointSuperseded(events []journeys.Event) (string, error) {
	for _, e := range events {
		if e.Name != ordinaryReviewEvent {
			continue
		}
		var review ordinaryReviewed
		if json.Unmarshal(e.Data, &review) == nil && review.Candidate != movedHead(events, "merge-checked") {
			i := slices.Index(review.Claims, "accepted-claim")
			if i >= 0 && i < len(review.Observations) && review.Observations[i] != "" {
				return review.Observations[i], nil
			}
		}
		break
	}
	return "", errors.New("missing superseded greeting claim")
}

// Each Change owes its own accepted claim and named package test. The desk
// may deliver them in any order, but cannot settle with an omission or repeat.
func jointAssess(ctx context.Context, t *turn) error {
	due := map[string][]string{director.ChangeID: ordinaryObligations(), director.JointChangeID: ordinaryObligations()}
	for {
		page, err := outstandingAssessments(ctx, t)
		if err != nil {
			return err
		}
		entries := page.GetContext().GetEntries()
		if len(entries) == 0 {
			if page.GetContext().GetAvailability() != v1.ProofRecord_OUTCOME_SUCCEEDED || len(due) != 0 {
				return errors.New("joint assessment settled without both Changes' evidence")
			}
			return nil
		}
		for _, e := range entries {
			change := e.GetRecord().GetScope().GetChange()
			claim := workflow.Requirement
			if change == director.JointChangeID {
				claim = workflow.FarewellRequirement
			}
			ob := e.GetConsumer().GetObligation()
			i := slices.Index(due[change], ob)
			if i < 0 || e.GetConsumer().GetRequirement() != claim {
				return fmt.Errorf("unexpected assessment %s for %s", ob, change)
			}
			if err := answerAssessment(ctx, t, e); err != nil {
				return err
			}
			due[change] = slices.Delete(due[change], i, i+1)
			if len(due[change]) == 0 {
				delete(due, change)
			}
		}
	}
}

func jointTurnFailed(e journeys.Event) bool {
	return e.Name == "turn" && e.Phase == "end" && e.Outcome != "ok"
}

func jointReleaseSeen(rec journeys.Recorder, id string) {
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: jointReleased, Data: []byte(id)})
}

// The dependent writer is a barrier, so the owner can ask the Director
// about a real partial delivery before the second Change can ship.
func (j *jointPlay) holdLaterWriter(ctx context.Context, rec journeys.Recorder) error {
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: "later-writer", Phase: "wait"})
	if err := jointAwaitTurn(ctx, rec, jointPartial); err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: "later-writer", Phase: "met"})
	return nil
}

func jointAwaitTurn(ctx context.Context, rec journeys.Recorder, which string) error {
	judged := false
	event, err := rec.Await(ctx, func(e journeys.Event) bool {
		if jointJudged(which)(e) && e.Source == "director" {
			judged = true
		}
		return jointTurnFailed(e) || judged && e.Name == "turn" && e.Role == "director" && e.Phase == "end"
	})
	if err != nil {
		return err
	}
	if event.Outcome != "ok" {
		return fmt.Errorf("participant failed before %s judgment", which)
	}
	return nil
}

func (j *jointPlay) observe(ctx context.Context, rec journeys.Recorder) error {
	rt := j.d.rt
	event, err := rec.Await(ctx, func(e journeys.Event) bool {
		return jointTurnFailed(e) || e.Name == "later-writer" && e.Phase == "wait"
	})
	if err != nil || jointTurnFailed(event) {
		return errors.New("delivery failed before the farewell writer")
	}
	r, err := owner.Read(ctx, rt.client, director.DesignID)
	if err != nil {
		return err
	}
	first := jointReleasedAt(r, director.ChangeID)
	if first == "" || jointReleasedAt(r, director.JointChangeID) != "" || !independentMerge(rec.Snapshot()) ||
		first != movedHead(rec.Snapshot(), "merge-checked") {
		return errors.New("expected the reviewed greeting alone")
	}
	earlier, err := released.Verify(ctx, findingHome, first)
	if err != nil {
		return err
	}
	if err := jointObserved(rec, director.ChangeID, first, earlier); err != nil {
		return err
	}
	jointReleaseSeen(rec, director.ChangeID)
	if _, err = rt.client.Control.Say(
		ctx,
		connect.NewRequest(&v1.SayRequest{Id: sessionID, Text: jointQuestion, PromptId: "joint-partial"}),
	); err != nil {
		return err
	}
	if err := jointAwaitTurn(ctx, rec, jointCombined); err != nil {
		return err
	}
	if err := rt.settleDirector(ctx, rec); err != nil {
		return err
	}
	prompts, replies, ok := conversationTexts(rec.Snapshot())
	if !ok || len(prompts) != 3 || prompts[0] != j.d.prompt || prompts[1] != jointQuestion ||
		!strings.Contains(prompts[2], combinedPrompt) ||
		!slices.Equal(replies, []string{proposalReply, jointWait, jointAnswer}) {
		return errors.New("owner did not receive the joint delivery conversation")
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: jointFulfilledNotice})
	r, err = owner.Read(ctx, rt.client, director.DesignID)
	if err != nil {
		return err
	}
	second := jointReleasedAt(r, director.JointChangeID)
	later, err := released.VerifyJoint(ctx, findingHome, first, earlier, second)
	if err != nil {
		return err
	}
	if err := jointObserved(rec, director.JointChangeID, second, later); err != nil {
		return err
	}
	data, err := proto.Marshal(r)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: jointDelivery, Outcome: "ok", Data: data})
	return nil
}

func jointReleasedAt(r *v1.DeliveryRecord, change string) string {
	for _, c := range r.GetPlan().GetChanges() {
		if c.GetId() == change {
			return c.GetReleasedRevision()
		}
	}
	return ""
}

func jointObserved(rec journeys.Recorder, change, revision string, counts released.Counts) error {
	data, err := json.Marshal(jointRelease{Change: change, Revision: revision, Counts: counts})
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: jointPublication, Outcome: "ok",
		Data: data})
	return nil
}
