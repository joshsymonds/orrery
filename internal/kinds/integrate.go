package kinds

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	kindEvidence  = "evidence"
	kindIntegrate = "integrate"
)

// The modes of an ActTaskIntegrator action, its first item. TaskStart starts a round's step, TaskRecord records the round
// once its step ends, TaskCompose composes the round's merged commit into the candidate, and TaskFail fails the round,
// its Output being the failure the next round reads.
const (
	TaskStart   = "start"
	TaskRecord  = "record"
	TaskCompose = "compose"
	TaskFail    = "fail"
)

// The verdicts a task integrator round is recorded with: merged when its step committed the task's revision merged into
// the candidate, clash when its step found that both sides cannot hold, and ended when the round gave no verdict: its
// step did not start, ended without a done return, or its return was refused.
const (
	RoundMerged = "merged"
	RoundClash  = "clash"
	RoundEnded  = "ended"
)

// The signatures of a round that gave no verdict, other than a step's end (StepSignature): RoundRestarted, the
// signature of a round whose step the engine restarted, costs the rounds nothing; RoundNotStarted is a round whose step
// did not start; RoundUndecodable a return that does not decode; RoundClashRefused a clash return the engine refused;
// RoundBadVerdict a return whose verdict is neither merged nor clash; and RoundCommitRefused, followed by the names of
// the refused checks, a merged return whose commit the engine refused.
const (
	RoundRestarted     = "end " + reviewEndEngineRestarted
	RoundNotStarted    = "not started"
	RoundUndecodable   = "return does not decode"
	RoundClashRefused  = "clash refused"
	RoundBadVerdict    = "verdict neither merged nor clash"
	RoundCommitRefused = "commit refused:"
)

// Integrate composes accepted tasks, runs the Done gates selected by the planner with mandatory floors,
// and reproduces selected tests on the base for independent review.
type Integrate struct{}

// integrateResult is the Result an integrate run records when it claims its batch: the tasks compose made into commits
// and the tasks it left out, each with its reason and, for a merge conflict, the paths it conflicted at.
type integrateResult struct {
	Composed []json.RawMessage `json:"composed"`
	LeftOut  []struct {
		Task      int64    `json:"task"`
		Reason    string   `json:"reason"`
		Conflicts []string `json:"conflicts"`
	} `json:"leftOut"`
}

// Decide decides an integrate run. Without a revision it prepares the batch, or ends passed when the batch is empty.
// With one it first runs the task integrator rounds of the tasks the batch left out for a merge conflict (conflictRounds),
// then reads what compose made of the batch, and ends failed when nothing was composed. Otherwise it settles the
// planner's verification, runs the gates and replays the candidate's tests on the original base.
// A missing selection or incomplete reproduction fails the batch. Review judges the witness.
func (k Integrate) Decide(node Node, rows Rows) Action {
	run := node.Run
	if run.Revision == "" {
		return prepareBatch(run, rows)
	}
	var result integrateResult
	if err := json.Unmarshal([]byte(run.Result), &result); err != nil {
		return Action{
			Kind: ActEnd, Outcome: outcomeFailed,
			Output: "integrate result is not a JSON compose result: " + err.Error(),
		}
	}
	if act, settled := k.conflictRounds(run, rows, result); !settled {
		return act
	}
	leftOut := make([]string, 0, len(result.LeftOut))
	for _, left := range result.LeftOut {
		leftOut = append(leftOut, left.Reason)
	}
	if len(result.Composed) == 0 {
		return Action{Kind: ActEnd, Outcome: outcomeFailed, Output: outputOf(nil, leftOut)}
	}
	verified, act, settled := batchVerification(run)
	if !settled {
		return act
	}
	leftOut = append(leftOut, VerificationLines(verified)...)
	if verified.Unplanned != "" {
		return settle(run, []string{unplannedCause(verified)}, nil, leftOut)
	}
	gate, act, settled := doneGates(run, rows, verified, kindIntegrate)
	if !settled {
		return act
	}
	if gate.name != "" {
		return settle(run, []string{gate.cause(rows.Triages)}, nil, leftOut)
	}
	tests := verified.reproductionTests(rows.Epic.Requirements)
	if act, settled = reproductions(run, rows, tests); !settled {
		return act
	}
	return plannedOutcome(run, rows, tests, leftOut)
}

// conflictRounds decides the task integrator rounds of each task the batch left out for a merge conflict, in the order
// the batch left them out. It returns the action the first task whose rounds are not settled asks for, and settled true
// once every such task is settled: composed by one of its rounds, or left out with its rounds ended.
func (k Integrate) conflictRounds(run store.NodeRun, rows Rows, result integrateResult) (Action, bool) {
	for _, left := range result.LeftOut {
		if len(left.Conflicts) == 0 {
			continue
		}
		if act, settled := k.taskRounds(run, rows, left.Task); !settled {
			return act, false
		}
	}
	return Action{}, true
}

// taskRounds decides the rounds of the task integrator of the conflicting task seq, as walkRounds walks them. Round 1
// starts first, and each later round starts once the round before it failed or gave no verdict, with what it met as
// its Output. The rounds end once one composes the task, once one clashes, and once one ends as the round before it did
// with no change (sameRound). It returns settled true once they have ended, and otherwise the action the round it is on
// asks for, with settled false.
func (k Integrate) taskRounds(run store.NodeRun, rows Rows, seq int64) (Action, bool) {
	walk := walkRounds(run, rows, seq)
	switch {
	case walk.ended:
		return Action{}, true
	case walk.recorded:
		return k.roundChecks(run, rows, seq, walk.round, walk.record)
	}
	return roundStep(run, rows, seq, walk.round, walk.previous)
}

