package kinds

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

// Gap is one gap an epic ends with or a correction round reconciles. Key names what the gap is: `review` for a review
// that ran no review, `reviewer:<name>` for a reviewer's gap verdict, `verify:<finding>` for an undetermined verifier,
// `closure:<finding>:<round>` for a finding whose latest closure is undetermined, `open:<finding>` for a finding still
// open after every round, and `task:T<seq>` for a task that ended as a gap. Reason is the line that names the gap.
type Gap struct{ Key, Reason string }

// GapList returns the gaps of review, in the order Gaps reports them, and then the task gaps of tasks, in the order
// TaskGaps reports them.
func GapList(review store.Review, tasks []store.ChangeTask) []Gap {
	return append(reviewGaps(review), taskGaps(tasks)...)
}

// reviewGaps returns the gaps of review in order: that no review ran, each reviewer's gap verdict in verdict order,
// and then each ledger finding's gaps in ledger order. A finding gives its undetermined verifier, and, when it is
// confirmed and no closure closed it, the gap of its latest closure: an undetermined one names its round, and an open
// one, or none when no round ran, gives the number of rounds it stayed open. An undetermined closure that a later
// round's closure settled is no gap, since the later closure is the finding's state. A finding of the cost reviewer
// gives no gap at all.
func reviewGaps(review store.Review) []Gap {
	var gaps []Gap
	if review.Frozen == "" {
		gaps = append(gaps, Gap{Key: "review", Reason: cmp.Or(review.PrepareFailure, "no review ran")})
	}
	for _, verdict := range review.Verdicts {
		if verdict.Verdict == reviewVerdictGap {
			gaps = append(gaps, Gap{
				Key:    "reviewer:" + verdict.Reviewer,
				Reason: fmt.Sprintf("reviewer %s: %s", verdict.Reviewer, verdict.Reason),
			})
		}
	}
	open := OpenFindings(review, int64(len(review.Rounds))+1)
	for _, finding := range review.Ledger {
		if finding.Reviewer == runcost.ReviewerName {
			// A cost ruling is never a gap, open or undetermined: the epic may end with it recorded (costRulingLines).
			continue
		}
		if finding.Result == reviewResultUndetermined {
			gaps = append(gaps, Gap{
				Key:    "verify:" + finding.ID,
				Reason: fmt.Sprintf("%s: verifier undetermined: %s", finding.ID, finding.Reason),
			})
		}
		isOpen := func(candidate store.LedgerFinding) bool { return candidate.ID == finding.ID }
		if !slices.ContainsFunc(open, isOpen) {
			continue
		}
		if latest, ok := latestClosure(finding); ok && latest.Result == reviewResultUndetermined {
			gaps = append(gaps, Gap{
				Key: fmt.Sprintf("closure:%s:%d", finding.ID, latest.Round),
				Reason: fmt.Sprintf(
					"%s: closure undetermined in round %d: %s", finding.ID, latest.Round, latest.Reason,
				),
			})
			continue
		}
		gaps = append(gaps, Gap{
			Key:    "open:" + finding.ID,
			Reason: fmt.Sprintf("%s: open after %d rounds", finding.ID, len(review.Rounds)),
		})
	}
	return gaps
}

// taskGaps returns a gap for each task whose status is taskGap, in seq order: the task's seq, the Requirements it
// holds, and its failure. It returns nil when no task is a gap.
func taskGaps(tasks []store.ChangeTask) []Gap {
	var gapped []store.ChangeTask
	for i := range tasks {
		if tasks[i].Status == taskGap {
			gapped = append(gapped, tasks[i])
		}
	}
	if len(gapped) == 0 {
		return nil
	}
	slices.SortFunc(gapped, func(a, b store.ChangeTask) int { return cmp.Compare(a.Seq, b.Seq) })
	gaps := make([]Gap, 0, len(gapped))
	for _, task := range gapped {
		gaps = append(gaps, Gap{
			Key: fmt.Sprintf("task:T%d", task.Seq),
			Reason: fmt.Sprintf(
				"T%d ended as a gap holding %s: %s",
				task.Seq, strings.Join(task.Requirements, ", "), task.Build.Failure,
			),
		})
	}
	return gaps
}

// gapReasons returns the reason of each gap in order, or nil when there is no gap.
func gapReasons(gaps []Gap) []string {
	if len(gaps) == 0 {
		return nil
	}
	reasons := make([]string, 0, len(gaps))
	for _, gap := range gaps {
		reasons = append(reasons, gap.Reason)
	}
	return reasons
}

