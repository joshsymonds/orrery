package interpret

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// The stored bases a gap round's test runs at: the base its gap turn recorded, and the base the round's integrated task
// moved the epic to.
const (
	gapRerunOldBase = "base-1"
	gapRerunNewBase = "base-2"
)

// gapRerunFailure is the reason each costly end of a reviewer's tries gives in the test that repeats it.
const gapRerunFailure = "lint gate crashed"

// gapRerunClosed is the return a closure verifier keeps when it closes its finding.
const gapRerunClosed = `{"status":"done","results":[{"evidence":"checked","result":"closed"}]}`

// gapRerunWorld is the rows of an epic whose conclusion holds gap round G1, with its plan ended, and the store's writes
// for the actions the conclusion decides. Decide reads the rows, and apply writes each action to them as the store
// writes it, so a test follows the conclusion from pass to pass, with each step's agent answered by answer.
type gapRerunWorld struct {
	t    *testing.T
	rows kinds.Rows
}

// gapRerunEpic returns the world of an epic whose gap round G1 planned task 1 and moved the stored base from
// gapRerunOldBase to gapRerunNewBase. review is the review the round reruns, enabled the epic's enabled reviewers, and
// gaps the gap turns of round 1, each given with the counts the epic held then.
func gapRerunEpic(
	t *testing.T, review store.Review, enabled []kinds.Reviewer, gaps ...store.GapTurn,
) *gapRerunWorld {
	t.Helper()
	mark := store.StallMark{Tasks: 1, Runs: 4}
	for i := range gaps {
		gaps[i].Mark = mark
	}
	return &gapRerunWorld{t: t, rows: kinds.Rows{
		Epic: store.EpicRow{
			ID: decideEpic, Base: gapRerunOldBase, StoredBase: gapRerunNewBase, Phase: "reviewing",
			Tasks: []store.EpicTask{{Seq: 1, Turn: 2, Status: "done", Batch: "conclude/G1/fix/integrate"}},
		},
		Runs: []store.NodeRun{
			{Path: "fix", ID: store.NodeRunID(decideEpic, "fix", 0, "start"), Node: "fix", Kind: kindPlan,
				State: store.NodeEnded, Outcome: "complete"},
			{
				Path:    "review",
				ID:      store.NodeRunID(decideEpic, "review", 0, "start"),
				Node:    "review",
				Kind:    reviewNodeKind,
				State:   store.NodeEnded,
				Outcome: outcomePassed,
			},
			{Path: "conclude", ID: store.NodeRunID(decideEpic, "conclude", 0, "start"), Node: "conclude",
				Kind: concludeNodeKind, State: store.NodeRunning},
			{Path: "conclude/G1/fix", ID: store.NodeRunID(decideEpic, "conclude/G1/fix", 0, "start"), Node: "fix",
				Kind: kindPlan, State: store.NodeEnded, Outcome: "complete", Mark: 1},
		},
		Review: review, Reviewers: enabled, GapTurns: gaps, Mark: mark,
	}}
}

// gapRerunPath returns the path of the review part name runs under gap round G1 of the conclusion.
func gapRerunPath(name string) string {
	return "conclude/G1/" + name
}

// decide returns the actions the conclusion decides on the world's rows.
func (w *gapRerunWorld) decide() []Action {
	return Decide(gapRoundFlow(), w.rows, map[string]kinds.Kind{concludeNodeKind: kinds.Conclude{}})
}

// decideOne returns the one action the conclusion decides, and fails the test when it decides another number.
func (w *gapRerunWorld) decideOne() Action {
	w.t.Helper()
	acts := w.decide()
	if len(acts) != 1 {
		w.t.Fatalf("actions = %+v, want one", acts)
	}
	return acts[0]
}