// roundsWalk is where the task integrator rounds of one conflicting task stand. round is the round to decide, with its
// record when recorded, which is then a merged round whose checks have not settled, and previous is what the round
// before it met, which round reads. ended reports that the rounds have ended, and ending is why they ended with the
// task left out: "" while they go on, and once a round composed the task.
type roundsWalk struct {
	round    int64
	record   store.IntegrateRound
	recorded bool
	previous string
	ended    bool
	ending   string
	// stalled is the planner's cause when the rounds ended on a round that repeated an earlier one (RoundsStalled).
	stalled string
}

// walkRounds walks the recorded rounds of the task integrator of the conflicting task seq of run in order. A round that
// clashed ends the rounds with its explanation, a merged round that composed the task ends them with no ending, and a
// merged round whose checks have not settled is the round to decide. A round that gave no verdict and a merged round
// that failed lead to the next round, which reads what it met, unless its signature is that of an earlier costly
// round (sameRound): then nothing changed between them, and the rounds end with the task left out and that repeat as
// the ending. Every earlier costly round is compared, so rounds that alternate end too. A repeated round whose step
// never started, as when the engine cannot make its worktree, ends them with no ending, so the task's send_back keeps
// the reason compose gave it. A round whose step the engine restarted costs nothing once: it is passed over in the
// comparison, and the round after it reads what the round before the restart met. A round lost at a restart right
// after a round lost at a restart, with no other round between them, ends the rounds too, since every round of a run
// merges the same task revision into the same candidate, and a step that takes orreryd down each time would otherwise
// restart for ever. No count ends the rounds.
func walkRounds(run store.NodeRun, rows Rows, seq int64) roundsWalk {
	var (
		earlier   []store.IntegrateRound
		restarted *store.IntegrateRound
	)
	previous := ""
	for round := int64(1); ; round++ {
		record, recorded := roundRecord(rows.Rounds, run, seq, round)
		switch {
		case !recorded:
			return roundsWalk{round: round, previous: previous}
		case record.Verdict == RoundClash:
			return roundsWalk{
				round: round, ended: true,
				ending: fmt.Sprintf("task integrator round %d clashed: %s", round, record.Explanation),
			}
		case record.Verdict == RoundMerged && record.Outcome == "":
			return roundsWalk{round: round, record: record, recorded: true, previous: previous}
		case record.Verdict == RoundMerged && record.Outcome != outcomeFailed:
			return roundsWalk{round: round, ended: true}
		case record.Signature == RoundRestarted && restarted != nil:
			return roundsWalk{
				round: round, ended: true,
				stalled: stalledCause(run, seq, append(earlier, *restarted, record), fmt.Sprintf(
					"rounds %d and %d were lost at a restart in a row, with nothing between them",
					restarted.Round, round)),
				ending: fmt.Sprintf(
					"task integrator round %d was lost at a restart, as round %d was, with nothing between them",
					round, restarted.Round),
			}
		case record.Signature == RoundRestarted:
			restarted = &record
			continue
		}
		restarted = nil
		previous = roundMet(record)
		if i := slices.IndexFunc(earlier, func(before store.IntegrateRound) bool {
			return sameRound(before, record)
		}); i >= 0 {
			walk := roundsWalk{round: round, ended: true, stalled: stalledCause(
				run, seq, append(earlier, record), "the last ending as an earlier one did",
			)}
			if stepStarted(record, rows) {
				walk.ending = fmt.Sprintf(
					"task integrator round %d ended as round %d did, with no change: %s",
					round, earlier[i].Round, previous,
				)
			}
			return walk
		}
		earlier = append(earlier, record)
	}
}

// roundMet returns what a round that gave no verdict or failed met, as the round after it reads it: `round <n> gave no
// verdict: <explanation>` for the first, and the failure its checks recorded for the second.
func roundMet(record store.IntegrateRound) string {
	if record.Verdict == RoundEnded {
		return fmt.Sprintf("round %d gave no verdict: %s", record.Round, record.Explanation)
	}
	return record.Failure
}

// stepStarted reports whether the step of record, a recorded round, started: rows hold it.
func stepStarted(record store.IntegrateRound, rows Rows) bool {
	return slices.ContainsFunc(rows.Steps, func(row store.StepRow) bool { return row.ID == record.Step })
}

// sameRound reports whether two costly rounds ended the same way with no change between them: they have the same
// signature, which names what failed or why the round gave no verdict and holds no free text. A round with no signature,
// one recorded before rounds had them, is like no other.
func sameRound(earlier, later store.IntegrateRound) bool {
	return earlier.Signature != "" && earlier.Signature == later.Signature
}

// roundRecord returns the recorded round at round of the task seq of run, and whether one is recorded.
func roundRecord(rounds []store.IntegrateRound, run store.NodeRun, seq, round int64) (store.IntegrateRound, bool) {
	return firstMatch(rounds, func(record store.IntegrateRound) bool {
		return record.Path == run.Path && record.Attempt == run.Attempt && record.Task == seq && record.Round == round
	})
}

