package kinds

import (
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// GapRerun is one review part a gap round reruns: Part is one of GapRerunReview, GapRerunReviewer and GapRerunClosure,
// and Reviewer names the reviewer whose step reruns, for a reviewer part alone.
type GapRerun struct{ Part, Reviewer string }

// The review parts a gap round reruns: the review itself, one reviewer's step, and the closure of the findings.
const (
	GapRerunReview   = "review"
	GapRerunReviewer = "reviewer"
	GapRerunClosure  = "closure"
)

// GapRerunParts returns the review parts that gap round round, whose planner run is plan, reruns, in the order of the
// round's gap turns and with no part twice. Each gap of the round maps to a part by its key (GapList): `review` to the
// review, `reviewer:<name>` to that reviewer's step, `verify:<finding>` to the step of the reviewer that raised the
// finding in the ledger, which gives nothing when the ledger holds no such finding, `closure:<finding>:<round>` and
// `open:<finding>` to the closure, and `task:T<seq>` to nothing, since a task's gap is the planner's to build again. It
// returns nil when no task of the epic is a task of plan (PlanTask), or when the epic's stored base is the base the
// round's gap turns recorded: a round that planned nothing or moved nothing reruns nothing.
func GapRerunParts(rows Rows, plan store.NodeRun, round int64) []GapRerun {
	var turns []store.GapTurn
	for _, turn := range rows.GapTurns {
		if turn.Turn == round {
			turns = append(turns, turn)
		}
	}
	moved := slices.ContainsFunc(turns, func(turn store.GapTurn) bool { return turn.Base != rows.Epic.StoredBase })
	planned := slices.ContainsFunc(rows.Epic.Tasks, func(task store.ChangeTask) bool {
		return PlanTask(task, plan, rows.Runs)
	})
	if !moved || !planned {
		return nil
	}
	var parts []GapRerun
	seen := make(map[GapRerun]bool)
	for _, turn := range turns {
		part, reruns := gapRerunPart(turn.Gap, rows.Review.Ledger)
		if !reruns || seen[part] {
			continue
		}
		seen[part] = true
		parts = append(parts, part)
	}
	return parts
}

// gapRerunPart returns the review part a gap with key reruns, and whether it reruns one at all (GapRerunParts).
// verify:<finding> names the reviewer of that finding in ledger, and reruns nothing when ledger holds no such finding.
func gapRerunPart(key string, ledger []store.LedgerFinding) (GapRerun, bool) {
	kind, rest, _ := strings.Cut(key, ":")
	switch kind {
	case GapRerunReview: // the key of the review gap is the part's name too
		return GapRerun{Part: GapRerunReview}, true
	case "reviewer":
		return GapRerun{Part: GapRerunReviewer, Reviewer: rest}, true
	case "verify":
		i := slices.IndexFunc(ledger, func(finding store.LedgerFinding) bool { return finding.ID == rest })
		if i < 0 {
			return GapRerun{}, false
		}
		return GapRerun{Part: GapRerunReviewer, Reviewer: ledger[i].Reviewer}, true
	case "closure", "open":
		return GapRerun{Part: GapRerunClosure}, true
	}
	return GapRerun{}, false
}