// run returns the node run at path among the world's runs, and fails the test when there is none.
func (w *gapRerunWorld) run(path string) store.NodeRun {
	w.t.Helper()
	i := slices.IndexFunc(w.rows.Runs, func(run store.NodeRun) bool { return run.Path == path })
	if i < 0 {
		w.t.Fatalf("no node run at %s", path)
	}
	return w.rows.Runs[i]
}

// setRun changes the node run at path with change.
func (w *gapRerunWorld) setRun(path string, change func(*store.NodeRun)) {
	w.t.Helper()
	i := slices.IndexFunc(w.rows.Runs, func(run store.NodeRun) bool { return run.Path == path })
	if i < 0 {
		w.t.Fatalf("no node run at %s", path)
	}
	change(&w.rows.Runs[i])
}

// answer ends the step with id as its agent does: with the end, status, reason and result of ended.
func (w *gapRerunWorld) answer(id string, ended store.StepRow) {
	w.t.Helper()
	i := slices.IndexFunc(w.rows.Steps, func(step store.StepRow) bool { return step.ID == id })
	if i < 0 {
		w.t.Fatalf("no step %s", id)
	}
	step := &w.rows.Steps[i]
	step.End, step.Status, step.Reason, step.Result = ended.End, ended.Status, ended.Reason, ended.Result
}

// apply writes act to the world as the store writes it: a start stores its runs running, a prepare stores the revision
// its run is prepared at, a start of units stores their steps, and an end stores its run ended with the verdicts,
// ledger, round and closures it settles. A gap round's plan starts with the gap turns it gives, which record the counts
// the epic holds once the plan is stored.
func (w *gapRerunWorld) apply(act Action) {
	w.t.Helper()
	switch act.Kind {
	case ActStart:
		w.start(act.Runs)
	case ActGapRound:
		w.start(act.Runs)
		for _, turn := range act.GapTurns {
			turn.Mark = w.rows.Mark.Counts()
			w.rows.GapTurns = append(w.rows.GapTurns, turn)
		}
	case ActWork:
		w.work(act)
	case ActRerun:
		w.end(act.Path, outcomePassed)
		reviewer := act.Verdicts[0].Reviewer
		w.rows.Review.Verdicts = append(
			slices.DeleteFunc(
				w.rows.Review.Verdicts,
				func(v store.ReviewVerdict) bool { return v.Reviewer == reviewer },
			),
			act.Verdicts[0],
		)
		w.rows.Review.Ledger = append(
			slices.DeleteFunc(w.rows.Review.Ledger, func(f store.LedgerFinding) bool { return f.Reviewer == reviewer }),
			act.Ledger...)
	case ActGapReview:
		w.end(act.Path, outcomePassed)
		w.rows.Review.Verdicts = act.Verdicts
		w.rows.Review.Ledger = act.Ledger
	case ActClosure:
		w.end(act.Path, act.Outcome)
		w.rows.Review.Rounds = append(w.rows.Review.Rounds, act.ReviewRound)
		for _, closure := range act.Closures {
			i := slices.IndexFunc(
				w.rows.Review.Ledger,
				func(f store.LedgerFinding) bool { return f.ID == closure.Finding },
			)
			if i < 0 {
				w.t.Fatalf("closure of %s, which the ledger does not hold", closure.Finding)
			}
			w.rows.Review.Ledger[i].Closures = append(w.rows.Review.Ledger[i].Closures, closure)
		}
	case ActEnd:
		for _, end := range act.Ends {
			w.end(end.Path, end.Outcome)
		}
	default:
		w.t.Fatalf("apply: the test world writes no action %s", act.Kind)
	}
	w.rows.Mark.Runs = int64(len(w.rows.Runs))
}

// start stores runs running, as StartNodes does, and counts them in the epic's mark.
func (w *gapRerunWorld) start(runs []store.NodeRun) {
	for _, run := range runs {
		run.State = store.NodeRunning
		w.rows.Runs = append(w.rows.Runs, run)
	}
	w.rows.Mark.Runs = int64(len(w.rows.Runs))
}

