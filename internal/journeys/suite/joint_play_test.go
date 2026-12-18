package suite

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// jointPlay is the joint case's Director, its hold on the later writer and its observer. The Director proposes the
// two-Change Plan, attempts a partial judgment at the first release notice, and once both Changes have shipped and
// combined verification is due attempts the stale and earlier-obligation judgments before recording the combined one.
type jointPlay struct {
	later *farewell
	d     *delivery
	// mu orders the Director's state across its turns.
	mu        sync.Mutex
	announced map[string]bool
	verifying bool
	judged    bool
}

func (j *jointPlay) direct(ctx context.Context, t *turn) (string, error) {
	if t.Caller != sessionID {
		return "", errors.New("unexpected Director")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, id := range jointChanges() {
		if strings.Contains(t.Prompt, `kind="release" id="epic:`+id+`:released"`) {
			return j.release(ctx, t, id)
		}
	}
	switch {
	case j.judged && jointTold(t.Prompt):
		jointNotice(t.rec, jointFulfilledNotice, "")
		return "The greeting says hello, then goodbye, in the published version.", nil
	case j.judged &&
		strings.Contains(t.Prompt, director.ContractID+" v1, Plan 1: verify the combined delivered result."):
		jointNotice(t.rec, "stale-wake", "")
		return "The same releases were already judged.", nil
	case strings.Contains(t.Prompt, "verify the combined delivered result."):
		j.verifying = true
		return j.judge(ctx, t)
	case strings.Contains(t.Prompt, "the owner accepted it at version 1."):
		jointNotice(t.rec, "accepted-notice", "")
		return "I will wait for delivery.", nil
	case strings.Contains(t.Prompt, director.Prompt):
		if err := director.ProposeJoint(ctx, t.call, j.d.rt.Repo, "controller", time.Now()); err != nil {
			return "", err
		}
		return "Review the proposed agreement and plan.", nil
	default:
		return "", errors.New("unexpected Director turn")
	}
}

// jointTold reports whether prompt is a joint Change's notice that the agreement is fulfilled.
func jointTold(prompt string) bool {
	return strings.Contains(prompt, director.ContractID+" v1 fulfilled") && slices.ContainsFunc(jointChanges(),
		func(id string) bool { return strings.Contains(prompt, `kind="tell" id="epic:`+id+`:tell:`) })
}

func jointNotice(rec journeys.Recorder, name, data string) {
	rec.Emit(journeys.Event{Source: "director", Kind: journeys.Protocol, Name: name, Data: []byte(data)})
}

func jointJudgedAs(rec journeys.Recorder, which, outcome string) {
	rec.Emit(journeys.Event{Source: "director", Kind: journeys.Protocol, Name: jointJudgment, Data: []byte(which),
		Outcome: outcome})
}

// release announces Change id. At the first announcement only that Change has shipped, so the Director attempts to
// judge the agreement by it and the engine must refuse.
func (j *jointPlay) release(ctx context.Context, t *turn, id string) (string, error) {
	jointNotice(t.rec, jointReleased, id)
	if j.announced[id] {
		return "That release was already announced.", nil
	}
	j.announced[id] = true
	if len(j.announced) == 1 {
		if err := director.JudgePartial(ctx, t.withRefusal); err != nil {
			return "", err
		}
		jointJudgedAs(t.rec, jointPartial, "refused")
		return "One Change has shipped; the combined result waits for the other.", nil
	}
	return j.judge(ctx, t)
}

// judge runs once both Changes have been announced and combined verification is due, whichever comes last.
func (j *jointPlay) judge(ctx context.Context, t *turn) (string, error) {
	if j.judged || !j.verifying || len(j.announced) < len(jointChanges()) {
		return "Waiting for both releases and the combined verification.", nil
	}
	if err := j.d.rt.awaitProofs(ctx, t.rec); err != nil {
		return "", err
	}
	for _, attempt := range []struct {
		which string
		judge func(context.Context, director.Call) error
	}{{jointStale, director.JudgeStale}, {jointEarlier, director.JudgeWithoutEarlier}} {
		if err := attempt.judge(ctx, t.withRefusal); err != nil {
			return "", err
		}
		jointJudgedAs(t.rec, attempt.which, "refused")
	}
	if err := director.JudgeJoint(ctx, t.call); err != nil {
		return "", err
	}
	j.judged = true
	jointJudgedAs(t.rec, jointCombined, "ok")
	return "The released greeting and farewell are verified together.", nil
}

// jointTurnFailed matches a participant turn that ended without success.
func jointTurnFailed(e journeys.Event) bool {
	return e.Name == "turn" && e.Phase == "end" && e.Outcome != "ok"
}

// holdLaterWriter holds a writer that starts once a Change has released until the Director's partial judgment and the
// observer's check of that release are recorded, so the later Change cannot ship before either.
func (j *jointPlay) holdLaterWriter(ctx context.Context, rec journeys.Recorder) error {
	r, err := owner.Read(ctx, j.d.rt.client, director.DesignID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(r.GetPlan().GetChanges(), func(c *v1.DeliveryChange) bool {
		return c.GetReleasedRevision() != ""
	}) {
		return nil
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: "later-writer", Phase: "wait"})
	for _, want := range []func(journeys.Event) bool{jointJudged(jointPartial), jointNamed(jointPublication)} {
		e, awaitErr := rec.Await(ctx, func(e journeys.Event) bool { return jointTurnFailed(e) || want(e) })
		if awaitErr != nil {
			return awaitErr
		}
		if jointTurnFailed(e) {
			return errors.New("a delivery participant failed before the later writer")
		}
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: "later-writer", Phase: "met"})
	return nil
}

