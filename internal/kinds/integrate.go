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

// The kind names the integrate rules read node runs by. kindLegacySync is the kind of a sync run an earlier orreryd
// stored: one that ended passed still checked its revision as an integrate run does (integrated).
const (
	kindEvidence   = "evidence"
	kindIntegrate  = "integrate"
	kindLegacySync = "sync"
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

// Integrate is the integrate kind. Its run composes a batch of accepted tasks on the stored base into a candidate, has
// a verification step choose which of the epic's Done gates run and which Requirements are captured there
// (batchVerification), runs the gates it chose, captures at the candidate each Requirement a task of the batch claims
// or contributes to (batchRequirements) and each the choice adds, reproduces selected tests at the epic's base
// and has the item's judge rule on each reproduction that passed there (reproJudges), and then ends red or advances the
// epic to the candidate. A Requirement the batch did not capture keeps the green it had at the base the batch composed
// on (GreenAt).
//
// Ordinary is the private ordinary delivery's integrate (ordinary.go): its batch and each conflicting round record the
// planner's own verification selection in place of a verification step and run the Done gates it settles to, and the
// batch captures nothing and reproduces the selected tests on the base for independent review. A reproduction that did
// not complete fails the batch (plannedOutcome); otherwise it advances, asserting no Requirement: the release proves
// them.
type Integrate struct {
	Ordinary bool
}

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
// batch's verification choice, then walks the Done gates the choice runs, then the captures of the Requirements the
// batch touched and those the choice adds, then the reproductions of the test items and then the judges of the
// reproductions that exited 0 without timing out, and settles the run on what the gates and captures found. Its output
// ends with the choice's lines (VerificationLines). An ordinary run (Integrate.Ordinary) fails with why when the
// planner chose no verification, and after its gates captures nothing: it reproduces the selected tests and fails when
// one did not complete, and otherwise advances (plannedOutcome).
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
	verified, act, settled := batchVerification(run, rows, k.Ordinary)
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
	if k.Ordinary {
		// The writer's baseline predates its tests. Replay the integrated
		// tests on the base before commissioning independent review.
		tests := verified.reproductionTests(rows.Epic.Requirements)
		if act, settled = reproductions(run, rows, tests); !settled {
			return act
		}
		return plannedOutcome(run, rows, tests, leftOut)
	}
	floor := batchRequirements(run, rows)
	captured, act, settled := captures(run, rows, chosenRequirements(rows, floor, floor, verified))
	if !settled {
		return act
	}
	tests := verified.reproductionTests(rows.Epic.Requirements)
	if act, settled = reproductions(run, rows, tests); !settled {
		return act
	}
	if act, settled = reproJudges(run, rows, tests); !settled {
		return act
	}
	return settle(run, captureCauses(run, rows, captured), requirementLines(run, rows, captured), leftOut)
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

// roundChecks decides the verification choice of a merged round's commit, its record's head (roundVerification), and
// then the Done gates it runs and the captures of the round's floor (roundRequirements), of every Requirement that
// names an evidence item when the choice fell back, and of the Requirements it adds, each under an id of the round's
// own (roundRun). A failure ends the round as TaskFail, with the failure's signature as its third item, and its detail
// and the choice's lines as the Output the next round reads. Once they all pass, the round composes its task
// (TaskCompose). An ordinary round reads the planner's selection, captures nothing, and ends the whole run failed with
// why when the planner chose no verification, since no round of it can be checked.
func (k Integrate) roundChecks(
	run store.NodeRun, rows Rows, seq, round int64, record store.IntegrateRound,
) (Action, bool) {
	verified, act, settled := roundVerification(run, rows, seq, round, k.Ordinary)
	if !settled {
		act.Revision = record.Head
		return act, false
	}
	if verified.Unplanned != "" {
		return settle(run, []string{unplannedCause(verified)}, nil, VerificationLines(verified)), false
	}
	var requirements []store.ChangeRequirement
	if !k.Ordinary {
		requirements = chosenRequirements(
			rows, roundRequirements(run, rows, seq), itemRequirements(rows.Epic.Requirements), verified,
		)
	}
	checked := roundRun(run, seq, round)
	checked.Revision = record.Head
	failed, act, settled := mergedChecks(checked, rows, verified, requirements)
	switch {
	case !settled:
		act.Revision = record.Head
		return act, false
	case failed.failure != "":
		return Action{
			Kind: ActTaskIntegrator, Items: []string{TaskFail, roundItem(round), failed.signature},
			Tasks:  []int64{seq},
			Output: outputOf([]string{failed.previous}, VerificationLines(verified)),
		}, false
	}
	return Action{
		Kind: ActTaskIntegrator, Items: []string{TaskCompose, roundItem(round), record.Head}, Tasks: []int64{seq},
	}, false
}

// roundRun returns the run that round of the task integrator of the conflicting task seq checks its merged commit
// under: run with an id of the round's own, so the round's Done gates and captures have ids of their own.
func roundRun(run store.NodeRun, seq, round int64) store.NodeRun {
	checked := run
	checked.ID = fmt.Sprintf("%s-task-%d-%d", run.ID, seq, round)
	return checked
}

// mergedChecks walks the epic's Done gates that chosen runs and then the captures of requirements at the revision of
// checked, the commit a round of the task integrator made, under checked's id. Until they settle it returns the action
// the first one that is not decided asks for. Once they settle, the roundFailure is zero when every gate that ran
// passed and no capture failed. Otherwise its failure is the reason of the first gate that failed, or of the captures
// that failed, its previous is what that failure was, with the gate's exit, its triage's line and output tails, or each
// capture's verdict, as the next round of the task integrator reads it, and its signature is gateSignature's or
// captureSignature's. A gate is triaged before it fails, under checked's id
// (gateCheck). A capture fails as an integrate run's does (captureCauses): it was not captured or not judged, or its
// Requirement was green at the base the batch composed on and its capture does not pass at the commit.
func mergedChecks(
	checked store.NodeRun, rows Rows, chosen Verification, requirements []store.ChangeRequirement,
) (roundFailure, Action, bool) {
	gate, act, settled := doneGates(checked, rows, chosen, "")
	if !settled {
		return roundFailure{}, act, false
	}
	if gate.name != "" {
		return roundFailure{
			failure:   fmt.Sprintf("done gate %s did not pass at %s", gate.name, checked.Revision),
			previous:  gateFailure(checked.Revision, gate, rows.Triages),
			signature: gateSignature(gate),
		}, Action{}, true
	}
	captured, act, settled := captures(checked, rows, requirements)
	if !settled {
		return roundFailure{}, act, false
	}
	failed := captureFailuresOf(checked, rows, captured)
	if len(failed) == 0 {
		return roundFailure{}, Action{}, true
	}
	return roundFailure{
		failure: fmt.Sprintf(
			"%s at %s",
			strings.Join(captureCauses(checked, rows, captured), "; "),
			checked.Revision,
		),
		previous:  captureFailures(checked, rows, captured),
		signature: captureSignature(failed),
	}, Action{}, true
}

// roundFailure is what failed at the commit of a round of the task integrator, as mergedChecks finds it: failure, its
// one line, previous, what the next round reads, and signature, what failed with no free text in it, as later rounds
// compare it (sameRound). A zero roundFailure is a commit whose checks passed.
type roundFailure struct {
	failure, previous, signature string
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

// captureSignature returns what failed captures are, as rounds compare them: `captures ` and, for each, its Requirement
// id and `failed` or `regressed`, joined with `, `, in contract order.
func captureSignature(failed []captureFailure) string {
	parts := make([]string, 0, len(failed))
	for _, capture := range failed {
		kind := "failed"
		if capture.regressed {
			kind = "regressed"
		}
		parts = append(parts, capture.id+" "+kind)
	}
	return "captures " + strings.Join(parts, ", ")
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

// captureFailures returns one line for each capture at the revision of checked, the commit of a round of the task
// integrator, that captureCauses finds failing: one that was not captured, with why, one that was not judged, and one
// whose Requirement was green at the base the batch composed on and whose capture does not pass, with its exit, its
// verdict and its judge's reason. A carried capture writes no line, and neither does a Requirement the round's
// verification did not capture.
func captureFailures(checked store.NodeRun, rows Rows, captured map[string]store.EvidenceRun) string {
	revision := checked.Revision
	base := composedBase(checked, rows)
	green := GreenAt(rows, base)
	var lines []string
	for _, requirement := range itemRequirements(rows.Epic.Requirements) {
		capture, ok := captured[requirement.ID]
		if !ok || carried(capture, green[requirement.ID]) {
			continue
		}
		switch {
		case capture.NotCaptured != "":
			line := fmt.Sprintf("The capture of %s did not run on commit %s: %s",
				requirement.ID, revision, capture.NotCaptured)
			if _, end := evidenceChain(checked, rows.Evidence, captureWork(requirement.ID)); end.stalled != "" {
				line += "; " + end.stalled
			}
			lines = append(lines, line+".")
		case capture.Verdict == "":
			lines = append(lines, fmt.Sprintf("The capture of %s on commit %s was not judged.",
				requirement.ID, revision))
		case green[requirement.ID] && !capture.Passed:
			lines = append(lines, fmt.Sprintf(
				"%s was green at %s, and its capture on commit %s exited %d and was judged %s: %s",
				requirement.ID, baseText(rows, base), revision, capture.Exit, capture.Verdict, capture.JudgeReason))
		}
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

// batchRequirements returns the Requirements that name an evidence item and are not marked read after release, in
// contract order, that a task the integrate run composed claims or contributes to, or that a task of a failed batch its
// base holds does (failedBelow): the Requirements its candidate changed since the stored base. Those are captured at its
// candidate whatever its verification chooses, which may add others (chosenRequirements); every other keeps the green
// it had at the base the batch composed on. A result whose composed tasks do not decode, or whose base failedBelow
// cannot account for, returns every Requirement that names an item and is not marked read after release, since a change
// nothing is known of could have changed any of them.
func batchRequirements(run store.NodeRun, rows Rows) []store.ChangeRequirement {
	items := preReleaseItems(rows.Epic.Requirements)
	seqs, err := composedSeqs(run.Result)
	if err != nil {
		return items
	}
	below, known := failedBelow(run, rows)
	if !known {
		return items
	}
	seqs = append(seqs, below...)
	touched := make(map[string]bool)
	for _, task := range rows.Epic.Tasks {
		if !slices.Contains(seqs, task.Seq) {
			continue
		}
		for _, id := range slices.Concat(task.Requirements, task.Contributes) {
			touched[id] = true
		}
	}
	return slices.DeleteFunc(items, func(requirement store.ChangeRequirement) bool { return !touched[requirement.ID] })
}

// failedBelow returns the tasks that the failed batches between the stored base and the base run composed on composed,
// and whether that base is accounted for. A batch that fails does not move the stored base, yet the next batch composes
// on its candidate (the epic's batch base), so the work of its tasks reaches the next candidate with no batch of its own
// to vouch for it there. The walk starts at the base run's result names and steps from each failed integrate or legacy
// sync run at that revision to the base its result names, collecting the tasks it composed, until it reaches the stored
// base or a revision where a run of either kind ended passed. A result that names no base composed on the stored base.
// A revision with no such run, such as the merge that joins a candidate to a stored base that moved, is not accounted
// for, and neither is a failed run whose composed tasks do not decode.
func failedBelow(run store.NodeRun, rows Rows) ([]int64, bool) {
	below, known := failedChain(run, rows)
	if !known {
		return nil, false
	}
	var seqs []int64
	for _, failed := range below {
		composed, err := composedSeqs(failed.Result)
		if err != nil {
			return nil, false
		}
		seqs = append(seqs, composed...)
	}
	return seqs, true
}

// failedChain returns the failed runs failedBelow walks, in walk order, and whether the walk accounted for run's base:
// it reached the stored base or a revision where a run passed. A walk that meets a revision it cannot account for, or
// a failed run whose composed tasks do not decode, stops there and returns the runs it met before. Each run returned is
// one whose candidate run's candidate holds, since run composed on it or on a candidate composed on it, so the tasks it
// composed reach run's candidate however the walk ended. The walk does not need the stored base to be the one run
// composed on: once run has advanced it ends at the base below the chain, which no run checked.
func failedChain(run store.NodeRun, rows Rows) ([]store.NodeRun, bool) {
	var chain []store.NodeRun
	seen := make(map[string]bool)
	for revision := composedBase(run, rows); revision != rows.Epic.StoredBase; {
		passed, failed := batchesAt(rows, revision)
		if passed {
			return chain, true
		}
		if seen[revision] || len(failed) == 0 {
			return chain, false
		}
		seen[revision] = true
		next := rows.Epic.StoredBase
		for _, below := range failed {
			if _, err := composedSeqs(below.Result); err != nil {
				return chain, false
			}
			chain = append(chain, below)
			if base := resultBase(below); base != "" && base != below.Revision {
				next = base
			}
		}
		revision = next
	}
	return chain, true
}

// batchesAt reports whether an integrate or legacy sync run ended passed at revision, and returns the runs of either
// kind that ended failed there.
func batchesAt(rows Rows, revision string) (bool, []store.NodeRun) {
	var failed []store.NodeRun
	for _, run := range rows.Runs {
		switch {
		case !integrated(run) || run.Revision != revision:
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
// earlier run of it did is one of them: it captured nothing, so it fails the batch, and its cause quotes its stderr and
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

// reproductions decides the reproductions of the Requirements that name a test item, once the captures have settled. A
// reproduction with no check starts, and one lost at a restart is started again as its rerun, however often
// (reproCheck). A reproduction still running makes the run wait. A reproduction's result adds no cause, so it returns
// settled once every reproduction has ended.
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

// integrated reports whether run checks a revision for the epic's stored base: an integrate run, a take main run,
// which checks its merge of origin's default branch into the stored base the same way, or a legacy sync run, which
// checked its merge of origin's main so.
func integrated(run store.NodeRun) bool {
	return run.Kind == kindIntegrate || run.Kind == kindTakeMain || run.Kind == kindLegacySync
}

// GreenAt returns the Requirements whose capture passed in a run that checks a revision for the stored base
// (integrated), an integrate, take main or legacy sync run, that ended at revision,
// passed or failed, at the run's attempt. A capture's verdict is its own: a run that failed for another Requirement's
// capture, or for a Done gate, still ran this one, and its judge ruled on it there. A rerun stands for the capture it
// reran. A passed run also holds a judgeless capture, which only the carry lets it hold, so that capture counts as
// green too (see judgeless); a failed run's judgeless capture, and a capture of either that its judge found
// undetermined, counts only when it was carried, its Requirement being green at the run's base (see unshown). A
// Requirement a passed run did not capture, since no task of its batch touched it, is green when it is green at the
// base the run composed its batch on, and so is one a failed run did not capture that no task of its batch touched
// (batchRequirements); a touched one it did not capture shows nothing there. A Requirement whose evidence amendment ran
// its green run at revision is green there too when that run passed (see amendedGreen). A run's Done gates are not
// read: a gate its verification choice skipped did not run there, and the green a run holds is its captures' and its
// base's, never its gates'.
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
		if integrated(run) && (run.Outcome == outcomePassed || failedRun(run)) && run.Revision == revision {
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

// runGreen adds to green the Requirements that run, an integrate or legacy sync run that ended, holds green (see
// GreenAt): each whose capture passed, each whose capture is judgeless in a passed run or carried in either, and
// each it did not capture that is green at its base (baseGreen), unless the run failed and its batch touched it.
func runGreen(rows Rows, run store.NodeRun, known map[string]map[string]bool, green map[string]bool) {
	passed := run.Outcome == outcomePassed
	var base, touched map[string]bool
	baseOf := func() map[string]bool {
		if base == nil {
			base = baseGreen(rows, run, known)
		}
		return base
	}
	if !passed {
		touched = make(map[string]bool)
		for _, requirement := range batchRequirements(run, rows) {
			touched[requirement.ID] = true
		}
	}
	for _, requirement := range itemRequirements(rows.Epic.Requirements) {
		capture, end := evidenceChain(run, rows.Evidence, captureWork(requirement.ID))
		if end.outcome != chainNone {
			if capture.Passed || (judgeless(capture) && passed) || (unshown(capture) && baseOf()[requirement.ID]) {
				green[requirement.ID] = true
			}
			continue
		}
		if !touched[requirement.ID] && baseOf()[requirement.ID] {
			green[requirement.ID] = true
		}
	}
}

// failedRun reports whether run ended failed, as an integrate run whose captures or Done gates did not all pass does.
func failedRun(run store.NodeRun) bool {
	return run.Outcome == outcomeFailed && run.State == store.NodeEnded
}

// baseGreen returns the Requirements green at the base an integrate run composed its batch on, as its result names it.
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

// Unbuilt returns, for each Requirement in contract order, why it lacks the proof that the epic is built: it names no
// evidence item, or it is not green at the stored base, with what the judge found of the capture that decided so when
// there is one (see failedAt and judged). Only a Requirement not green at the stored base holds the plan. A missing red
// at the epic's base, and a reproduction that is missing or that its judge ruled contradicts red (Disagreement), hold
// nothing, so neither is named. A Requirement that a task whose status is taskGap claims is not named at all: that task
// ended its ladder as a gap, and TaskGaps names it instead. A Requirement whose item is marked read after release is not
// named either, since it is left out of what must be green before release. It returns nil when every Requirement is
// green at the stored base, is held by a gap, or is marked read after release.
func Unbuilt(rows Rows) []string {
	green := GreenAt(rows, rows.Epic.StoredBase)
	var lines []string
	for _, requirement := range rows.Epic.Requirements {
		if requirement.Item.AfterRelease || gapHeld(rows.Epic.Tasks, requirement.ID) || green[requirement.ID] {
			continue
		}
		if !hasItem(requirement) {
			lines = append(lines, requirement.ID+" names no evidence item")
			continue
		}
		lines = append(lines, fmt.Sprintf(
			"%s is not green at the stored base %s%s", requirement.ID, rows.Epic.StoredBase,
			judged(failedAt(rows, requirement.ID, rows.Epic.StoredBase)),
		))
	}
	return lines
}

// Recapture returns, in contract order, the Requirements whose items the epic captures once more at its stored base
// before its plan parks it as not built. Those are the ones Unbuilt names as not green at the stored base that no
// recapture has captured there yet: a Requirement that names an item, is not held by a gap, is not marked read after
// release, and has no recapture at the stored base (store.Recaptured) that is capturing or applied. A plan keeps
// running while a recapture is capturing, as it does for any amendment under way (amending), so the plan that ends
// reads each recapture applied. It returns none while the stored base is the epic's base, where no batch has passed
// and a recapture would capture nothing (the next integrate captures there).
func Recapture(rows Rows) []string {
	stored := rows.Epic.StoredBase
	if stored == "" || stored == rows.Epic.Base {
		return nil
	}
	green := GreenAt(rows, stored)
	var ids []string
	for _, requirement := range itemRequirements(rows.Epic.Requirements) {
		skip := green[requirement.ID] || gapHeld(rows.Epic.Tasks, requirement.ID) || requirement.Item.AfterRelease
		if skip || recapturedAt(rows, requirement.ID, stored) {
			continue
		}
		ids = append(ids, requirement.ID)
	}
	return ids
}

// recapturedAt reports whether a recapture of Requirement id at revision is capturing or applied.
func recapturedAt(rows Rows, id, revision string) bool {
	return slices.ContainsFunc(rows.Epic.Amendments, func(amended store.EvidenceAmendment) bool {
		live := amended.State == store.AmendmentCapturing || amended.State == store.AmendmentApplied
		return amended.Requirement == id && store.Recaptured(amended) && amended.StoredBase == revision && live
	})
}

// failedAt returns the judged capture of Requirement id at revision that did not pass: the green run of its evidence
// amendment when that ran at revision, and otherwise the last, in run order, of its captures in the integrate and legacy
// sync runs that ended passed at revision. It returns the zero run when there is none.
func failedAt(rows Rows, id, revision string) store.EvidenceRun {
	failed := func(capture store.EvidenceRun) bool { return capture.Verdict != "" && !capture.Passed }
	if amended, ok := amendment(rows, id); ok && amended.GreenRun != "" && amended.StoredBase == revision {
		green, found := evidenceByID(rows.Evidence, amended.GreenRun)
		if found && green.Revision == revision && failed(green) {
			return green
		}
		return store.EvidenceRun{}
	}
	var last store.EvidenceRun
	for _, run := range rows.Runs {
		if !integrated(run) || run.Outcome != outcomePassed || run.Revision != revision {
			continue
		}
		capture, end := evidenceChain(run, rows.Evidence, captureWork(id))
		if end.outcome != chainNone && failed(capture) {
			last = capture
		}
	}
	return last
}

// baseReproductions returns, in run order, the reproduction of Requirement id that each integrate or legacy sync run
// which ended passed at the stored base decides on, and then the reproduction the amendment of id ran at the stored
// base, when it ran one there. A run with no reproduction of id contributes none. When the item of id is an
// amendment's, neither does a run whose capture of id is stale, since its reproduction ran the capture of an item the
// Requirement no longer holds. A rerun stands for the reproduction it reran.
func baseReproductions(rows Rows, id string) []store.NodeCheck {
	amended, isAmended := amendment(rows, id)
	var checks []store.NodeCheck
	for _, run := range rows.Runs {
		if !integrated(run) || run.Outcome != outcomePassed || run.Revision != rows.Epic.StoredBase {
			continue
		}
		if _, end := evidenceChain(run, rows.Evidence, captureWork(id)); isAmended && end.outcome == chainNone {
			continue
		}
		if check, _, ok := reproCheck(rows.Checks, run, id); ok {
			checks = append(checks, check)
		}
	}
	if !isAmended || amended.ReproCheck == "" || amended.StoredBase != rows.Epic.StoredBase {
		return checks
	}
	if check, found := checkByID(rows.Checks, amended.ReproCheck); found && check.State != store.NodeRunning {
		checks = append(checks, check)
	}
	return checks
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
