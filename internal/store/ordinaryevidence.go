package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// OrdinaryReceiptPath is the node check path of the engine-run capture of proof pos of task seq at its reopen
// generation, in phase red or green. The builder stores each red and green run of
// an ordinary task as a node check under this path, and the readers below find the receipts by it.
func OrdinaryReceiptPath(seq, generation int64, phase string, pos int64) string {
	return fmt.Sprintf("T%d/ordinary/g%d/%s/%d", seq, generation, phase, pos)
}

func (b *TaskBuild) captureRevision() string {
	if b.Stage == evidence.PhaseRed {
		return b.Base
	}
	return b.Revision
}

// CaptureCheckID binds the proof unit to its immutable checkout. Both the
// builder and the stage transaction derive it from the task's live cursor.
func (task ChangeTask) CaptureCheckID(change string, rerun int64) string {
	b := task.Build
	unit := task.ProofRunID(task.UnitScope(change), b.Stage, b.Attempt, rerun)
	return proofHash([]byte("orrery-build\x00ordinary\x00" + unit + "\x00" + b.captureRevision()))[:32]
}

// Bind the original assignments at insertion, like delivery_proof_links
// does for collected evidence. A replay must never add a newer assignment.
func linkTaskCheck(ctx context.Context, db sqlcgen.DBTX, c NodeCheck) error {
	label, _, capture := strings.Cut(c.Path, "/ordinary/")
	if !capture || c.Step != "" || c.Gate != "" {
		return nil
	}
	_, err := db.ExecContext(ctx, `INSERT INTO delivery_proofs
 (run, contract, version, plan, change_id, task, requirement, target)
 SELECT $1, d.contract, d.version, d.revision, d.change_id, link.task, link.requirement, COALESCE(unit.value->>'target','')
 FROM delivery_changes d JOIN delivery_plans p ON p.contract=d.contract AND p.revision=d.revision
 JOIN LATERAL json_array_elements(orrery_internal.project_json(p.body)->'changes') unit ON unit.value->>'id'=d.change_id
 JOIN (SELECT task, requirement FROM epic_task_requirements WHERE epic=$2
       UNION SELECT task, requirement FROM epic_task_contributes WHERE epic=$2) link ON 'T'||link.task=$3
 WHERE d.change_id=$2 AND d.revision=(SELECT MAX(revision) FROM delivery_plans WHERE contract=d.contract)`,
		c.ID, c.Epic, label)
	if err != nil {
		return fmt.Errorf("bind task capture %s: %w", c.ID, err)
	}
	return nil
}

// MatchesCapture checks the live proof unit, including the revision and
// the complete command. An unsuccessful green never advances the task.
func (task ChangeTask) MatchesCapture(change string, check NodeCheck) bool {
	b := task.Build
	if b.Stage != evidence.PhaseRed && (b.Stage != evidence.PhaseGreen || check.Exit != 0) {
		return false
	}
	path := OrdinaryReceiptPath(task.Seq, task.Generation, b.Stage, b.ProofPos)
	return check.Epic == change && !check.Ended.IsZero() && !check.TimedOut &&
		check.ID == task.CaptureCheckID(change, b.Rerun) &&
		check.taskCapture(path, b.captureRevision(), task.RunItem(b.Stage))
}

func (c NodeCheck) taskCapture(path, revision string, item evidence.Item) bool {
	return c.Path == path && c.Revision == revision && c.Limit == item.Limit && slices.Equal(c.Argv, item.Capture) &&
		c.Step == "" && c.Gate == "" && !c.OnController && c.Sample == "" && c.Stopped == "" && ranCheck(c)
}