// work writes the store's effect of the work act asks for: a prepare stores the stored base as its run's revision, and
// a gap round's review freezes the review there, as FreezeGapReview does. A start stores the steps of its units,
// running, at the revision of their run.
func (w *gapRerunWorld) work(act Action) {
	w.t.Helper()
	switch act.Work {
	case kinds.ActPrepare:
		w.setRun(act.Path, func(run *store.NodeRun) { run.Revision = w.rows.Epic.StoredBase })
		if act.NodeKind == gapReviewNodeKind && w.rows.Review.Frozen == "" {
			w.rows.Review.Frozen = w.rows.Epic.StoredBase
		}
	case kinds.ActStart:
		revision := w.run(act.Path).Revision
		for _, unit := range act.Units {
			w.rows.Steps = append(w.rows.Steps, store.StepRow{ID: unit.ID, Task: act.Path, Revision: revision})
		}
	default:
		w.t.Fatalf("work %s is not one the test world writes", act.Work)
	}
}

// end stores the run at path ended with outcome.
func (w *gapRerunWorld) end(path, outcome string) {
	w.t.Helper()
	w.setRun(path, func(run *store.NodeRun) { run.State, run.Outcome = store.NodeEnded, outcome })
}

// gapRerunWantStart fails the test unless act starts the run at path.
func gapRerunWantStart(t *testing.T, act Action, path string) {
	t.Helper()
	if act.Kind != ActStart || len(act.Runs) != 1 || act.Runs[0].Path != path {
		t.Fatalf("action = %+v, want the start of the run at %s", act, path)
	}
}

// gapRerunWantWork fails the test unless act is the work of kind work of the run at path, of node kind nodeKind.
func gapRerunWantWork(t *testing.T, act Action, work kinds.ActionKind, path, nodeKind string) {
	t.Helper()
	if act.Kind != ActWork || act.Work != work || act.Path != path || act.NodeKind != nodeKind {
		t.Fatalf("action = %+v, want work %s of %s at %s", act, work, nodeKind, path)
	}
}

// gapRerunReviewer runs the rerun of reviewer's part of gap round G1 on w: its start, its prepare, and then one start
// of a step per try, each answered as the try's end in tries says. It checks that each try's step runs at the new
// stored base, and returns the action the conclusion decides once the tries have ended.
func gapRerunReviewer(t *testing.T, w *gapRerunWorld, reviewer string, tries ...store.StepRow) Action {
	t.Helper()
	path := gapRerunPath("rerun." + reviewer)
	start := w.decideOne()
	gapRerunWantStart(t, start, path)
	w.apply(start)
	prepare := w.decideOne()
	gapRerunWantWork(t, prepare, kinds.ActPrepare, path, kindRerun)
	w.apply(prepare)
	for _, ended := range tries {
		units := w.decideOne()
		gapRerunWantWork(t, units, kinds.ActStart, path, kindRerun)
		if got := w.run(path).Revision; got != gapRerunNewBase {
			t.Fatalf("rerun run = %+v, want it prepared at the new stored base %s", w.run(path), gapRerunNewBase)
		}
		w.apply(units)
		w.answer(units.Units[0].ID, ended)
	}
	return w.decideOne()
}

// gapRerunHolds returns the end of a reviewer's step that holds.
func gapRerunHolds() store.StepRow {
	return store.StepRow{End: "done", Status: "done"}
}

// gapRerunFails returns the end of a reviewer's step that fails the way gapRerunFailure says.
func gapRerunFails() store.StepRow {
	return store.StepRow{End: "failed", Status: "failed", Reason: gapRerunFailure}
}

