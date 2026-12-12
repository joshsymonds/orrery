package kinds

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

// ActGapRound is the action a conclusion gives while a gap is due a planner turn: a gap round, which gives each gap of
// Action.Gaps a planner turn.
const ActGapRound ActionKind = "gap_round"

// Conclude is the conclude kind. Its run ends the epic once no gap is live: passed, with the phase clean when the
// review and the epic's tasks leave no gap, and ended_with_gaps otherwise, with an output that names each gap and a
// question the owner answers. A gap is one the review left (GapList), or a task that ended as a gap. While a due gap is
// live, the run gives a gap round, which gives each due gap a planner turn. A gap stays live until the planner declares it
// unresolvable, however many gap rounds it was given.
type Conclude struct{}

// Decide ends the epic passed, or asks for a gap round. With no gap in GapList of the review and the epic's tasks, its
// phase is clean, with the stored base, and its output names the cost rulings still open (costRulingLines). Otherwise a
// gap is live unless the latest succeeded turn declared it. A live gap is due a planner turn when it has had none, or
// when the epic has moved since its last turn, or a kick came since then (gapDue). While a due gap is live the run
// gives a gap round of the due gaps, in GapList order, and a paused or parked epic gives none. A live gap that is not
// due rests the epic in review, and the run gives none: the stall check judges the epic. Once no gap is live, its phase
// is ended_with_gaps, and its output and question are GapEnding's. Either output then names each finding an owner's
// answer closed (Decided).
func (Conclude) Decide(_ Node, rows Rows) Action {
	gaps, decided := GapList(rows.Review, rows.Epic.Tasks), Decided(rows.Review)
	if len(gaps) == 0 {
		lines := append([]string{fmt.Sprintf("epic %s ended clean at %s", rows.Epic.ID, rows.Epic.StoredBase)},
			decidedLines(decided)...)
		lines = append(lines, costRulingLines(rows.Review)...)
		return Action{Kind: ActEnd, Outcome: outcomePassed, Phase: phaseClean, Output: strings.Join(lines, "\n")}
	}
	live := liveGaps(gaps, rows)
	if len(live) == 0 {
		body, question := GapEnding(rows)
		return Action{Kind: ActEnd, Outcome: outcomePassed, Phase: phaseEndedWithGaps, Output: body, Question: question}
	}
	due := dueGaps(live, rows)
	if len(due) == 0 || rows.Epic.Paused || rows.Epic.Parked != "" {
		return Action{Kind: ActNone}
	}
	return Action{Kind: ActGapRound, Gaps: due}
}

// liveGaps returns the gaps of gaps that rows leave live, in order: each gap that the latest succeeded turn did not
// declare. A gap the review shows resolved is not in gaps, so it is not live.
func liveGaps(gaps []Gap, rows Rows) []Gap {
	var live []Gap
	for _, gap := range gaps {
		if _, declared := declaredBy(gap.Key, rows.Unresolvable); !declared {
			live = append(live, gap)
		}
	}
	return live
}

// dueGaps returns the gaps of live that are due a planner turn, in order (gapDue).
func dueGaps(live []Gap, rows Rows) []Gap {
	var due []Gap
	for _, gap := range live {
		if gapDue(gap.Key, rows) {
			due = append(due, gap)
		}
	}
	return due
}

// gapDue reports whether the gap with key is due a planner turn: it has had none, or the epic's StallMark has moved since
// its last turn, or a kick came since that turn. The mark a gap turn holds is the counts of tasks, node runs and actions
// (StallMark.Counts), so only those are compared. A retry moves the mark, since it appends an action the mark counts, so
// only a kick, which moves no count, is read from the epic's decisions.
func gapDue(key string, rows Rows) bool {
	last, given := lastGapTurn(key, rows.GapTurns)
	if !given {
		return true
	}
	return rows.Mark.Counts() != last.Mark || kickedSince(rows.Epic.Decisions, last.Created)
}