// OrdinaryCaptures reports whether every proof of task is a capture the engine can run itself, so the builder
// runs red and green as node checks without a gatherer or evidence judge. A closure task, a
// task whose primary item or checking item supplies files, and a task with an additional supplied item that is due
// before release need separate evidence collection.
func (task ChangeTask) OrdinaryCaptures() bool {
	if task.Evidence.Kind == evidence.KindClosure || len(task.Evidence.Capture) == 0 {
		return false
	}
	if version, ok := task.Checking(); ok && version.Evidence != nil && len(version.Evidence.Capture) == 0 {
		return false
	}
	for _, item := range task.AdditionalEvidence {
		if !item.AfterRelease && len(item.Capture) == 0 {
			return false
		}
	}
	return true
}

// ordinaryItem returns the item proof pos of task is held to in phase (RunItem at that position).
func (task ChangeTask) ordinaryItem(phase string, pos int64) evidence.Item {
	at := task
	at.Build.ProofPos = pos
	return at.RunItem(phase)
}

// OrdinaryChecks reads just the completed samples for a single handoff.
// Keep every matching position in creation order. ordinaryReceipts still
// verifies the command, execution and applicability of each sample.
func (s *Store) OrdinaryChecks(
	ctx context.Context, epic string, task ChangeTask, phase, revision string,
) ([]NodeCheck, error) {
	paths := make([]string, 1+len(task.AdditionalEvidence))
	for pos := range paths {
		paths[pos] = OrdinaryReceiptPath(task.Seq, task.Generation, phase, int64(pos))
	}
	rows, err := sqlcgen.New(s.read).ListOrdinaryChecks(ctx, sqlcgen.ListOrdinaryChecksParams{
		Epic: epic, Revision: revision, Paths: paths,
	})
	if err != nil {
		return nil, fmt.Errorf("list %s checks of %s T%d: %w", phase, epic, task.Seq, err)
	}
	return convertInOrder(rows, nodeCheckOf)
}

// OrdinaryBaseline returns the red receipt of each proof position of task among checks, the checks of its epic in
// created order: the newest check under the position's path at the task's base, of the position's capture, that ran
// (ranCheck). A position with none, as an item due after release has, holds the zero NodeCheck.
func OrdinaryBaseline(checks []NodeCheck, task ChangeTask) []NodeCheck {
	return ordinaryReceipts(checks, task, evidence.PhaseRed, task.Build.Base)
}

// OrdinaryCandidate returns the green receipt of each proof position of task among checks, as OrdinaryBaseline does
// for red. Only credit the latest run at the revision, and only if it passed within its limit.
func OrdinaryCandidate(checks []NodeCheck, task ChangeTask) []NodeCheck {
	receipts := ordinaryReceipts(checks, task, evidence.PhaseGreen, task.Build.Revision)
	for i, check := range receipts {
		if check.Exit != 0 || check.TimedOut {
			receipts[i] = NodeCheck{}
		}
	}
	return receipts
}

// FailedCandidate returns the first proof position of task whose latest green receipt at revision failed, with that
// receipt, and whether there is one. A later pass at the revision replaces the failure. A run that measured nothing, one
// of another command or limit and one from before the task was reopened are no receipt of it.
func FailedCandidate(checks []NodeCheck, task ChangeTask, revision string) (NodeCheck, int64, bool) {
	for pos, check := range ordinaryReceipts(checks, task, evidence.PhaseGreen, revision) {
		due := !task.ordinaryItem(evidence.PhaseGreen, int64(pos)).AfterRelease
		if due && check.ID != "" && (check.Exit != 0 || check.TimedOut) {
			return check, int64(pos), true
		}
	}
	return NodeCheck{}, 0, false
}

func ordinaryReceipts(
	checks []NodeCheck, task ChangeTask, phase, revision string,
) []NodeCheck {
	receipts := make([]NodeCheck, 1+len(task.AdditionalEvidence))
	if revision == "" {
		return receipts
	}
	for pos := range receipts {
		item := task.ordinaryItem(phase, int64(pos))
		path := OrdinaryReceiptPath(task.Seq, task.Generation, phase, int64(pos))
		for _, check := range checks {
			if check.captureOrdinal >= receipts[pos].captureOrdinal && check.taskCapture(path, revision, item) {
				receipts[pos] = check
			}
		}
	}
	return receipts
}