// GapCause returns the cause the trigger of gap gives the planner. Its first line is `gap <key>: <reason>`. Then come a
// `verdicts:` line and one `- <reviewer>: <verdict>` line per verdict of review, with `: <reason>` when the verdict has
// a reason. Then come a `ledger:` line and, per ledger finding, a `- <id> (<reviewer>): <result>: claim: <claim>;
// reason: <reason>` line followed by one `  closure round <n>: <result>: <reason>` line per closure. A ledger with no
// finding gives `ledger: empty` in place of those lines.
func GapCause(gap Gap, review store.Review) string {
	lines := []string{fmt.Sprintf("gap %s: %s", gap.Key, gap.Reason), "verdicts:"}
	for _, verdict := range review.Verdicts {
		line := fmt.Sprintf("- %s: %s", verdict.Reviewer, verdict.Verdict)
		if verdict.Reason != "" {
			line += ": " + verdict.Reason
		}
		lines = append(lines, line)
	}
	if len(review.Ledger) == 0 {
		return strings.Join(append(lines, "ledger: empty"), "\n")
	}
	lines = append(lines, "ledger:")
	for _, finding := range review.Ledger {
		lines = append(lines, fmt.Sprintf(
			"- %s (%s): %s: claim: %s; reason: %s",
			finding.ID, finding.Reviewer, finding.Result, finding.Claim, finding.Reason,
		))
		for _, closure := range finding.Closures {
			lines = append(lines, fmt.Sprintf(
				"  closure round %d: %s: %s", closure.Round, closure.Result, closure.Reason,
			))
		}
	}
	return strings.Join(lines, "\n")
}

// GapSignature returns what the gap with key is in rows, with no free text in it, as a later gap round compares it
// with each earlier turn of the gap (interpret.pass.stalledGap). A reviewer's gap gives `end ` and the signature of the
// step its verdict names when that step ended costly (StepSignature), and `verdict gap` when the reviewer gave the gap
// itself. A verifier's gap gives `verify <finding> <result>`, a closure's gap `closure <finding> <result>` for the
// finding's latest closure, a finding still open `open <finding>`, and a task's gap `task T<seq>`, how its last rung
// was moved and the gate that moved it. The review gap gives `no review`. It returns "" for a key rows give no gap for.
func GapSignature(key string, rows Rows) string {
	kind, rest, _ := strings.Cut(key, ":")
	switch kind {
	case "review":
		return "no review"
	case "reviewer":
		return reviewerGapSignature(rest, rows)
	case "verify":
		return "verify " + rest + " " + reviewResultUndetermined
	case "closure":
		finding, _, _ := strings.Cut(rest, ":")
		return "closure " + finding + " " + reviewResultUndetermined
	case "open":
		return "open " + rest
	case "task":
		return taskGapSignature(rest, rows.Epic.Tasks)
	}
	return ""
}

// reviewerGapSignature returns GapSignature's value for the gap verdict of reviewer in rows.
func reviewerGapSignature(reviewer string, rows Rows) string {
	i := slices.IndexFunc(rows.Review.Verdicts, func(verdict store.ReviewVerdict) bool {
		return verdict.Reviewer == reviewer
	})
	if i < 0 {
		return ""
	}
	j := slices.IndexFunc(rows.Steps, func(step store.StepRow) bool { return step.ID == rows.Review.Verdicts[i].Step })
	if j < 0 || rows.Steps[j].End == "" || rows.Steps[j].End == reviewStatusDone {
		return "verdict " + reviewVerdictGap
	}
	return "end " + StepSignature(rows.Steps[j])
}

// taskGapSignature returns GapSignature's value for the task gap of T<seq>, where label is `T<seq>`: the label, the
// moved_by of its last rung and the gate that moved it.
func taskGapSignature(label string, tasks []store.ChangeTask) string {
	i := slices.IndexFunc(tasks, func(task store.ChangeTask) bool { return fmt.Sprintf("T%d", task.Seq) == label })
	if i < 0 {
		return ""
	}
	rungs := tasks[i].Rungs
	if len(rungs) == 0 {
		return "task " + label
	}
	last := rungs[len(rungs)-1]
	return fmt.Sprintf("task %s moved_by %s gate %s", label, last.MovedBy, last.Gate)
}