// lastGapTurn returns the turn of key with the highest Turn among turns, and whether key has one.
func lastGapTurn(key string, turns []store.GapTurn) (store.GapTurn, bool) {
	var last store.GapTurn
	found := false
	for _, turn := range turns {
		if turn.Gap == key && (!found || turn.Turn > last.Turn) {
			last, found = turn, true
		}
	}
	return last, found
}

// kickedSince reports whether one of decisions is a kick recorded at or after at.
func kickedSince(decisions []store.EpicDecision, at time.Time) bool {
	return slices.ContainsFunc(decisions, func(decision store.EpicDecision) bool {
		return decision.IsKick() && !decision.Time.Before(at)
	})
}

// declaredBy returns the declaration among declarations that names the gap with key, and whether there is one.
func declaredBy(key string, declarations []store.GapDeclaration) (store.GapDeclaration, bool) {
	for _, declaration := range declarations {
		if declaration.Gap == key {
			return declaration, true
		}
	}
	return store.GapDeclaration{}, false
}

// GapEnding returns the body and the gaps question of an ending with gaps. The body is EndingBody of ended_with_gaps
// over the reason of each gap of GapList and the decided findings. The question has one entry per gap, in GapList
// order: the gap's reason, then ` (` and its parts joined with `; ` and `)` when it has parts. The parts are
// `planner: <reason>` when the latest turn declared the gap, then `gap round G<n>: <reason>` for each gap round that
// gave the gap a turn. The question recommends release when every gap is declared with release, and otherwise correct for the
// gaps not declared with release.
func GapEnding(rows Rows) (string, store.GapsQuestion) {
	gaps := GapList(rows.Review, rows.Epic.Tasks)
	question := store.GapsQuestion{
		Recommended: store.ChoiceRelease, Why: "the planner recommends release for every gap",
	}
	var correct []string
	for _, gap := range gaps {
		question.Gaps = append(question.Gaps, gapEntry(gap, rows))
		declaration, declared := declaredBy(gap.Key, rows.Unresolvable)
		if !declared || declaration.Recommended != store.ChoiceRelease {
			correct = append(correct, gap.Key)
		}
	}
	if len(correct) > 0 {
		question.Recommended = store.ChoiceCorrect
		question.Why = "correct for: " + strings.Join(correct, ", ")
	}
	return EndingBody(phaseEndedWithGaps, gapReasons(gaps), Decided(rows.Review)), question
}

// gapEntry returns the entry of gap in a gaps question: its reason, then its parts in brackets when it has any.
func gapEntry(gap Gap, rows Rows) string {
	var parts []string
	if declaration, declared := declaredBy(gap.Key, rows.Unresolvable); declared {
		parts = append(parts, "planner: "+declaration.Reason)
	}
	for _, turn := range rows.GapTurns {
		if turn.Gap == gap.Key {
			parts = append(parts, fmt.Sprintf("gap round G%d: %s", turn.Turn, turn.Reason))
		}
	}
	if len(parts) == 0 {
		return gap.Reason
	}
	return fmt.Sprintf("%s (%s)", gap.Reason, strings.Join(parts, "; "))
}

// Decided returns the findings of review that an owner's answer closed, in ledger order, each as `<id> in round <n>`
// with the round whose closure it closed. Such a finding is no gap: the owner settled it with no code change.
func Decided(review store.Review) []string {
	var decided []string
	for _, finding := range review.Ledger {
		for _, closure := range finding.Closures {
			if closedByDecision(closure) {
				decided = append(decided, fmt.Sprintf("%s in round %d", finding.ID, closure.Round))
			}
		}
	}
	return decided
}

// decidedLines returns the lines that name the decided findings: a `Closed by decision:` line, then one `- finding`
// line each, or none when there are none.
func decidedLines(decided []string) []string {
	if len(decided) == 0 {
		return nil
	}
	lines := make([]string, 0, len(decided)+1)
	lines = append(lines, "Closed by decision:")
	for _, finding := range decided {
		lines = append(lines, "- "+finding)
	}
	return lines
}