// ranCheck reports whether check ended having run its command: it ran, and did not exit EnvironmentExit, its gate's
// word that its environment failed it.
func ranCheck(check NodeCheck) bool {
	return check.State == NodeEnded && check.NotRun == "" && !EnvironmentExited(check.Exit, check.TimedOut)
}

// OrdinaryEvidence returns what the independent reviewer reads of change: each delivered
// task's claim, requirements and command, its base and candidate commit, and the immutable red and green receipts the
// engine ran for it, with their ids, revisions, exits and output tails. It leaves out the implementer's own account, so
// the reviewer forms its challenges from the claims and the receipts. It fails, naming every gap, when a task is still
// open, when a delivered task lacks a red receipt at its base or a passing green receipt at its candidate, or when no
// task was delivered. A task the planner ended otherwise is listed as not delivered.
func (s *Store) OrdinaryEvidence(ctx context.Context, change string) (string, error) {
	epic, err := s.Epic(ctx, change)
	if err != nil {
		return "", fmt.Errorf("ordinary evidence of %s: %w", change, err)
	}
	checks, err := s.NodeChecks(ctx, change)
	if err != nil {
		return "", fmt.Errorf("ordinary evidence of %s: read node checks: %w", change, err)
	}
	var text strings.Builder
	fmt.Fprintf(&text, "Change %s: %s\n", epic.ID, epic.Title)
	fmt.Fprintf(&text, "Integrated candidate: %s\n", orNone(epic.Candidate))
	var missing []string
	delivered := 0
	for _, task := range epic.Tasks {
		switch task.Status {
		case taskDone:
			delivered++
			missing = append(missing, writeOrdinaryTask(&text, epic, task, checks)...)
		case taskOpen:
			missing = append(missing, fmt.Sprintf("T%d is still open", task.Seq))
		default:
			fmt.Fprintf(&text, "\nT%d %s: %s, not delivered; no receipts are claimed for it\n",
				task.Seq, task.Title, task.Status)
		}
	}
	if delivered == 0 {
		missing = append(missing, "no task was delivered")
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("ordinary evidence of %s is incomplete: %s", change, strings.Join(missing, "; "))
	}
	return text.String(), nil
}

// writeOrdinaryTask writes what OrdinaryEvidence says of task, a delivered task of epic, to text, and returns what is
// missing of it.
func writeOrdinaryTask(text *strings.Builder, epic ChangeRow, task ChangeTask, checks []NodeCheck) []string {
	fmt.Fprintf(text, "\nT%d %s\n", task.Seq, task.Title)
	for _, id := range task.Requirements {
		i := slices.IndexFunc(epic.Requirements, func(r ChangeRequirement) bool { return r.ID == id })
		if i < 0 {
			fmt.Fprintf(text, "Requirement %s\n", id)
			continue
		}
		fmt.Fprintf(text, "Requirement %s %s\n", id, epic.Requirements[i].Text)
	}
	fmt.Fprintf(text, "Task base %s, candidate %s\n", task.Build.Base, orNone(task.Build.Revision))
	if task.Evidence.Kind == evidence.KindClosure {
		fmt.Fprintf(text, "Closure task: it runs no red and no green. Claim: %s\n", task.Evidence.Conclusion)
		return nil
	}
	if !task.OrdinaryCaptures() {
		return writeCollectedRuns(text, task)
	}
	reds, greens := OrdinaryBaseline(checks, task), OrdinaryCandidate(checks, task)
	var missing []string
	for pos := range reds {
		item := task.ordinaryItem(evidence.PhaseGreen, int64(pos))
		if len(reds) > 1 {
			fmt.Fprintf(text, "Proof %d\n", pos+1)
		}
		fmt.Fprintf(text, "Claim: %s\n", item.Conclusion)
		command, err := json.Marshal(item.Capture)
		if err != nil {
			return append(missing, fmt.Sprintf("T%d capture: %v", task.Seq, err))
		}
		fmt.Fprintf(text, "Command: %s (limit %ds)\n", command, item.Limit)
		if item.AfterRelease {
			text.WriteString("Due after release: no receipt is claimed before it.\n")
			continue
		}
		if reds[pos].ID == "" {
			missing = append(missing, fmt.Sprintf("T%d has no red receipt at %s", task.Seq, task.Build.Base))
		} else {
			writeReceipt(text, evidence.PhaseRed, reds[pos])
		}
		if greens[pos].ID == "" {
			missing = append(missing,
				fmt.Sprintf("T%d has no passing green receipt at %s", task.Seq, orNone(task.Build.Revision)))
		} else {
			writeReceipt(text, evidence.PhaseGreen, greens[pos])
		}
	}
	return missing
}