// TestGapRoundRerunsReviewReviewerGapClears: a gap round whose plan integrated a task moves the epic's stored base, so
// the round's reviewer gap is rerun at the new base. The reviewer's rerun runs at conclude/G1/rerun.<reviewer> and is
// prepared at the new base, its step runs there, and once it holds, the conclusion ends clean with no gap left.
func TestGapRoundRerunsReviewReviewerGapClears(t *testing.T) {
	t.Parallel()
	w := gapRerunEpic(
		t,
		store.Review{Frozen: gapRerunOldBase, Verdicts: []store.ReviewVerdict{{
			Position: 1, Reviewer: reviewers.TestParsimony, Verdict: "gap", Reason: gapRoundReason,
		}}},
		[]kinds.Reviewer{{Name: reviewers.TestParsimony}},
		store.GapTurn{
			Gap:       gapRoundGap,
			Turn:      1,
			Reason:    gapRoundFullReason,
			Base:      gapRerunOldBase,
			Signature: "verdict gap",
		},
	)
	// A paused epic starts no part of the round, and the part starts once the epic runs again.
	w.rows.Epic.Paused = true
	if acts := w.decide(); len(acts) != 0 {
		t.Fatalf("actions = %+v, want none while the epic is paused", acts)
	}
	w.rows.Epic.Paused = false
	end := gapRerunReviewer(t, w, reviewers.TestParsimony, gapRerunHolds())
	if end.Kind != ActRerun || end.Path != gapRerunPath("rerun."+reviewers.TestParsimony) ||
		len(end.Verdicts) != 1 || end.Verdicts[0].Verdict != "holds" {
		t.Fatalf("reviewer's end = %+v, want the rerun ending with its holding verdict", end)
	}
	w.apply(end)
	if conclude := w.decideOne(); conclude.Kind != ActConclude || conclude.Phase != "clean" {
		t.Fatalf("conclusion = %+v, want the epic ended clean", conclude)
	}
}

// TestGapRoundRerunsReviewVerifyGapReruns: a verify: gap, an undetermined verifier of a finding, reruns the reviewer
// that raised the finding at the new base, and the rerun's holding verdict, which replaces the finding, ends the gap.
func TestGapRoundRerunsReviewVerifyGapReruns(t *testing.T) {
	t.Parallel()
	w := gapRerunEpic(t,
		store.Review{
			Frozen: gapRerunOldBase,
			Verdicts: []store.ReviewVerdict{
				{Position: 1, Reviewer: "security", Verdict: "fails"},
				{Position: 2, Reviewer: "tests", Verdict: "holds"},
			},
			Ledger: []store.LedgerFinding{{
				ID: "security-1", Position: 1, Reviewer: "security", Finding: "f1", Result: "undetermined",
				Reason: "the verifier crashed",
			}},
		},
		[]kinds.Reviewer{{Name: "security", Verify: true}, {Name: "tests"}},
		store.GapTurn{
			Gap: "verify:security-1", Turn: 1, Reason: "security-1: verifier undetermined: the verifier crashed",
			Base: gapRerunOldBase, Signature: "verify security-1 undetermined",
		},
	)
	end := gapRerunReviewer(t, w, "security", gapRerunHolds())
	if end.Kind != ActRerun || end.Verdicts[0].Reviewer != "security" || len(end.Ledger) != 0 {
		t.Fatalf("security's end = %+v, want its rerun ending with no finding", end)
	}
	w.apply(end)
	if conclude := w.decideOne(); conclude.Kind != ActConclude || conclude.Phase != "clean" {
		t.Fatalf("conclusion = %+v, want the epic ended clean", conclude)
	}
}