// stalledCause returns the cause that wakes the planner when the task integrator rounds of task seq of run ended on a
// round that repeated an earlier one, or on two rounds in a row lost at a restart: `T<seq>'s task integrator rounds in
// <path> made no progress, `, why, then each costly round, the last being the repeat, as `round <n>: <signature>`. The task is sent back to its implementer as well, and
// a rebuild that meets the same rounds again would go round for ever, so the planner decides what becomes of it.
func stalledCause(run store.NodeRun, seq int64, rounds []store.IntegrateRound, why string) string {
	lines := make([]string, 0, len(rounds))
	for _, record := range rounds {
		lines = append(lines, fmt.Sprintf("round %d: %s", record.Round, record.Signature))
	}
	return fmt.Sprintf(
		"T%d's task integrator rounds in %s made no progress, %s: %s. T%d is sent back to its implementer with that "+
			"history; decide whether a rebuild can land it, or change its approach, fail it or plan other work",
		seq, run.Path, why, strings.Join(lines, "; "), seq)
}

// RoundsStalled returns the cause that wakes the planner when the task integrator rounds of the conflicting task seq
// of run ended on a round that repeated an earlier costly round (walkRounds, stalledCause), and "" when they did not.
func RoundsStalled(rows Rows, run store.NodeRun, seq int64) string {
	return walkRounds(run, rows, seq).stalled
}

// TaskEnding returns why the task integrator rounds of the conflicting task seq of run ended without composing it,
// which is what its send_back says: the explanation of the round that clashed, or the round that ended as the round
// before it did with no change and what it met (walkRounds). It returns "" while the rounds go on, once a round
// composed the task, and when the repeated round's step never started, since such a round leaves its task out as it
// was before.
func TaskEnding(rows Rows, run store.NodeRun, seq int64) string {
	return walkRounds(run, rows, seq).ending
}

// roundStep decides round of the task integrator of the conflicting task seq, which has no record. A round with no step
// starts one (TaskStart), with the run's revision as the candidate, the task's revision and previous as its Output, and
// a paused or parked epic starts none. A round whose step is running waits, and one whose step has ended is recorded
// (TaskRecord).
func roundStep(run store.NodeRun, rows Rows, seq, round int64, previous string) (Action, bool) {
	id := store.NodeWorkID(run.ID, run.Attempt, taskStepWork(seq, round))
	step, started := firstMatch(rows.Steps, func(row store.StepRow) bool { return row.ID == id })
	switch {
	case started && step.End == "":
		return Action{Kind: ActNone}, false
	case started:
		return Action{
			Kind: ActTaskIntegrator, IDs: []string{id}, Tasks: []int64{seq},
			Items: []string{TaskRecord, roundItem(round)},
		}, false
	case rows.Epic.Paused || rows.Epic.Parked != "":
		return Action{Kind: ActNone}, false
	}
	return Action{
		Kind: ActTaskIntegrator, IDs: []string{id},
		Items:  []string{TaskStart, roundItem(round), run.Revision, taskRevision(rows.Epic.Tasks, seq)},
		Tasks:  []int64{seq},
		Output: previous,
	}, false
}

// roundChecks applies the planner selection to the merged commit. A gate failure informs the next
// round. A missing selection fails the batch because another merge cannot repair it.
func (k Integrate) roundChecks(
	run store.NodeRun, rows Rows, seq, round int64, record store.IntegrateRound,
) (Action, bool) {
	verified, act, settled := roundVerification(run, seq, round)
	if !settled {
		act.Revision = record.Head
		return act, false
	}
	if verified.Unplanned != "" {
		return settle(run, []string{unplannedCause(verified)}, nil, VerificationLines(verified)), false
	}
	checked := roundRun(run, seq, round)
	checked.Revision = record.Head
	gate, act, settled := doneGates(checked, rows, verified, "")
	switch {
	case !settled:
		act.Revision = record.Head
		return act, false
	case gate.name != "":
		return Action{
			Kind: ActTaskIntegrator, Items: []string{TaskFail, roundItem(round), gateSignature(gate)},
			Tasks:  []int64{seq},
			Output: outputOf([]string{gateFailure(checked.Revision, gate, rows.Triages)}, VerificationLines(verified)),
		}, false
	}
	return Action{
		Kind: ActTaskIntegrator, Items: []string{TaskCompose, roundItem(round), record.Head}, Tasks: []int64{seq},
	}, false
}

// roundRun returns the run that round of the task integrator of the conflicting task seq checks its merged commit
// under: run with an id of the round's own, so the round's Done gates have ids of their own.
func roundRun(run store.NodeRun, seq, round int64) store.NodeRun {
	checked := run
	checked.ID = fmt.Sprintf("%s-task-%d-%d", run.ID, seq, round)
	return checked
}

// gateSignature returns what gate's failure is, as rounds compare it: `gate <name> ` and how it ended, `not run`,
// `stopped by a ruling`, `timed out` or `exit <n>`, then, in brackets, the failures its output names
// (failtext.FailingNames). Its output's other lines, timings and ids, the triage's wording and the commit are not part
// of it, so a round that fixed one failing test and met another in the same gate is not read as a repeat.
func gateSignature(gate failedGate) string {
	var how string
	switch {
	case gate.check.NotRun != "":
		how = "not run"
	case gate.check.Stopped != "":
		how = "stopped by a ruling"
	case gate.check.TimedOut:
		how = "timed out"
	default:
		how = fmt.Sprintf("exit %d", gate.check.Exit)
	}
	names := failtext.FailingNames(gate.check.Stdout + "\n" + gate.check.Stderr)
	if len(names) == 0 {
		return fmt.Sprintf("gate %s %s", gate.name, how)
	}
	return fmt.Sprintf("gate %s %s [%s]", gate.name, how, strings.Join(names, ", "))
}