// writeCollectedRuns writes the judged evidence runs of task, a delivered task whose proofs include supplied files and so
// required evidence collection, to text, and returns what is missing of them: each proof needs its red and green run.
func writeCollectedRuns(text *strings.Builder, task ChangeTask) []string {
	type proofRuns struct {
		item       evidence.Item
		red, green *EvidenceRun
	}
	proofs := make([]proofRuns, 1, len(task.AdditionalEvidence)+1)
	proofs[0] = proofRuns{item: task.Evidence, red: task.Red, green: task.Green}
	for i, item := range task.AdditionalEvidence {
		proof := proofRuns{item: item}
		if i < len(task.AdditionalRuns) {
			proof.red, proof.green = task.AdditionalRuns[i].Red, task.AdditionalRuns[i].Green
		}
		proofs = append(proofs, proof)
	}
	var missing []string
	for pos, proof := range proofs {
		if len(proofs) > 1 {
			fmt.Fprintf(text, "Proof %d\n", pos+1)
		}
		fmt.Fprintf(text, "Claim: %s\n", proof.item.Conclusion)
		if proof.item.AfterRelease {
			text.WriteString("Due after release: no run is claimed before it.\n")
			continue
		}
		for _, phase := range []struct {
			name string
			run  *EvidenceRun
		}{{evidence.PhaseRed, proof.red}, {evidence.PhaseGreen, proof.green}} {
			if phase.run == nil {
				missing = append(
					missing,
					fmt.Sprintf("T%d proof %d has no %s evidence run", task.Seq, pos+1, phase.name),
				)
				continue
			}
			run := phase.run
			fmt.Fprintf(text, "%s evidence run %s at %s: exit %d, verdict %s, judged by its evidence judge: %s\n",
				phase.name, run.ID, run.Revision, run.Exit, orNone(run.Verdict), run.JudgeReason)
		}
	}
	return missing
}

// writeReceipt writes check, the receipt of phase, to text: its id, revision, exit, times, the key lines of its whole
// output and the tails of its streams.
func writeReceipt(text *strings.Builder, phase string, check NodeCheck) {
	exit := fmt.Sprintf("exit %d", check.Exit)
	if check.TimedOut {
		exit += ", timed out"
	}
	fmt.Fprintf(text, "%s receipt %s at %s: %s, ran %s to %s\n", phase, check.ID, check.Revision, exit,
		check.Created.UTC().Format(time.RFC3339), check.Ended.UTC().Format(time.RFC3339))
	if len(check.KeyLines) > 0 {
		fmt.Fprintf(text, "key lines:\n%s\n", strings.Join(check.KeyLines, "\n"))
	}
	for _, stream := range []struct{ name, tail string }{
		{"stdout", failtext.Tail(check.Stdout)}, {errorStreamName, failtext.Tail(check.Stderr)},
	} {
		if stream.tail != "" {
			fmt.Fprintf(text, "%s ends:\n%s\n", stream.name, stream.tail)
		}
	}
}

// orNone returns value, or "none" when it is empty.
func orNone(value string) string {
	if value == "" {
		return missingReceiptValue
	}
	return value
}

const errorStreamName = "stderr"
const missingReceiptValue = "none"