// TestGapRoundRerunsReviewClosureGapReruns: a closure: gap, a finding whose latest closure is undetermined, and an
// open: gap, a finding still open after its rounds, each run a closure at the next closure round at the new base. The
// closure closes the finding, and the conclusion ends clean.
func TestGapRoundRerunsReviewClosureGapReruns(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, gap, reason, signature string
		closure                      store.Closure
	}{
		{
			name: "closure gap", gap: "closure:security-1:1",
			reason:    "security-1: closure undetermined in round 1: the closure verifier crashed",
			signature: "closure security-1 undetermined",
			closure: store.Closure{
				Finding: "security-1", Round: 1, Result: "undetermined", Reason: "the closure verifier crashed",
			},
		},
		{
			name: "open gap", gap: "open:security-1", reason: "security-1: open after 1 rounds",
			signature: "open security-1",
			closure:   store.Closure{Finding: "security-1", Round: 1, Result: "open", Reason: "still there"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := gapRerunEpic(t,
				store.Review{
					Frozen: gapRerunOldBase,
					Verdicts: []store.ReviewVerdict{
						{Position: 1, Reviewer: "security", Verdict: "fails"},
						{Position: 2, Reviewer: "tests", Verdict: "holds"},
					},
					Ledger: []store.LedgerFinding{{
						ID: "security-1", Position: 1, Reviewer: "security", Finding: "f1", Result: "confirmed",
						Step: "verify-step", Closures: []store.Closure{tc.closure},
					}},
					Rounds: []store.ReviewRound{{Round: 1, Revision: gapRerunOldBase, Outcome: "failed"}},
				},
				[]kinds.Reviewer{{Name: "security", Verify: true}, {Name: "tests"}},
				store.GapTurn{Gap: tc.gap, Turn: 1, Reason: tc.reason, Base: gapRerunOldBase, Signature: tc.signature},
			)
			path := gapRerunPath("closure")
			start := w.decideOne()
			gapRerunWantStart(t, start, path)
			if round := start.Runs[0].Round; round != 2 {
				t.Fatalf("closure run round = %d, want the next closure round 2", round)
			}
			w.apply(start)
			prepare := w.decideOne()
			gapRerunWantWork(t, prepare, kinds.ActPrepare, path, closureNodeKind)
			w.apply(prepare)
			units := w.decideOne()
			gapRerunWantWork(t, units, kinds.ActStart, path, closureNodeKind)
			if units.Units[0].Finding.ID != "security-1" || w.run(path).Revision != gapRerunNewBase {
				t.Fatalf(
					"closure units = %+v at %s, want security-1's closure at the new base",
					units,
					w.run(path).Revision,
				)
			}
			w.apply(units)
			w.answer(units.Units[0].ID, store.StepRow{End: "done", Status: "done", Result: gapRerunClosed})
			end := w.decideOne()
			if end.Kind != ActClosure || end.Outcome != outcomePassed || end.ReviewRound.Round != 2 ||
				end.ReviewRound.Revision != gapRerunNewBase {
				t.Fatalf("closure end = %+v, want the passed closure of round 2 at the new base", end)
			}
			w.apply(end)
			if conclude := w.decideOne(); conclude.Kind != ActConclude || conclude.Phase != "clean" {
				t.Fatalf("conclusion = %+v, want the epic ended clean", conclude)
			}
		})
	}
}

// TestGapRoundRerunsReviewNoReviewGapClears: a review: gap, the review that never froze, runs a review at the new base.
// The review freezes there and ends through the store without moving the epic's phase, and once its verdict holds the
// gap is gone and the conclusion ends clean.
func TestGapRoundRerunsReviewNoReviewGapClears(t *testing.T) {
	t.Parallel()
	w := gapRerunEpic(t, store.Review{},
		[]kinds.Reviewer{{Name: reviewers.TestParsimony}},
		store.GapTurn{Gap: "review", Turn: 1, Reason: "no review ran", Base: gapRerunOldBase, Signature: "no review"},
	)
	path := gapRerunPath("review")
	start := w.decideOne()
	gapRerunWantStart(t, start, path)
	if start.Runs[0].Kind != reviewNodeKind {
		t.Fatalf("review run = %+v, want a run of kind review", start.Runs[0])
	}
	w.apply(start)
	prepare := w.decideOne()
	gapRerunWantWork(t, prepare, kinds.ActPrepare, path, gapReviewNodeKind)
	w.apply(prepare)
	if w.rows.Review.Frozen != gapRerunNewBase {
		t.Fatalf("frozen review = %q, want it frozen at the new stored base %s", w.rows.Review.Frozen, gapRerunNewBase)
	}
	units := w.decideOne()
	gapRerunWantWork(t, units, kinds.ActStart, path, gapReviewNodeKind)
	w.apply(units)
	w.answer(units.Units[0].ID, gapRerunHolds())
	end := w.decideOne()
	if end.Kind != ActGapReview || end.Path != path || len(end.Verdicts) != 1 || end.Verdicts[0].Verdict != "holds" {
		t.Fatalf("review end = %+v, want the review's holding verdict through the gap review end", end)
	}
	w.apply(end)
	if conclude := w.decideOne(); conclude.Kind != ActConclude || conclude.Phase != "clean" {
		t.Fatalf("conclusion = %+v, want the epic ended clean", conclude)
	}
	gapRerunReviewStore(t)
}