// gateFailure returns what gate, the first Done gate that did not pass at revision, the commit of a round of the task
// integrator, was: its name and how it ended, what its triage found and why it was not rerun when that is known
// (chainNote), then the tails of its stdout and stderr that are not empty. A gate the verification choice skipped has
// no check, so doneGates never gives it as the gate that failed.
func gateFailure(revision string, gate failedGate, triages []store.GateTriage) string {
	check := gate.check
	var how string
	switch {
	case check.NotRun != "":
		how = "it did not run: " + check.NotRun
	case check.Stopped != "":
		how = "it was stopped by a ruling: " + check.Stopped
	case check.TimedOut:
		how = "it ran past its limit and was killed"
	default:
		how = fmt.Sprintf("it exited %d", check.Exit)
	}
	lines := []string{fmt.Sprintf("Done gate %s failed on commit %s: %s.", gate.name, revision, how)}
	if note := chainNote(triages, gate.end); note != "" {
		lines = append(lines, note)
	}
	if tail := strings.TrimSpace(check.Stdout); tail != "" {
		lines = append(lines, "stdout tail:", tail)
	}
	if tail := strings.TrimSpace(check.Stderr); tail != "" {
		lines = append(lines, "stderr tail:", tail)
	}
	return strings.Join(lines, "\n")
}

// taskStepWork is the part of the work of a task integrator round's step: the task's seq and the round.
func taskStepWork(seq, round int64) string {
	return fmt.Sprintf("task integrator T%d %d", seq, round)
}

// roundItem returns round as the item an ActTaskIntegrator action carries it in.
func roundItem(round int64) string {
	return strconv.FormatInt(round, 10)
}

// taskRevision returns the revision the build of the task seq holds, and "" when no task has seq.
func taskRevision(tasks []store.ChangeTask, seq int64) string {
	i := slices.IndexFunc(tasks, func(task store.ChangeTask) bool { return task.Seq == seq })
	if i < 0 {
		return ""
	}
	return tasks[i].Build.Revision
}

// prepareBatch decides an integrate run that has no revision. A paused or parked epic starts no batch, and a batch of
// no task ends passed. Otherwise the run prepares with the batch's tasks.
func prepareBatch(run store.NodeRun, rows Rows) Action {
	if action := prepare(rows); action.Kind == ActNone {
		return action
	}
	tasks := batchOf(run.Path, rows.Epic.Tasks)
	if len(tasks) == 0 {
		return Action{Kind: ActEnd, Outcome: outcomePassed, Output: "no accepted task to integrate"}
	}
	return Action{Kind: ActPrepare, Tasks: tasks}
}

// batchOf returns the seqs of the batch of the integrate run at path, in seq order: the tasks that run claimed, or else
// the accepted tasks no run has claimed.
func batchOf(path string, tasks []store.ChangeTask) []int64 {
	var claimed, accepted []int64
	for i := range tasks {
		switch {
		case tasks[i].Batch == path:
			claimed = append(claimed, tasks[i].Seq)
		case tasks[i].Status == taskDone && tasks[i].Batch == "":
			accepted = append(accepted, tasks[i].Seq)
		}
	}
	batch := claimed
	if len(batch) == 0 {
		batch = accepted
	}
	slices.Sort(batch)
	return batch
}

// failedGate is the first Done gate whose check failed: its name, the check that decided it, and where the walk over the
// gate's reruns stopped. Its name is "" when no gate failed.
type failedGate struct {
	name  string
	check store.NodeCheck
	end   chainEnd
}

// cause returns the cause an integrate run fails with for the gate: that it failed, and then what its triage found and
// why it was not rerun, as chainNote gives it from triages, when that is known. A check that repeated an earlier run of
// its gate, with nothing changed between them, names that, so the planner reads that rerunning it as it is would show
// the same.
func (g failedGate) cause(triages []store.GateTriage) string {
	cause := "Done gate " + g.name + " failed"
	if note := chainNote(triages, g.end); note != "" {
		cause += "; " + note
	}
	return cause
}

// doneGates walks the epic's Done gates in order, passing over each gate chosen skips (Verification.Skips), which
// starts no check. It returns the first gate whose check failed, and settled true once every gate that runs passed or
// one failed. Until then it returns the action the gate that is not decided asks for. Gate i keeps the check part
// donePart(i) whichever gates before it were skipped.
func doneGates(run store.NodeRun, rows Rows, chosen Verification, stage string) (failedGate, Action, bool) {
	unified := compositionChecks(rows.Epic, stage)
	for i, gate := range rows.Epic.DoneGates {
		if chosen.Skips(gate) {
			continue
		}
		if slices.Contains(unified, gate) {
			// Never abandon a check already running or needing triage on recovery.
			if _, ok := checkByID(rows.Checks, store.NodeWorkID(run.ID, run.Attempt, donePart(i))); !ok {
				continue
			}
		}
		check, end, act, decided := gateCheck(run, i, gate, rows)
		if !decided {
			return failedGate{}, act, false
		}
		if !checkPassed(check) {
			return failedGate{name: gate, check: check, end: end}, Action{}, true
		}
	}
	return failedGate{}, Action{}, true
}

