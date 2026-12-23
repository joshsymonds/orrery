package store_test

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// The answers a release reviewer's step gives in the late-answer tests.
const (
	lateApproval = `{"status":"done"}`
	lateRefusal  = `{"status":"done","findings":[{"id":"f-1","claim":"the correction prints to standard error"}]}`
)

// lateRelease drives the release of releaseEpic through the release kind's decisions on what the store holds, with one
// release reviewer before its one release step.
type lateRelease struct {
	t *testing.T
	s *store.Store
}

func newLateRelease(t *testing.T) lateRelease {
	t.Helper()
	row := releaseEpicIn(releaseEpic, releaseRepo, store.PhaseClean)
	row.Reviewers = []reviewers.Reviewer{{
		Name: "release", Enabled: true, Stage: []string{reviewers.StageRelease}, Must: []string{"Reads the candidate"},
		Prompt: "Review the candidate", Model: "synthetic-model", Limit: 60,
	}}
	row.ReleaseSteps = []store.EpicReleaseStep{{Step: "publish it", Target: "origin", Undo: "none"}}
	s, _ := openReleaseStore(t, row)
	l := lateRelease{t: t, s: s}
	l.ok(s.StartNodes(t.Context(), releaseEpic, []store.NodeRun{{
		Path: "release", ID: "id-release", Node: "release", Kind: "release", Attempt: 1,
	}}, nil, releaseRunAt()))
	l.ok(s.StartRelease(t.Context(), releaseEpic, releaseRunAt()))
	return l
}

func (l lateRelease) ok(err error) {
	l.t.Helper()
	if err != nil {
		l.t.Fatal(err)
	}
}

func (l lateRelease) flow() store.EpicFlow {
	l.t.Helper()
	flow, err := l.s.EpicFlow(l.t.Context(), releaseEpic)
	l.ok(err)
	return flow
}

// decide returns what the release kind decides from the stored rows alone, as a controller that just started does, and
// fails unless that is want.
func (l lateRelease) decide(want kinds.ActionKind) kinds.Action {
	l.t.Helper()
	flow := l.flow()
	act := kinds.Release{}.Decide(kinds.Node{Run: releaseNodeRun(l.t, l.s)}, kinds.Rows{
		Epic: flow.Epic, Runs: flow.Runs, Steps: flow.Steps, Releases: flow.Releases, Review: flow.Review,
	})
	if act.Kind != want {
		l.t.Fatalf("release decision = %+v, want %s", act, want)
	}
	return act
}

// candidate records head, made from tip, as the candidate of the release's running attempt.
func (l lateRelease) candidate(tip, head string) {
	l.t.Helper()
	l.ok(l.s.RecordCandidate(l.t.Context(), releaseEpic, store.ReleaseRun{
		Attempt: releaseNodeRun(l.t, l.s).Attempt, Start: tip, Head: head, Passed: true, At: releaseRunAt(),
	}))
}

// startReview starts the review the release asks for, which must read head, and returns its step's id.
func (l lateRelease) startReview(head string) string {
	l.t.Helper()
	act := l.decide(kinds.ActStep)
	if act.Items[0] != store.ReleasePartReview || act.Items[1] != head {
		l.t.Fatalf("release starts %v, want a review of %s", act.Items, head)
	}
	l.ok(l.s.ApplyEngine(l.t.Context(), []store.EngineOp{store.StepAdd{
		ID: act.IDs[0], Agent: "reviewer-release", Prompt: "review " + head, Epic: releaseEpic, Task: "release",
		Revision: head, ReadOnly: true,
	}}, releaseRunAt()))
	return act.IDs[0]
}

// answer ends the review step id with end and, unless it is empty, result.
func (l lateRelease) answer(id, end, result string) {
	l.t.Helper()
	var ops []store.EngineOp
	if result != "" {
		ops = append(ops, store.StepReturn{ID: id, Result: result})
	}
	ops = append(ops, store.StepEnd{ID: id, End: end})
	l.ok(l.s.ApplyEngine(l.t.Context(), ops, releaseRunAt()))
}

// record stores the review act asks to record for the attempt it was decided at, and returns the run it stored.
func (l lateRelease) record(act kinds.Action, attempt int64, end, reason string) store.ReleaseRun {
	l.t.Helper()
	position, err := strconv.ParseInt(act.Items[3], 10, 64)
	l.ok(err)
	run := store.ReleaseRun{
		Part: store.ReleasePartReview, Position: position, Attempt: attempt, Head: act.Items[1], Step: act.Items[2],
		End: end, Passed: end == "done", Reason: reason, At: releaseRunAt(),
	}
	l.ok(l.s.RecordRelease(l.t.Context(), releaseEpic, run))
	return run
}

// requireStillReviewing delivers late, and fails unless the release then holds the runs and phase it held before, still
// waits on the review of head in step id, and has no approval of head.
func (l lateRelease) requireStillReviewing(head, id string, late func()) {
	l.t.Helper()
	before := l.flow()
	late()
	after := l.flow()
	if !reflect.DeepEqual(after.Releases, before.Releases) || after.Epic.Phase != before.Epic.Phase {
		l.t.Errorf("after the late answer: phase %s, release runs %+v; want phase %s, %+v",
			after.Epic.Phase, after.Releases, before.Epic.Phase, before.Releases)
	}
	l.decide(kinds.ActNone)
	if kinds.ReleaseReviewsHeld(releaseNodeRun(l.t, l.s), after.Epic, after.Releases, head) {
		l.t.Errorf("%s is approved while its review %s still runs", head, id)
	}
}

