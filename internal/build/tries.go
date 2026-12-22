package build

import (
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// The kinds of failure a failureFacts holds: a check that failed, a green run that was not met, or a confirmed review
// finding.
const (
	failureCheck   = "check"
	failureGreen   = "green"
	failureFinding = "finding"
)

// verdictConfirmed is the verdict a confirmed review finding holds.
const verdictConfirmed = "confirmed"

// failureFacts is what a failed try says of how it failed, the facts a repeat of the try is read from: the kind of
// failure, its verdict, the gate or check names it failed, the test names its output names, the capture its evidence
// item runs and that capture's exit. The text of a failure, its timings, step ids, capture session ids and a model's
// wording, is never a fact: it differs on every try that fails the same way.
type failureFacts struct {
	Kind     string   `json:"kind"`
	Verdict  string   `json:"verdict"`
	Checks   string   `json:"checks"`
	Tests    []string `json:"tests"`
	Capture  string   `json:"capture"`
	Exit     int      `json:"exit"`
	TimedOut bool     `json:"timedOut,omitempty"`
	Proof    int64    `json:"proof,omitempty"`
}

// checkFacts returns the facts of the checks step failed: the check names kinds.StepSignature gives, and the test names
// failtext.FailingNames gives over the output of the checks its last round failed. A step's checks carry no exit and no
// capture, so neither is a fact of it.
func checkFacts(step store.StepRow) failureFacts {
	last := 0
	for _, check := range step.Checks {
		last = max(last, check.Round)
	}
	var output []string
	for _, check := range step.Checks {
		if check.Round == last && !check.OK {
			output = append(output, check.Stdout, check.Stderr)
		}
	}
	return failureFacts{
		Kind:   failureCheck,
		Checks: kinds.StepSignature(step),
		Tests:  failtext.FailingNames(strings.Join(output, "\n")),
	}
}

// greenFacts returns the facts of a green run that was not met: its verdict, its exit, the capture its evidence item runs
// and the test names failtext.FailingNames gives over log, that capture's log. The capture is the item's argv, which
// repeats from try to try; the run's capture session id is new on every try, so it is not a fact. argv words cannot
// hold a NUL byte, so joining them on NUL keeps two argvs apart.
func greenFacts(run store.EvidenceRun, log string) failureFacts {
	return failureFacts{
		Kind:    failureGreen,
		Verdict: run.Verdict,
		Tests:   failtext.FailingNames(log),
		Capture: strings.Join(run.Spec.Capture, "\x00"),
		Exit:    run.Exit,
	}
}

func captureFacts(check store.NodeCheck, pos int64) failureFacts {
	output := strings.Join(check.KeyLines, "\n") + "\n" + check.Stdout + "\n" + check.Stderr
	return failureFacts{
		Kind: failureGreen, Capture: strings.Join(check.Argv, "\x00"), Proof: pos,
		Tests: failtext.FailingNames(output), Exit: check.Exit, TimedOut: check.TimedOut,
	}
}

// findingFacts returns the facts of a confirmed review finding of gate: the review gate and the verdict confirmed. The
// finding's wording is never a fact, so two findings of one gate read the same.
func findingFacts(gate string) failureFacts {
	return failureFacts{Kind: failureFinding, Verdict: verdictConfirmed, Checks: gate}
}

// signatureOf returns the signature of facts: the sha256 of the facts, in hex (keyOf).
func signatureOf(facts failureFacts) string {
	return keyOf(facts)
}

// unitFailureKind returns the kind of facts the failure action ends view's try with holds: failureFinding for a
// confirmed finding that spends the try (settledFindings marks it with its move), failureCheck for an implementer step
// that ended checks_failed, and failureGreen for a green run that was not met. Any other failure, a no verdict, a
// return or a fault, has no facts a repeat is read from, so it returns "".
func unitFailureKind(view View, action Action) string {
	build := view.Task.Build
	switch {
	case action.Move.MovedBy == store.MovedByFinding:
		return failureFinding
	case action.retained != nil:
		return failureGreen
	case build.Stage == StageImplement && view.Step != nil && view.Step.End == endChecksFailed &&
		action.Reason == endText(view.Step):
		return failureCheck
	case build.Stage == StageGreen && view.ordinaryCheck != nil &&
		action.Reason == greenFailure(view.Task, ordinaryGreenFailure(*view.ordinaryCheck)):
		return failureGreen
	case build.Stage == StageGreen && view.Run != nil && action.Reason == greenFailure(view.Task, greenNotMet(*view.Run)):
		return failureGreen
	}
	return ""
}

// repeatedTries returns, in order, every try of tries that failed and ran at tree with signature. tries are the tries
// before the current one, oldest first. An empty tree or signature matches nothing, since a try that names none
// cannot be read as the same failure.
func repeatedTries(tries []store.TaskRung, tree, signature string) []store.TaskRung {
	if tree == "" || signature == "" {
		return nil
	}
	var repeated []store.TaskRung
	for _, try := range tries {
		if try.Outcome == store.RungFailed && try.Tree == tree && try.Signature == signature {
			repeated = append(repeated, try)
		}
	}
	return repeated
}

// correctable reports whether view's failed try goes back to its engineer without an orchestrator turn: it ended on a
// confirmed finding or a failed capture (View.failedCapture), and no earlier try of the task failed the same way, at any
// tree. A failure that comes back after a correction is no progress, so the orchestrator decides it, as it does a
// timeout, a failed step and every other failure that names no defect.
func correctable(view View) bool {
	ended, ok := failedTry(view.Task)
	if !ok || ended.Signature == "" || (!view.failedCapture && !failedOnFinding(view, ended)) {
		return false
	}
	return !slices.ContainsFunc(view.Task.Rungs, func(try store.TaskRung) bool {
		return try.Rung < ended.Rung && try.Signature == ended.Signature
	})
}

// failedTry returns the try task's build is on, and whether it ended failed.
func failedTry(task store.ChangeTask) (store.TaskRung, bool) {
	rung := store.RungOf(task.Build)
	for _, try := range task.Rungs {
		if try.Rung == rung {
			return try, try.Outcome == store.RungFailed
		}
	}
	return store.TaskRung{}, false
}

// failedOnFinding reports whether ended, the failed try of view's task, ended on a confirmed finding of the gate its
// build is on. A try's own MovedBy names what ended the try before it, so its signature is what tells.
func failedOnFinding(view View, ended store.TaskRung) bool {
	pos := view.Task.Build.GatePos
	return pos >= 0 && pos < int64(len(view.ReviewGates)) &&
		signatureOf(findingFacts(view.ReviewGates[pos])) == ended.Signature
}

// failedCaptureOf reports whether ended, a failed try of task, ended on a green receipt among checks whose command ran
// and failed. The receipt must be the one ended's signature was taken from. A timeout shows no defect.
func failedCaptureOf(checks []store.NodeCheck, task store.ChangeTask, ended store.TaskRung) bool {
	check, pos, failed := store.FailedCandidate(checks, task, ended.Tree)
	return failed && !check.TimedOut && signatureOf(captureFacts(check, pos)) == ended.Signature
}

// correct returns the action that starts the next try of view's task with the same writer and spec. It decides nothing,
// so it records no decision and counts none. The decisions carried out before it still count against a repeat.
func correct(view View) Action {
	build := view.Task.Build
	next := store.ClimbedBuild(build, store.RungOf(build)+1, correction(view))
	next.Decided = sampled(build.Decided)
	return Action{
		Kind: ActTry, Next: next, Reason: build.Failure,
		// Stored only when the kept work could not move and the version names its ref (withCarryNote).
		Version: store.TaskVersionInput{Source: store.SourceCarry, Reason: "the engineer corrects its failed try"},
	}
}

// correction returns the failure the engineer is briefed with: the try's, and where each confirmed finding is and what
// shows it, since no orchestrator restates them.
func correction(view View) string {
	text := view.Task.Build.Failure
	for _, finding := range reviewFindings(view) {
		if finding.Result != resultConfirmed {
			continue
		}
		text += fmt.Sprintf("\n%s at %s: %s", finding.ID, finding.Location, finding.Evidence)
		if finding.Reason != "" {
			text += "\nVerified: " + finding.Reason
		}
	}
	return store.CapTurnText(text)
}
