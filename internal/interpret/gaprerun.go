package interpret

import (
	"fmt"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// gapReviewNodeKind is the node kind of a gap round's review run's work. The run is of kind review, as a review run is,
// but its prepare freezes the review at the epic's stored base through the store's FreezeGapReview, and its end lands
// through EndGapReview, so the epic's phase does not move. It names no workflow node.
const gapReviewNodeKind = "gap_review"

// gapReruns decides the review parts the conclusion run's latest gap round reruns, once that round's plan has ended.
// The parts are kinds.GapRerunParts of the round, in order, and each runs under the round's path (gapRerunRun). While
// the run of an earlier part is not ended, that run is decided and no later part starts. The first part with no run
// starts one, unless the epic is paused or parked, when none starts. It reports false when every part's run has ended,
// or when the round reruns none, so the planner's reruns and then the conclusion's kind decide.
func (p pass) gapReruns(run store.NodeRun) ([]Action, bool) {
	plans := p.gapPlanRuns(run)
	if len(plans) == 0 {
		return nil, false
	}
	gapRound := int64(len(plans))
	for _, part := range kinds.GapRerunParts(p.rows, plans[gapRound-1], gapRound) {
		want := p.gapRerunRun(run, gapRound, part)
		rerun, started := p.byPath[want.Path]
		if !started {
			if p.rows.Epic.Paused || p.rows.Epic.Parked != "" {
				return nil, true
			}
			return []Action{{Kind: ActStart, Runs: []store.NodeRun{want}}}, true
		}
		if rerun.State != store.NodeEnded {
			return p.gapRerunning(rerun, part), true
		}
	}
	return nil, false
}

// gapRerunRun returns the run a review part of gap round n starts under the conclusion run, with the id a start of a
// node run has: <conclusion>/G<n>/rerun.<reviewer> for a reviewer's part, <conclusion>/G<n>/closure for the closure and
// <conclusion>/G<n>/review for the review. A closure runs in the round after the epic's last review round, and the
// other parts in the conclusion's round.
func (p pass) gapRerunRun(conclusion store.NodeRun, gapRound int64, part kinds.GapRerun) store.NodeRun {
	var name, node, kind string
	round := conclusion.Round
	switch part.Part {
	case kinds.GapRerunReviewer:
		name, node, kind = "rerun."+part.Reviewer, kindRerun, kindRerun
	case kinds.GapRerunClosure:
		name, node, kind = "closure", closureNodeKind, closureNodeKind
		round = int64(len(p.rows.Review.Rounds)) + 1
	default:
		name, node, kind = reviewNodeKind, reviewNodeKind, reviewNodeKind
	}
	path := fmt.Sprintf("%s/G%d/%s", conclusion.Path, gapRound, name)
	return store.NodeRun{
		Path: path, ID: store.NodeRunID(p.rows.Epic.ID, path, round, "start"), Node: node, Kind: kind, Round: round,
	}
}

// gapRerunning decides the review part's run, rerun, while it has not ended, as the kind of the part decides it. A
// reviewer's part is decided as the planner's rerun of that reviewer is (rerunning). A closure part is decided by the
// closure kind, which ends with ActClosure, and a review part by the review kind, which ends with ActGapReview. Their
// starts and stops are as a run of their kind gives them (partWork).
func (p pass) gapRerunning(rerun store.NodeRun, part kinds.GapRerun) []Action {
	switch part.Part {
	case kinds.GapRerunReviewer:
		return p.rerunning(rerun, part.Reviewer)
	case kinds.GapRerunClosure:
		def := workflow.Node{ID: closureNodeKind, Kind: closureNodeKind}
		act := kinds.Closure{}.Decide(kinds.Node{Def: def, Run: rerun}, p.rows)
		if act.Kind == kinds.ActEnd {
			return []Action{{
				Kind: ActClosure, Path: rerun.Path, Attempt: rerun.Attempt, Outcome: act.Outcome, Output: act.Output,
				ReviewRound: act.Round, Closures: act.Closures,
			}}
		}
		return p.partWork(def, rerun, act)
	}
	def := workflow.Node{ID: reviewNodeKind, Kind: gapReviewNodeKind}
	act := kinds.Review{}.Decide(kinds.Node{Def: def, Run: rerun}, p.rows)
	if act.Kind == kinds.ActEnd {
		return []Action{{
			Kind: ActGapReview, Path: rerun.Path, Attempt: rerun.Attempt, Output: act.Output, Verdicts: act.Verdicts,
			Ledger: act.Ledger,
		}}
	}
	return p.partWork(def, rerun, act)
}

// partWork returns the actions of a review part's run, rerun, that act, which its kind gave while the run is not ended,
// asks for: its prepare or its start, which the executor carries out as the part's work, or the hold of a stopped step,
// which tells the owner and pauses nothing. An act of any other kind asks for nothing.
func (p pass) partWork(def workflow.Node, rerun store.NodeRun, act kinds.Action) []Action {
	switch act.Kind {
	case kinds.ActPrepare, kinds.ActStart:
		return []Action{p.work(def, rerun, act)}
	case kinds.ActStopTry:
		return []Action{{Kind: ActStopTry, Path: rerun.Path, IDs: act.IDs, Reason: act.Output}}
	default:
		return nil
	}
}