// approve ends the review id of head done, and fails unless that approval, and only then, starts the release step.
func (l lateRelease) approve(head, id string) {
	l.t.Helper()
	l.answer(id, "done", lateApproval)
	act := l.decide(kinds.ActRecord)
	if act.IDs[0] != id || act.Items[1] != head {
		l.t.Fatalf("release records %+v, want review %s of %s", act, id, head)
	}
	l.record(act, releaseNodeRun(l.t, l.s).Attempt, "done", "")
	if step := l.decide(kinds.ActStep); !slices.Equal(step.Items, []string{"release 1", head}) {
		l.t.Errorf("release starts %v, want its first step from %s", step.Items, head)
	}
}

// TestLateReleaseReviewCannotCloseANewFinding: a restart loses the review of c1, the resumed review of c1 refuses it,
// and the correction c2 is under review when the first review's approval arrives and is recorded. It changes no release
// run: the interruption and the finding stay on record, c2 is not approved, and only c2's own review releases it. The
// late answer comes both before c2 exists and while c2 is reviewed.
func TestLateReleaseReviewCannotCloseANewFinding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	l := newLateRelease(t)
	l.candidate("t1", "c1")
	lost := l.startReview("c1")
	l.answer(lost, "engine_restarted", "")
	stale := l.decide(kinds.ActRecord)
	interrupted := l.record(stale, 1, "engine_restarted", "the engine restarted")
	stop := l.decide(kinds.ActStop)
	l.ok(l.s.StopRelease(ctx, releaseEpic, "release", 1, stop.Output, releaseRunAt()))
	l.ok(l.s.ReleaseEpic(ctx, releaseEpic, store.Maker{}, releaseRunAt()))

	refusing := l.startReview("c1")
	late := func() {
		l.answer(lost, "done", lateApproval)
		l.record(stale, 1, "done", "")
	}
	l.requireStillReviewing("c1", refusing, late)

	l.answer(refusing, "gate_failed", lateRefusal)
	refused := l.record(l.decide(kinds.ActRecord), 2, "gate_failed", "the correction prints to standard error")
	late()
	replan := l.decide(kinds.ActReplan)
	l.ok(l.s.ReplanReview(ctx, releaseEpic, "release",
		store.ReleaseRun{Attempt: 2, Head: replan.Items[1], Reason: replan.Reason},
		store.NodeRun{Path: kinds.ReplanPrefix("release", 2) + "plan", ID: "id-plan", Node: "plan", Kind: "plan"},
		store.NodeTrigger{ID: "replan:late", Cause: replan.Output}, replan.Output, releaseRunAt()))
	late()
	l.decide(kinds.ActNone)
	l.ok(l.s.EndNodes(ctx, releaseEpic, []store.NodeEnd{{
		Path: kinds.ReplanPrefix("release", 2) + "plan", Outcome: "complete",
	}}, releaseRunAt()))
	l.decide(kinds.ActResume)
	l.ok(l.s.ResumeReplannedRelease(ctx, releaseEpic, "release", 2, releaseRunAt()))
	l.ok(l.s.StartRelease(ctx, releaseEpic, releaseRunAt()))

	l.candidate("t2", "c2")
	current := l.startReview("c2")
	if lost == refusing || refusing == current || lost == current {
		t.Fatalf("review steps %s, %s and %s share an identity", lost, refusing, current)
	}
	l.requireStillReviewing("c2", current, late)

	flow := l.flow()
	for _, want := range []store.ReleaseRun{interrupted, refused} {
		if !slices.ContainsFunc(flow.Releases, func(run store.ReleaseRun) bool {
			return run.End == want.End && sameReleaseRun(run, want)
		}) {
			t.Errorf("release runs = %+v, want them to keep %+v", flow.Releases, want)
		}
	}
	i := slices.IndexFunc(flow.Steps, func(step store.StepRow) bool { return step.ID == refusing })
	if i < 0 || !slices.Equal(kinds.ReleaseRefusalClaims(flow.Steps[i]),
		[]string{"the correction prints to standard error"}) {
		t.Errorf("steps = %+v, want %s to keep its finding", flow.Steps, refusing)
	}
	l.approve("c2", current)
}

// TestLateReleaseReviewCannotApproveAPreparedAgainCandidate: origin's main moves while c1 is reviewed, so the same
// attempt prepares c2. The approval of c1 that arrives and is recorded while c2 is reviewed does not approve c2.
func TestLateReleaseReviewCannotApproveAPreparedAgainCandidate(t *testing.T) {
	t.Parallel()
	l := newLateRelease(t)
	l.candidate("t1", "c1")
	replaced := l.startReview("c1")
	l.ok(l.s.MarkCandidateStale(
		t.Context(), releaseEpic, "release", 1, "c1", "origin's main is not in candidate c1", releaseRunAt(),
	))
	l.candidate("t1", "c2")
	current := l.startReview("c2")
	if replaced == current {
		t.Fatalf("the reviews of c1 and c2 share step %s", current)
	}
	l.requireStillReviewing("c2", current, func() { l.answer(replaced, "done", lateApproval) })

	// The record of c1's review is stored as c1's, beside c2's own review and not in its place.
	l.record(kinds.Action{Items: []string{store.ReleasePartReview, "c1", "release", "1"}}, 1, "done", "")
	l.requireStillReviewing("c2", current, func() {})
	l.approve("c2", current)
}