// observe verifies the first release while it is the only one, then, once the Director has announced fulfillment,
// the later release with both in the world, and reports the final delivery.
func (j *jointPlay) observe(ctx context.Context, rec journeys.Recorder) error {
	rt := j.d.rt
	notice, err := rec.Await(ctx, func(e journeys.Event) bool {
		return jointTurnFailed(e) ||
			e.Name == jointReleased && e.Source == "director" && slices.Contains(jointChanges(), string(e.Data))
	})
	if err != nil {
		return err
	}
	if notice.Name != jointReleased {
		return errors.New("delivery participant failed")
	}
	first := string(notice.Data)
	r, err := owner.Read(ctx, rt.client, director.DesignID)
	if err != nil {
		return err
	}
	firstAt := jointReleasedAt(r, first)
	if firstAt == "" {
		return errors.New("the announced Change has no released revision")
	}
	earlier, err := released.Verify(ctx, "/work/home", firstAt)
	if err != nil {
		return err
	}
	if err := jointObserved(rec, first, firstAt, earlier); err != nil {
		return err
	}
	if err := jointAwaitFulfilled(ctx, rec); err != nil {
		return err
	}
	// The joint Director's turns include every turn of the one-Change delivery, which settles after three closures.
	if err := awaitClosures(ctx, rec, 3); err != nil {
		return err
	}
	if r, err = owner.Read(ctx, rt.client, director.DesignID); err != nil {
		return err
	}
	second := jointChanges()[slices.IndexFunc(jointChanges(), func(id string) bool { return id != first })]
	secondAt := jointReleasedAt(r, second)
	if secondAt == "" {
		return errors.New("the later Change has no released revision")
	}
	later, err := released.VerifyJoint(ctx, "/work/home", firstAt, earlier, secondAt)
	if err != nil {
		return err
	}
	if err := jointObserved(rec, second, secondAt, later); err != nil {
		return err
	}
	data, err := proto.Marshal(r)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: jointDelivery, Outcome: "ok", Data: data})
	return nil
}

// jointAwaitFulfilled waits for the Director's turn that announced fulfillment to end, failing on any failed turn.
func jointAwaitFulfilled(ctx context.Context, rec journeys.Recorder) error {
	told := false
	event, err := rec.Await(ctx, func(e journeys.Event) bool {
		if e.Name == jointFulfilledNotice && e.Source == "director" {
			told = true
		}
		return e.Name == "turn" && e.Phase == "end" && (e.Outcome != "ok" || e.Role == "director" && told)
	})
	if err != nil || event.Outcome != "ok" {
		return errors.New("delivery participant failed")
	}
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