// gapRerunReviewStore checks the store's writes of a gap round's review run on a store of its own: its prepare freezes
// the review at the epic's stored base, its end stores the verdict the review settled, and the epic's phase stays as it
// was.
func gapRerunReviewStore(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	s := openRunStore(t)
	createRunEpic(t, s, store.EpicWorkflow{})
	path := gapRerunPath("review")
	if err := s.StartNodes(ctx, runEpic, []store.NodeRun{{
		Path: path, ID: store.NodeRunID(runEpic, path, 0, "start"), Node: reviewNodeKind, Kind: reviewNodeKind,
	}}, nil, runClock()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	runner := newRunner(s, &fakePlanner{}, &fakeBuilder{})
	epic := epicOf(t, s)
	prepare := Action{Kind: ActWork, Work: kinds.ActPrepare, NodeKind: gapReviewNodeKind, Path: path}
	if err := runner.carry(ctx, epic, prepare); err != nil {
		t.Fatalf("carry the prepare: %v", err)
	}
	if review, err := s.EpicReview(ctx, runEpic); err != nil || review.Frozen != epic.StoredBase {
		t.Fatalf("review = %+v, %v, want it frozen at the stored base %s", review, err, epic.StoredBase)
	}
	if got := runAt(t, s, path).Revision; got != epic.StoredBase {
		t.Fatalf("review run revision = %q, want the stored base %s", got, epic.StoredBase)
	}

	holds := []store.ReviewVerdict{{Position: 1, Reviewer: reviewers.TestParsimony, Verdict: "holds"}}
	end := Action{Kind: ActGapReview, Path: path, Output: "holds", Verdicts: holds}
	if err := runner.carry(ctx, epic, end); err != nil {
		t.Fatalf("carry the end: %v", err)
	}
	if run := runAt(t, s, path); run.State != store.NodeEnded || run.Outcome != outcomePassed {
		t.Fatalf("review run = %+v, want it ended passed", run)
	}
	review, err := s.EpicReview(ctx, runEpic)
	if err != nil || !slices.Equal(review.Verdicts, holds) {
		t.Fatalf("verdicts = %+v, %v, want the review's holding verdict", review.Verdicts, err)
	}
	if phase := epicOf(t, s).Phase; phase != runPhase {
		t.Errorf("epic phase = %q, want it unchanged at %q", phase, runPhase)
	}
}

// TestGapRoundRerunsReviewSameBaseNoProgress: a reviewer's rerun at the new base gives the same gap again. The gap
// stays, its next round is given at the base the rerun ran at, and the round after that, once the epic is kicked,
// carries the no-progress line: the round before it gave the gap a turn at that same base with the same signature, and
// did nothing.
func TestGapRoundRerunsReviewSameBaseNoProgress(t *testing.T) {
	t.Parallel()
	w := gapRerunEpic(
		t,
		store.Review{Frozen: gapRerunOldBase, Verdicts: []store.ReviewVerdict{{
			Position: 1, Reviewer: reviewers.TestParsimony, Verdict: "gap", Reason: gapRoundReason,
		}}},
		[]kinds.Reviewer{{Name: reviewers.TestParsimony}},
		store.GapTurn{
			Gap:       gapRoundGap,
			Turn:      1,
			Reason:    gapRoundFullReason,
			Base:      gapRerunOldBase,
			Signature: "verdict gap",
		},
	)
	// Both tries fail the same way, so the rerun gives the gap again.
	end := gapRerunReviewer(t, w, reviewers.TestParsimony, gapRerunFails(), gapRerunFails())
	if end.Kind != ActRerun || end.Verdicts[0].Verdict != "gap" {
		t.Fatalf("rerun end = %+v, want the rerun ending with the same gap", end)
	}
	w.apply(end)

	second := w.decideOne()
	if second.Kind != ActGapRound || second.Runs[0].Path != "conclude/G2/fix" || len(second.GapTurns) != 1 ||
		second.GapTurns[0].Base != gapRerunNewBase || second.GapTurns[0].Turn != 2 {
		t.Fatalf("second round = %+v, want gap round G2 at the new base", second)
	}
	w.apply(second)
	w.apply(Action{Kind: ActEnd, Ends: []store.NodeEnd{{Path: "conclude/G2/fix", Outcome: "complete"}}})
	if acts := w.decide(); len(acts) != 0 {
		t.Fatalf("actions = %+v, want the epic to rest while G2 moved nothing", acts)
	}

	w.rows.Epic.Decisions = append(w.rows.Epic.Decisions, store.EpicDecision{ID: "kick:owner", Text: "a word"})
	third := w.decideOne()
	if third.Kind != ActGapRound || third.Runs[0].Path != "conclude/G3/fix" || len(third.Triggers) != 1 {
		t.Fatalf("third round = %+v, want gap round G3", third)
	}
	const line = "no progress: gap round G2 gave this gap a turn at this same stored base " + gapRerunNewBase
	if cause := third.Triggers[0].Cause; !strings.Contains(cause, line) {
		t.Errorf("third round's cause = %q, want it to carry %q", cause, line)
	}
}

// TestGapRoundRerunsReviewNoTaskRerunsNothing: a gap round whose plan planned no task starts no rerun run, even though
// the stored base moved, and a round at the stored base it was given at starts none either, though its plan planned a
// task.
func TestGapRoundRerunsReviewNoTaskRerunsNothing(t *testing.T) {
	t.Parallel()
	reviewerRerun := gapRerunPath("rerun." + reviewers.TestParsimony)
	gap := store.GapTurn{
		Gap:       gapRoundGap,
		Turn:      1,
		Reason:    gapRoundFullReason,
		Base:      gapRerunOldBase,
		Signature: "verdict gap",
	}
	review := store.Review{Frozen: gapRerunOldBase, Verdicts: []store.ReviewVerdict{{
		Position: 1, Reviewer: reviewers.TestParsimony, Verdict: "gap", Reason: gapRoundReason,
	}}}
	cases := []struct {
		name  string
		reach func(w *gapRerunWorld)
	}{
		{"the base moved and no task was planned", func(w *gapRerunWorld) { w.rows.Epic.Tasks = nil }},
		{"a task was planned and the base did not move", func(w *gapRerunWorld) {
			w.rows.Epic.StoredBase = gapRerunOldBase
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := gapRerunEpic(t, review, []kinds.Reviewer{{Name: reviewers.TestParsimony}}, gap)
			tc.reach(w)
			if acts := w.decide(); len(acts) != 0 {
				t.Fatalf("actions = %+v, want none: the round reruns nothing", acts)
			}
		})
	}
	// The same epic with a task planned and the base moved starts the reviewer's rerun, so the cases above rerun nothing
	// for the one condition each changes.
	w := gapRerunEpic(t, review, []kinds.Reviewer{{Name: reviewers.TestParsimony}}, gap)
	gapRerunWantStart(t, w.decideOne(), reviewerRerun)
}