// gateCheck returns the check that decides Done gate i of the run, with where the walk over its reruns stopped: its
// check, or the last rerun of it the walk reaches. A check lost at a restart is rerun, however often. A check that ran
// and failed, whatever it exited, is triaged (triageAction), and is rerun when its triage found the failure in its
// environment or a flake, unless that verdict repeated the triage of an earlier run of it. It returns decided false,
// with the action the gate asks for, while that check is not decided.
func gateCheck(
	run store.NodeRun, i int, gate string, rows Rows,
) (store.NodeCheck, chainEnd, Action, bool) {
	check, end := checkChain(run, rows, donePart(i), true)
	switch end.outcome {
	case chainNone:
		return store.NodeCheck{}, end, Action{Kind: ActStart, IDs: []string{end.id}, Items: []string{gate}}, false
	case chainRunning:
		return store.NodeCheck{}, end, Action{Kind: ActNone}, false
	case chainTriage:
		return store.NodeCheck{}, end, triageAction(run, rows, end, gate), false
	case chainLost, chainEnvironment, chainEnded, chainTriagedEnvironment, chainTriagedFlake:
		return check, end, Action{}, true
	}
	return check, end, Action{}, true
}

// donePart returns the part of a node run's work the check of the Done gate at index i runs under: done and the gate's
// place among the epic's Done gates, counted from 1.
func donePart(i int) string {
	return fmt.Sprintf("done %d", i+1)
}

// checkPassed reports whether a check ran, exited 0 and did not time out.
func checkPassed(check store.NodeCheck) bool {
	return check.NotRun == "" && !check.TimedOut && check.Exit == 0
}

// failedChain walks the failed batches below a candidate. Their composed tasks land
// with a passing fix. Stop at a passed batch, the stored base, or a missing or cyclic link.
func failedChain(run store.NodeRun, rows Rows) []store.NodeRun {
	var chain []store.NodeRun
	seen := make(map[string]bool)
	for revision := composedBase(run, rows); revision != rows.Epic.StoredBase; {
		passed, failed := batchesAt(rows, revision)
		if passed {
			return chain
		}
		if seen[revision] || len(failed) == 0 {
			return chain
		}
		seen[revision] = true
		next := rows.Epic.StoredBase
		for _, below := range failed {
			if _, err := composedSeqs(below.Result); err != nil {
				return chain
			}
			chain = append(chain, below)
			if base := resultBase(below); base != "" && base != below.Revision {
				next = base
			}
		}
		revision = next
	}
	return chain
}

// batchesAt reports whether a batch passed at revision, and returns the failed attempts there.
func batchesAt(rows Rows, revision string) (bool, []store.NodeRun) {
	var failed []store.NodeRun
	for _, run := range rows.Runs {
		switch {
		case run.Kind != kindIntegrate || run.Revision != revision:
		case run.Outcome == outcomePassed:
			return true, nil
		case failedRun(run):
			failed = append(failed, run)
		}
	}
	return false, failed
}

// composedBase returns the base the integrate run composed its batch on, as its result names it, or the stored base
// when its result names none.
func composedBase(run store.NodeRun, rows Rows) string {
	if base := resultBase(run); base != "" {
		return base
	}
	return rows.Epic.StoredBase
}

// resultBase returns the base an integrate run's result names, or "" when it names none or does not decode.
func resultBase(run store.NodeRun) string {
	var result struct {
		Base string `json:"base"`
	}
	if json.Unmarshal([]byte(run.Result), &result) != nil {
		return ""
	}
	return result.Base
}

// baseText names base for a line about a batch: "the stored base <base>" when it is the epic's stored base, and "the
// batch base <base>" when the batch composed on the candidate of a failed batch instead.
func baseText(rows Rows, base string) string {
	if base == rows.Epic.StoredBase {
		return "the stored base " + base
	}
	return "the batch base " + base
}

// captures decides the captures of requirements, each of which names an evidence item. A capture with no run starts, and
// one lost at a restart, or that exited store.EnvironmentExit otherwise than every earlier run of it did, is started
// again as its rerun, however often (evidenceOutcome). A capture still running makes it wait. Once every capture has
// ended, it returns the capture each of requirements ended with. A capture that exited store.EnvironmentExit as an
// earlier run of it did is one of them: it captured nothing, so it fails the merge, and its cause quotes its stderr and
// says why it was not rerun (captureCauses).
func captures(
	run store.NodeRun, rows Rows, requirements []store.ChangeRequirement,
) (map[string]store.EvidenceRun, Action, bool) {
	captured := make(map[string]store.EvidenceRun)
	var ids, items []string
	running := false
	for _, requirement := range requirements {
		capture, end := evidenceChain(run, rows.Evidence, captureWork(requirement.ID))
		switch end.outcome {
		case chainNone:
			ids = append(ids, end.id)
			items = append(items, requirement.ID)
		case chainRunning:
			running = true
		case chainLost, chainEnvironment, chainEnded, chainTriage, chainTriagedEnvironment, chainTriagedFlake:
			captured[requirement.ID] = capture
		}
	}
	switch {
	case len(ids) > 0:
		return nil, Action{Kind: ActCapture, IDs: ids, Items: items}, false
	case running:
		return nil, Action{Kind: ActNone}, false
	}
	return captured, Action{}, true
}