// Gaps returns the reasons of the gaps of review that GapList lists before the task gaps, in GapList's order: that no
// review ran, each reviewer's gap verdict, and then each ledger finding's undetermined verifier and, when no closure
// closed it, its latest closure's round when that closure is undetermined, or else the rounds it stayed open.
func Gaps(review store.Review) []string {
	return gapReasons(reviewGaps(review))
}

// TaskGaps returns the reasons of the task gaps GapList lists, in seq order: each task whose status is taskGap, with
// the Requirements it holds and its failure. It returns nil when no task is a gap.
func TaskGaps(tasks []store.ChangeTask) []string {
	return gapReasons(taskGaps(tasks))
}

// costRulingOffer ends the ledger line of each open cost ruling: the planner plans a task that cuts the added time, or
// none, and the epic releases with the ruling recorded.
const costRulingOffer = "; a cost ruling: plan a task that cuts the added time, or plan none and the epic releases " +
	"with this ruling recorded"

// costRulingLines returns the lines that record the cost rulings the epic releases open with: a `Cost rulings released
// open:` line, then one `- <id>: <claim>` line per cost ruling still open in review, or none when there is none.
func costRulingLines(review store.Review) []string {
	var lines []string
	for _, finding := range OpenFindings(review, int64(len(review.Rounds))+1) {
		if finding.Reviewer == runcost.ReviewerName {
			lines = append(lines, fmt.Sprintf("- %s: %s", finding.ID, finding.Claim))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return append([]string{"Cost rulings released open:"}, lines...)
}

// RoundHasWork reports whether a correction round of review has work for its plan to correct: an open finding that
// OpenFindings gives for round, or a gap that ledgerGaps lists. A round with no work starts no plan, so its loop ends
// (interpret.pass.loop).
func RoundHasWork(review store.Review, round int64) bool {
	return len(OpenFindings(review, round)) > 0 || len(ledgerGaps(review)) > 0
}

// ledgerGaps returns the gaps of GapList that a correction round's ledger lists: each gap whose key does not start with
// open:, since an open finding is listed by its own line.
func ledgerGaps(review store.Review) []Gap {
	var gaps []Gap
	for _, gap := range GapList(review, nil) {
		if !strings.HasPrefix(gap.Key, "open:") {
			gaps = append(gaps, gap)
		}
	}
	return gaps
}

// LedgerCause returns the cause the ledger trigger of a correction round gives the planner. It is called only for a
// round RoundHasWork reports work for. Its first line names the round. Each line after it is an open finding the round
// corrects, with its fields, and a cost ruling's line ends with costRulingOffer. Then each gap of ledgerGaps follows as
// `gap <key>: <reason>`. A round with no open finding says that the gaps are to reconcile.
func LedgerCause(review store.Review, round int64) string {
	open, gaps := OpenFindings(review, round), ledgerGaps(review)
	headline := fmt.Sprintf("ledger round %d: no open findings; gaps to reconcile", round)
	if len(open) > 0 {
		headline = fmt.Sprintf("ledger round %d: open findings to correct", round)
	}
	lines := make([]string, 0, len(open)+len(gaps)+1)
	lines = append(lines, headline)
	for _, finding := range open {
		line := fmt.Sprintf(
			"%s (%s): claim: %s; citation: %s; location: %s; evidence: %s; reason: %s",
			finding.ID, finding.Reviewer, finding.Claim, finding.Citation, finding.Location, finding.Evidence,
			finding.Reason,
		)
		if finding.Reviewer == runcost.ReviewerName {
			line += costRulingOffer
		}
		lines = append(lines, line)
	}
	for _, gap := range gaps {
		lines = append(lines, fmt.Sprintf("gap %s: %s", gap.Key, gap.Reason))
	}
	return strings.Join(lines, "\n")
}