// reproductions decides the reproductions of the Requirements that name a test item, once the Done gates have passed. A
// reproduction with no check starts, and one lost at a restart is started again as its rerun, however often
// (reproCheck). A reproduction still running makes the run wait. Once all checks end, plannedOutcome checks
// that each selected test produced output the reviewer can judge.
func reproductions(run store.NodeRun, rows Rows, tests []store.ChangeRequirement) (Action, bool) {
	var ids, items []string
	running := false
	for _, requirement := range tests {
		check, work, ok := reproCheck(rows.Checks, run, requirement.ID)
		switch {
		case !ok:
			ids = append(ids, work)
			items = append(items, requirement.ID)
		case check.State == store.NodeRunning:
			running = true
		}
	}
	switch {
	case len(ids) > 0:
		return Action{Kind: ActRepro, IDs: ids, Items: items}, false
	case running:
		return Action{Kind: ActNone}, false
	}
	return Action{}, true
}

// reproCheck returns the reproduction of Requirement id that the integrate run decides on, and its work id: the check,
// or, when the check was lost at a restart, its rerun, walked on through each rerun a restart lost in turn. A loss at a
// restart is never the change's doing, so no count ends the walk, but a rerun lost at a restart just as the run before
// it was is where the walk ends, as chainWalk ends a part on it: the reproduction may be what takes orreryd down, so it
// stands as one that did not run. ok is false when the run has not started the reproduction it ends at.
func reproCheck(checks []store.NodeCheck, run store.NodeRun, id string) (store.NodeCheck, string, bool) {
	for k := 0; ; k++ {
		work := store.NodeWorkID(run.ID, run.Attempt, runWork(reproWork(id), k))
		check, ok := checkByID(checks, work)
		if !ok || check.NotRun != store.LostAtRestart || k > 0 {
			return check, work, ok
		}
	}
}

// captureWhy returns why capture, an ended run that did not pass, failed, as a cause or an evidence node's line
// names it: `not captured: <reason>`, which for a brief its gatherer left on purpose is the gatherer's note and for a
// capture that exited store.EnvironmentExit holds the newest lines of its stderr; `not judged` for a run its judges
// gave no verdict; or `judged <verdict>` for one they judged, such as undetermined. Either of the last two ends with `:
// <judge reason>` when the judge left one.
func captureWhy(capture store.EvidenceRun) string {
	if capture.NotCaptured != "" {
		return "not captured: " + capture.NotCaptured
	}
	why := "not judged"
	if capture.Verdict != "" {
		why = "judged " + capture.Verdict
	}
	if capture.JudgeReason == "" {
		return why
	}
	return why + ": " + capture.JudgeReason
}

// captureCauses returns a line for each capture that did not run or was not judged, and for each Requirement that was
// green at the base run composed its batch on and whose capture was judged and does not pass now. A capture that did
// not run or was not judged names why (captureWhy), then why it was not run again when it stalled
// (chainEnd.stalled), so the planner reads it. A capture with no verdict is a cause only as one that failed: it shows
// nothing about whether its Requirement still holds, so it is no regression. A capture its judge found undetermined was
// judged, and is no cause: it is carried when its Requirement was green at that base, and otherwise its Requirement is
// not yet green. A regression also names the capture's exit, verdict and the judge's reason when the capture has a
// reason. A carried capture is no cause (see carried), and neither is a Requirement captured holds no capture of.
func captureCauses(run store.NodeRun, rows Rows, captured map[string]store.EvidenceRun) []string {
	causes := make([]string, 0, len(captured))
	for _, failed := range captureFailuresOf(run, rows, captured) {
		if failed.regressed {
			causes = append(causes, fmt.Sprintf(
				"%s regressed from green at %s%s", failed.id, baseText(rows, failed.base), judged(failed.capture),
			))
			continue
		}
		why := captureWhy(failed.capture)
		if _, end := evidenceChain(run, rows.Evidence, captureWork(failed.id)); end.stalled != "" {
			why += "; " + end.stalled
		}
		causes = append(causes, failed.id+" capture failed: "+why)
	}
	return causes
}

// captureFailure is one cause captureCauses gives: the Requirement id, whether its capture regressed from green at base
// or did not run or was not judged, and the capture.
type captureFailure struct {
	id        string
	regressed bool
	base      string
	capture   store.EvidenceRun
}

// captureFailuresOf returns the causes captureCauses words, in contract order, a Requirement whose capture both failed and
// regressed giving both.
func captureFailuresOf(run store.NodeRun, rows Rows, captured map[string]store.EvidenceRun) []captureFailure {
	base := composedBase(run, rows)
	green := GreenAt(rows, base)
	var failed []captureFailure
	for _, requirement := range itemRequirements(rows.Epic.Requirements) {
		capture, ok := captured[requirement.ID]
		if !ok || carried(capture, green[requirement.ID]) {
			continue
		}
		if capture.NotCaptured != "" || capture.Verdict == "" {
			failed = append(failed, captureFailure{id: requirement.ID, base: base, capture: capture})
		}
		if green[requirement.ID] && capture.Verdict != "" && !capture.Passed {
			failed = append(failed, captureFailure{id: requirement.ID, regressed: true, base: base, capture: capture})
		}
	}
	return failed
}

// judged returns what the judge found of capture, for a line that names its Requirement: `: its capture exited <exit>
// and was judged <verdict>: <reason>` when the capture has a verdict and a judge reason, and "" otherwise.
func judged(capture store.EvidenceRun) string {
	if capture.Verdict == "" || capture.JudgeReason == "" {
		return ""
	}
	return fmt.Sprintf(": its capture exited %d and was judged %s: %s",
		capture.Exit, capture.Verdict, capture.JudgeReason)
}

// requirementLines returns a line for each Requirement in contract order: green when its capture passed, green with a
// note when its capture is carried (see carried), green with a note when it was not captured and is green at the base
// run composed its batch on, and not yet green otherwise, with what the judge found of its capture when it has one (see
// judged).
func requirementLines(run store.NodeRun, rows Rows, captured map[string]store.EvidenceRun) []string {
	base := composedBase(run, rows)
	green := GreenAt(rows, base)
	lines := make([]string, 0, len(rows.Epic.Requirements))
	for _, requirement := range rows.Epic.Requirements {
		capture, ok := captured[requirement.ID]
		switch {
		case !ok && green[requirement.ID]:
			lines = append(lines, fmt.Sprintf(
				"%s green at %s; no task of this batch changes it, so it was not captured again",
				requirement.ID, baseText(rows, base),
			))
		case capture.Passed:
			lines = append(lines, requirement.ID+" green")
		case carried(capture, green[requirement.ID]):
			lines = append(lines, fmt.Sprintf(
				"%s green: the judge %s its exit-0 capture (%s), so its verdict at %s carries",
				requirement.ID,
				unshownBy(capture),
				capture.JudgeReason,
				baseText(rows, base),
			))
		default:
			lines = append(lines, requirement.ID+" not yet green"+judged(capture))
		}
	}
	return lines
}

// carried reports whether a capture carries its Requirement's earlier verdict: the capture is unshown, and the
// Requirement was green at the base its batch composed on. A carried capture passes its node, with a note
// (requirementLines).
func carried(capture store.EvidenceRun, green bool) bool {
	return green && unshown(capture)
}

// judgeless reports whether a capture ran and exited 0 without timing out, yet the judge gave it no verdict.
func judgeless(capture store.EvidenceRun) bool {
	return ranClean(capture) && capture.Verdict == ""
}

// unshown reports whether a capture ran and exited 0 without timing out, and shows nothing about whether its
// Requirement holds: the judge gave it no verdict, or found it undetermined.
func unshown(capture store.EvidenceRun) bool {
	return ranClean(capture) && (capture.Verdict == "" || capture.Verdict == evidence.VerdictUndetermined)
}

// ranClean reports whether a capture ran and exited 0 without timing out.
func ranClean(capture store.EvidenceRun) bool {
	return capture.NotCaptured == "" && !capture.TimedOut && capture.Exit == 0
}

// unshownBy names what the judge did of an unshown capture, as a carried line says it: it found the capture
// undetermined, or it gave the capture no verdict.
func unshownBy(capture store.EvidenceRun) string {
	if capture.Verdict == evidence.VerdictUndetermined {
		return "found undetermined"
	}
	return "gave no verdict on"
}

// settle ends an integrate run once its refs are checked: failed with its causes when there are any, and advanced
// otherwise. The output is the causes or the lines, then the left-out lines.
func settle(run store.NodeRun, causes, lines, leftOut []string) Action {
	if !run.RefsChecked {
		return Action{Kind: ActRefs}
	}
	if len(causes) > 0 {
		return Action{Kind: ActEnd, Outcome: outcomeFailed, Output: outputOf(causes, leftOut)}
	}
	return Action{Kind: ActAdvance, Output: outputOf(lines, leftOut)}
}

// outputOf returns lines, then leftOut, one per line.
func outputOf(lines, leftOut []string) string {
	return strings.Join(append(slices.Clone(lines), leftOut...), "\n")
}

// GreenAt reads proof at a revision from evidence amendments and take main captures.
// Integration advances work without proving Requirements. The release checks them.
func GreenAt(rows Rows, revision string) map[string]bool {
	return greenAt(rows, revision, make(map[string]map[string]bool))
}

// greenAt is GreenAt, with known holding what it found at each revision it read. A revision being read is known as empty
// until it is read, so a base that leads back to it ends the walk.
func greenAt(rows Rows, revision string, known map[string]map[string]bool) map[string]bool {
	if green, ok := known[revision]; ok {
		return green
	}
	green := make(map[string]bool)
	known[revision] = green
	for _, run := range rows.Runs {
		if run.Kind == kindTakeMain && (run.Outcome == outcomePassed || failedRun(run)) && run.Revision == revision {
			runGreen(rows, run, known, green)
		}
	}
	for _, requirement := range itemRequirements(rows.Epic.Requirements) {
		if amendedGreen(rows, requirement.ID, revision) {
			green[requirement.ID] = true
		}
	}
	return green
}

// runGreen follows take main's base only to resolve a carried verdict. A capture
// that failed or never ran gives no proof, even if the previous revision was green.
func runGreen(rows Rows, run store.NodeRun, known map[string]map[string]bool, green map[string]bool) {
	for _, requirement := range itemRequirements(rows.Epic.Requirements) {
		capture, end := evidenceChain(run, rows.Evidence, captureWork(requirement.ID))
		if end.outcome == chainNone {
			continue
		}
		if capture.Passed || (judgeless(capture) && run.Outcome == outcomePassed) ||
			(unshown(capture) && baseGreen(rows, run, known)[requirement.ID]) {
			green[requirement.ID] = true
		}
	}
}

// failedRun reports whether run ended failed, as an integrate run whose captures or Done gates did not all pass does.
func failedRun(run store.NodeRun) bool {
	return run.Outcome == outcomeFailed && run.State == store.NodeEnded
}

// baseGreen returns the Requirements green at the base of a take main run, as its result names it.
// A run whose result names no base, or names its own revision, has none.
func baseGreen(rows Rows, run store.NodeRun, known map[string]map[string]bool) map[string]bool {
	base := resultBase(run)
	if base == "" || base == run.Revision {
		return map[string]bool{}
	}
	return greenAt(rows, base, known)
}

// amendment returns the latest evidence amendment of Requirement id that is capturing or applied, and whether there is
// one whose new item the Requirement now holds. Its runs are the proof of that item that the amendment ran: its red at
// the epic's base and, once the stored base had moved past the base, its green and reproduction at that stored base.
func amendment(rows Rows, id string) (store.EvidenceAmendment, bool) {
	i := slices.IndexFunc(rows.Epic.Requirements, func(requirement store.ChangeRequirement) bool {
		return requirement.ID == id
	})
	if i < 0 {
		return store.EvidenceAmendment{}, false
	}
	item := rows.Epic.Requirements[i].Item
	for _, amended := range slices.Backward(rows.Epic.Amendments) {
		applied := amended.State == store.AmendmentCapturing || amended.State == store.AmendmentApplied
		if amended.Requirement != id || !applied {
			continue
		}
		return amended, evidence.Current(item, amended.Item)
	}
	return store.EvidenceAmendment{}, false
}

// amendedGreen reports whether the amendment of Requirement id ran its green run at revision and that run passed.
func amendedGreen(rows Rows, id, revision string) bool {
	amended, ok := amendment(rows, id)
	if !ok || amended.GreenRun == "" || amended.StoredBase != revision {
		return false
	}
	green, found := evidenceByID(rows.Evidence, amended.GreenRun)
	return found && green.Phase == evidence.PhaseGreen && green.Revision == revision && green.Passed
}

// MetAtBase returns the Requirements that an evidence node at base found met at the epic's base: each whose red run at
// the attempt of the node run was judged holding, in contract order. The node's other red runs must have passed, so a
// node that failed for any other reason returns none. That red run is the one the rerun chain decides on, as
// Evidence.Decide reads it. A Requirement marked read after release has no red run at base, so it is not read.
func MetAtBase(node Node, rows Rows) []string {
	var met []string
	for _, requirement := range preReleaseItems(rows.Epic.Requirements) {
		red, end := evidenceChain(node.Run, rows.Evidence, requirement.ID)
		if end.outcome != chainEnded || red.Phase != evidence.PhaseRed {
			return nil
		}
		if red.Passed {
			continue
		}
		if red.Verdict != evidence.VerdictHolds {
			return nil
		}
		met = append(met, requirement.ID)
	}
	return met
}

// hasItem reports whether a Requirement names an evidence item.
func hasItem(requirement store.ChangeRequirement) bool {
	return !reflect.ValueOf(requirement.Item).IsZero()
}

// gapHeld reports whether a task whose status is taskGap claims Requirement id among tasks.
func gapHeld(tasks []store.ChangeTask, id string) bool {
	return slices.ContainsFunc(tasks, func(task store.ChangeTask) bool {
		return task.Status == taskGap && slices.Contains(task.Requirements, id)
	})
}

// isTestItem reports whether a Requirement names a test item.
func isTestItem(requirement store.ChangeRequirement) bool {
	return requirement.Item.Kind == evidence.KindTest
}

// testRequirements returns the Requirements that name a test item, in contract order.
func testRequirements(requirements []store.ChangeRequirement) []store.ChangeRequirement {
	var tests []store.ChangeRequirement
	for _, requirement := range requirements {
		if isTestItem(requirement) && !requirement.Item.AfterRelease {
			tests = append(tests, requirement)
		}
	}
	return tests
}

// captureWork names the work of the capture of Requirement id, reproWork the work of its reproduction, and rerunWork the
// work of a rerun of part.
func captureWork(id string) string {
	return "capture " + id
}

func reproWork(id string) string {
	return "repro " + id
}

func rerunWork(part string) string {
	return part + " rerun"
}

// runWork returns the work of the k-th run of part: part itself for the first run, and each rerun adds a rerun to the work
// before it.
func runWork(part string, k int) string {
	for range k {
		part = rerunWork(part)
	}
	return part
}

// checkByID returns the check with id among checks.
func checkByID(checks []store.NodeCheck, id string) (store.NodeCheck, bool) {
	i := slices.IndexFunc(checks, func(check store.NodeCheck) bool { return check.ID == id })
	if i < 0 {
		return store.NodeCheck{}, false
	}
	return checks[i], true
}

// evidenceByID returns the evidence run with id among runs.
func evidenceByID(runs []store.EvidenceRun, id string) (store.EvidenceRun, bool) {
	i := slices.IndexFunc(runs, func(run store.EvidenceRun) bool { return run.ID == id })
	if i < 0 {
		return store.EvidenceRun{}, false
	}
	return runs[i], true
}
