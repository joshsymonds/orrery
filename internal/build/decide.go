package build

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// statusNeedsContext is the status of an implementer return that asks for context the task does not have.
const statusNeedsContext = "needs_context"

// Summary and Commit are only present on historical returns.
type implementerReturn struct {
	Status        string               `json:"status"`
	Question      string               `json:"question"`
	Reason        string               `json:"reason"`
	GateChanges   []store.GateChange   `json:"-"`
	DeclaredFiles []store.DeclaredFile `json:"-"`
	Summary       string               `json:"summary"`
	Commit        string               `json:"commit"`
}

// implementerCheck runs after provider omissions are restored, upkeep is separated
// and the closed schema has checked types. An empty inactive field is still present.
func implementerCheck(_ context.Context, value json.RawMessage) []string {
	ret, fields, ok := decodeImplementerReturn(value)
	if !ok {
		return []string{"return a valid implementer response"}
	}
	var failures []string
	if ret.Status == statusNeedsContext {
		if ret.Question == "" {
			failures = append(failures, "needs_context requires a nonblank question about the missing input")
		}
	} else if fields["question"] != nil {
		failures = append(failures, "omit question unless status is needs_context")
	}
	if ret.Status == statusBlocked {
		if strings.TrimSpace(ret.Reason) == "" {
			failures = append(failures, "blocked requires a nonblank reason explaining what prevents completion")
		}
	} else if ret.Status == statusNeedsContext && fields["reason"] != nil {
		failures = append(failures, "omit reason when requesting context")
	}
	check := func(name string, files []store.DeclaredFile) {
		seen := make(map[string]bool)
		for i, file := range files {
			if why := evidence.FileRefusal(file.Path); why != "" {
				failures = append(failures, fmt.Sprintf("%s[%d].path: %s", name, i, why))
			} else if seen[file.Path] {
				failures = append(failures, fmt.Sprintf("%s[%d].path: give one reason per path", name, i))
			}
			seen[file.Path] = true
			if strings.TrimSpace(file.Reason) == "" {
				failures = append(failures, fmt.Sprintf("%s[%d].reason: explain why this file is needed", name, i))
			}
		}
	}
	check("declared_files", ret.DeclaredFiles)
	changes := make([]store.DeclaredFile, len(ret.GateChanges))
	for i, file := range ret.GateChanges {
		changes[i] = store.DeclaredFile(file)
	}
	check("gate_changes", changes)
	return failures
}

// Decide returns the next action for an open task from its view. A stopped build waits until the owner releases it, and
// a parked build waits until the epic is unparked or the park of its own task is released. A waiting build waits until
// the tasks it waits for are integrated (decideWait), and an asked build until its question is answered (decideAsked).
// A planner retry clears past decisions and no verdicts, except a rejected assessment whose diagnostic must reach
// the verifier on the same receipt or an unresolved identification of that receipt.
// A task whose try waits for its change of approach before its first unit (approachAwaited),
// and a task with a checking version moves to red before its implementer (checkingDue). A unit an
// infrastructure failure reran waits out its rerun's wait before it begins (faultWaiting). An ordinary red or green
// unit is decided by its engine-run capture (decideOrdinary). Every other build is decided by its stage (decideStage).
func Decide(view View) Action {
	build := view.Task.Build
	switch build.Held {
	case HeldWaiting:
		return decideWait(view)
	case HeldAsked:
		return decideAsked(view)
	case HeldStopped:
		if unitStopped(view) {
			return Action{Kind: ActNone}
		}
		return releaseHold(build)
	case HeldParked:
		return decideParked(view)
	}
	if approachAwaited(view) {
		return Action{Kind: ActNone}
	}
	if checkingDue(view) {
		build.ClearGreenProofs()
		build.Stage = StageRed
		build.Step = ""
		build.NoVerdicts = ""
		return Action{Kind: ActMove, Next: build}
	}
	if action, waiting := faultWaiting(view); waiting {
		return action
	}
	if len(view.baselines) > 0 {
		return decideBaselines(view)
	}
	if view.staged {
		return decideStagedProof(view)
	}
	return decideStage(view)
}

func decideParked(view View) Action {
	build := view.Task.Build
	if view.Parked || view.TaskParked {
		return Action{Kind: ActNone}
	}
	build.Decided = releasedDecisions(build)
	if pendingAssessment(view) != nil || pendingIdentification(view) != "" {
		build.Held = ""
		return Action{Kind: ActMove, Next: build}
	}
	build.NoVerdicts = ""
	if retainedBaseline(view) {
		build.Held = ""
		return Action{Kind: ActMove, Next: build}
	}
	return releaseHold(build)
}

func decideStagedProof(view View) Action {
	build := view.Task.Build
	if unitStopped(view) {
		return Action{Kind: ActNone}
	}
	if view.Task.RunItem(build.Stage).AfterRelease {
		// Advance without a run. Keep the slot unoccupied until release.
		if build.Stage == StageRed {
			return redOutcome(view, &store.EvidenceRun{}, "")
		}
		return Action{Kind: ActMove, Next: afterGreen(view.Task, &store.EvidenceRun{})}
	}
	if view.proofWaiting {
		return Action{Kind: ActNone}
	}
	if view.assessment != nil {
		return parkAssessment(view)
	}
	if view.proofPark != "" {
		build.NoVerdicts = ""
		if build.Stage == StageRed && view.ordinaryCheck != nil {
			build.NoVerdicts = withSeen("", view.ordinaryCheck.ID, baselineRefusalKey(view))
		} else if view.identifyAfter != "" {
			build.NoVerdicts = withSeen("", view.identifyAfter, identificationKey(view))
		}
		build.Held = HeldParked
		return Action{Kind: ActPark, Next: build, Reason: view.proofPark}
	}
	if build.Stage == StageGreen {
		if view.proofFailure != "" {
			return spend(view, greenFailure(view.Task, view.proofFailure))
		}
		if view.ordinaryCheck == nil && view.Run == nil {
			return greenStart(view)
		}
	}
	return decideStage(view)
}

// decideStage returns the action for a build that no hold or approach move decides, by its stage. A fresh task starts at
// red, or at implement when it is closure-kind, since a closure-kind task runs no red and no green.
func decideStage(view View) Action {
	if ordinaryUnit(view) {
		return decideOrdinary(view)
	}
	switch view.Task.Build.Stage {
	case "":
		return decideFresh(view)
	case StageRed:
		return decideRed(view)
	case StageImplement:
		return decideImplement(view)
	case StageOrchestrate:
		return decideOrchestrate(view)
	case StageGreen:
		return decideGreen(view)
	case StageReview:
		return decideReview(view)
	case StageVerify:
		return decideVerify(view)
	case StageDesign:
		return decideDesign(view)
	}
	return Action{Kind: ActNone}
}

// environmentRepeated returns the id of the first of Earlier, the runs of view's unit at its earlier reruns, that the unit's
// run repeats, having exited store.EnvironmentExit the same way (store.EnvironmentRepeatedRun), and "" when none does.
func (view View) environmentRepeated() string {
	if view.Run == nil {
		return ""
	}
	for _, earlier := range view.Earlier {
		if store.EnvironmentRepeatedRun(*view.Run, earlier) {
			return earlier.ID
		}
	}
	return ""
}

// reproEnvironmentRepeated returns the id of the first of ReproEarlier, the reproductions of view's unit at its earlier reruns,
// that the unit's reproduction repeats, having exited store.EnvironmentExit the same way (store.EnvironmentRepeated),
// and "" when none does.
func (view View) reproEnvironmentRepeated() string {
	if view.Repro == nil {
		return ""
	}
	for _, earlier := range view.ReproEarlier {
		if store.EnvironmentRepeated(*view.Repro, earlier) {
			return earlier.ID
		}
	}
	return ""
}

// releaseHold returns the action that releases a held build: it runs its unit again, with no held state.
func releaseHold(build store.TaskBuild) Action {
	build.Held = ""
	build.Rerun++
	return Action{Kind: ActMove, Next: build}
}

// decideFresh returns the action for a task with no stage: it starts at red, once the epic is running and the branch
// exists. A closure-kind task runs no red and no green, so it starts at implement, as attempt 1, or on the try a
// fail_task ended it on before it started. Its base is the epic's
// candidate when the epic has one (a red batch's fixes start from it), and otherwise the branch tip.
func decideFresh(view View) Action {
	if unitStopped(view) || view.Branch == "" {
		return Action{Kind: ActNone}
	}
	build := view.Task.Build
	build.Stage = StageRed
	if view.Task.Evidence.Kind == evidence.KindClosure {
		build.Stage = StageImplement
		build.Attempt = max(build.Attempt, 1)
	}
	build.Base = view.Branch
	if view.Candidate != "" {
		build.Base = view.Candidate
	}
	return Action{Kind: ActMove, Next: build}
}

// decideRed returns the action for the red unit: its evidence run at the base, once it has ended. A red run that exited
// store.EnvironmentExit reruns the unit, or hands it to the planner when it repeated an earlier run of the unit, as
// environmentRerun decides. A run whose judge gave no verdict reruns the unit while it differs from every earlier no
// verdict of the unit (noVerdictRerun, runNoVerdictKey). Any other red run is judged for its note (redOutcome): red is
// not a gate, so a run whose conclusion holds at the base, that was not captured, that its judge found undetermined, or
// whose judge gave no verdict as an earlier run's did, passes into implement with its outcome recorded as a note.
func decideRed(view View) Action {
	build := view.Task.Build
	run := view.Run
	if run == nil {
		if unitStopped(view) {
			return Action{Kind: ActNone}
		}
		return Action{
			Kind: ActStartRun, Phase: StageRed, Revision: build.Base,
			ID: RunID(unitScope(view.Epic, view.Task), view.Task, StageRed, build.Attempt, build.Rerun),
		}
	}
	if run.Ended.IsZero() {
		return Action{Kind: ActNone}
	}
	if store.EnvironmentExited(run.Exit, run.TimedOut) {
		return environmentRerun(view, StageRed+" capture", view.environmentRepeated(), "not captured: "+run.NotCaptured)
	}
	if run.NotCaptured != "" {
		return redOutcome(view, run, "not captured: "+run.NotCaptured)
	}
	if run.Verdict == "" {
		action, earlier, again := noVerdictRerun(view, run.ID, runNoVerdictKey(view, run))
		if again {
			return action
		}
		return redOutcome(view, run, runRepeated(earlier, run))
	}
	if run.Verdict == evidence.VerdictUndetermined {
		return redOutcome(view, run,
			"the judge could not tell whether the conclusion holds at the base: "+run.JudgeReason)
	}
	if !run.Passed {
		return redOutcome(view, run, fmt.Sprintf("the conclusion holds at the base (exit %d)", run.Exit))
	}
	return redOutcome(view, run, "")
}

// redOutcome returns the action for a red run that ended, for outcome: what the run gave, as a note's text, or empty
// when red holds at the base and there is nothing to note. The build keeps the run and moves to the next proof or to
// implement after the last. A checking version applies whatever red gave (settleVersion). Its final note lands first,
// on a move that keeps the build at red, so the settle follows on the next pass once the note is kept.
func redOutcome(view View, run *store.EvidenceRun, outcome string) Action {
	build := view.Task.Build
	build.KeepProof(run.ID)
	return redAdvance(view, build, outcome)
}

// redAdvance returns the action that moves build, view's build with the red just decided kept as its proofs keep it,
// on from red, for outcome, as redOutcome describes.
func redAdvance(view View, build store.TaskBuild, outcome string) Action {
	note := ""
	if outcome != "" {
		note = fmt.Sprintf("%s red: %s", proofLabel(view.Task), outcome)
	}
	build.NoVerdicts = ""
	version, checking := view.Task.Checking()
	// A refreshed base must not resume the engineer step from before the refresh.
	if !checking && build.After == "" {
		build.Rerun = 0
	}
	if build.ProofPos < int64(len(view.Task.AdditionalEvidence)) {
		build.ProofPos++
	} else {
		build.ProofPos = 0
		build.Stage = StageImplement
		if checking {
			return settleVersion(view, build, version, note)
		}
		build.Attempt = max(build.Attempt, 1)
	}
	if note == "" {
		return Action{Kind: ActMove, Next: build}
	}
	return noted(view, build, note)
}

// settleVersion applies the checking version only after the last red. Keep its rerun so an orchestrator's re-brief
// cannot resume the old implementer step. The version records the primary red; the build keeps the whole set.
func settleVersion(view View, build store.TaskBuild, version store.TaskVersion, note string) Action {
	if note != "" && !slices.Contains(view.Task.Notes, note) {
		return noted(view, view.Task.Build, note)
	}
	build.Step = ""
	settle := store.TaskVersionSettle{Version: version.Version, State: store.VersionApplied, RedRun: build.RedRun}
	if view.Task.Build.ProofPos == 0 && view.ordinaryCheck != nil {
		settle.RedRun = view.ordinaryCheck.ID
	} else if len(view.ordinaryReds) > 0 {
		settle.RedRun = view.ordinaryReds[0].ID
	}
	return Action{Kind: ActSettleVersion, Next: build, Settle: &settle}
}

// silentSpend returns the action for an implementer step whose return gave no verdict for reason. Its no verdict is not
// counted: it is compared with each earlier no verdict of the implementer since the build moved onto it or onto new
// input for it (noVerdictRerun), by a key of engine facts alone, the attempt and spec version, the step's end and status
// and the HEAD of its worktree (implementerNoVerdictKey). A no verdict whose key is none of theirs reruns the unit, since
// something changed: a new commit, another end or status, another try or another spec. One whose key is one of theirs,
// the same end and status at the same commit, ends the try, with that fact in its failure.
func silentSpend(view View, reason string) Action {
	action, earlier, again := noVerdictRerun(view, view.Step.ID, implementerNoVerdictKey(view))
	if again {
		return action
	}
	return spend(view, fmt.Sprintf(
		"%s implement gave no verdict, ending as %s did, with the same status and no change to its worktree's tree "+
			"since, at tree %s: %s", taskLabel(view.Task.Seq), earlier, view.Tree, reason,
	))
}

// implementerNoVerdictKey returns the key of the no verdict the implementer step of view gave: its end, and its status
// and the tree its worktree's HEAD holds as what it judged (noVerdictKey), so a commit that changes no file is no change. The step's reason and kept return are the model's
// wording, which differs on every try, so they are left out.
func implementerNoVerdictKey(view View) string {
	step := view.Step
	return stepNoVerdictKey(view, StageImplement, struct {
		Status string `json:"status"`
		Tree   string `json:"tree"`
	}{Status: step.Status, Tree: view.Tree}, step)
}

// decideImplement returns the action for the implement unit. Without a step, the refs are snapshotted and then the
// implementer starts. An ended step first checks the ref moves it made, and then its end: a finished return guards its
// commit before the build moves to green there, or to review for a closure-kind task, which runs no green. A step the
// engine ended failed for a fault it names reruns free (stepFault). Any other end ends the try, pauses or reruns
// the unit. A returned end, a checks_failed end whose only failed check is owned, and an escalated end, which its watch
// stopped on its evidence, are requests: the orchestrator decides them (request). A step its watch holds on an
// escalation, with no end yet, is a request too, since the watch stops its turn until the orchestrator rules
// (escalationHeld). Earlier dispatches could also ask a question on done.
func decideImplement(view View) Action {
	build := view.Task.Build
	step := view.Step
	if step == nil {
		return decideImplementStart(view)
	}
	if step.End == "" {
		if escalationHeld(step) {
			return request(view)
		}
		return Action{Kind: ActNone}
	}
	if build.Refs != "" {
		reason, tells := implementerMoves(view)
		build.Refs = ""
		return Action{Kind: ActRefs, Next: build, Reason: reason, Tells: tells}
	}
	if step.Fault != "" {
		return stepFault(view, step)
	}
	switch step.End {
	case endDone:
		return decideDone(view, step)
	case endReturned:
		return decideReturned(view, step)
	case endChecksFailed:
		if onlyOwnedFailed(step) {
			return request(view)
		}
	case enginehost.EndEscalated:
		return request(view)
	case endStopped:
		return holdStopped(build, step)
	case endEngineRestarted:
		return restartUnit(view)
	}
	return spend(view, endText(step))
}

// decideImplementStart returns the action for the implement unit with no step yet: nothing while the unit is stopped, the
// refs snapshot before the implementer starts, and then the implementer's step under its derived id.
func decideImplementStart(view View) Action {
	build := view.Task.Build
	if unitStopped(view) {
		return Action{Kind: ActNone}
	}
	if build.Refs == "" {
		return Action{Kind: ActSnapshot}
	}
	return Action{
		Kind: ActStartStep, Unit: StageImplement,
		ID: StepID(
			unitScope(view.Epic, view.Task), view.Task.Seq, StageImplement, build.Attempt, build.Rerun, 0, 0,
		),
	}
}

// finishedBuild returns the build a finished implementer's return moves to, to be guarded at its commit, or at the head
// when it made none. It moves to green, except for a closure-kind task, which runs no green: its implementer's step has
// passed the task's command gate, so it moves from its gate to review at the first gate.
func finishedBuild(view View, ret implementerReturn) store.TaskBuild {
	build := view.Task.Build
	build.ClearGreenProofs()
	build.Stage = StageGreen
	if view.Task.Evidence.Kind == evidence.KindClosure {
		build.Stage = StageReview
		build.GatePos = 0
		build.FindingPos = 0
	}
	build.Revision = view.Head
	if ret.Commit != "" {
		build.Revision = ret.Commit
	}
	build.Rerun = 0
	build.NoVerdicts = ""
	build.Step = ""
	return build
}

// finishedAction returns the action for a finished implementer's return ret: the guard of its commit, which stores
// the build with the gate-needed changes and the declared files the return adds, and grants the declared files the
// task does not own (declaredGrant). When the task may not own one of the declared files, the try ends with the
// refusal (declaredRefusal), and the commit is not guarded.
func finishedAction(view View, ret implementerReturn) Action {
	declared := mergeDeclaredFiles(nil, ret.DeclaredFiles)
	if refusal := declaredRefusal(view.Task, declared); refusal != "" {
		return spend(view, refusal)
	}
	return Action{
		Kind: ActGuard, Next: finishedBuild(view, ret),
		GateChanges: mergeGateChanges(view.Task.GateChanges, ret.GateChanges),
		Declared:    mergeDeclaredFiles(view.Task.DeclaredFiles, ret.DeclaredFiles),
		Version:     declaredGrant(view, declared),
	}
}

// mergeGateChanges returns the gate-needed changes a task declared before, with declared merged in: a declared file the
// task had not declared is added after them, in declared order, and one it had declared keeps its place and takes the
// new reason. A declared change with a blank path or reason declares nothing. It returns nil when declared adds or
// changes nothing, so the guard's write stores the build alone.
func mergeGateChanges(before, declared []store.GateChange) []store.GateChange {
	merged := slices.Clone(before)
	changed := false
	for _, change := range declared {
		change.Path, change.Reason = strings.TrimSpace(change.Path), strings.TrimSpace(change.Reason)
		if change.Path == "" || change.Reason == "" {
			continue
		}
		i := slices.IndexFunc(merged, func(held store.GateChange) bool { return held.Path == change.Path })
		switch {
		case i < 0:
			merged = append(merged, change)
			changed = true
		case merged[i].Reason != change.Reason:
			merged[i].Reason = change.Reason
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return merged
}

// mergeDeclaredFiles returns the files beyond its owned list a task declared before, with declared merged in, as
// mergeGateChanges merges gate changes: a declared file the task had not declared is added after them, in declared
// order, and one it had declared keeps its place and takes the new reason. A declared file with a blank path or reason
// declares nothing. It returns nil when declared adds or changes nothing, so the guard's write stores the build alone.
func mergeDeclaredFiles(before, declared []store.DeclaredFile) []store.DeclaredFile {
	merged := slices.Clone(before)
	changed := false
	for _, file := range declared {
		file.Path, file.Reason = strings.TrimSpace(file.Path), strings.TrimSpace(file.Reason)
		if file.Path == "" || file.Reason == "" {
			continue
		}
		i := slices.IndexFunc(merged, func(held store.DeclaredFile) bool { return held.Path == file.Path })
		switch {
		case i < 0:
			merged = append(merged, file)
			changed = true
		case merged[i].Reason != file.Reason:
			merged[i].Reason = file.Reason
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return merged
}

// declaredRefusal returns why task may not own one of declared, the declared files of a return as mergeDeclaredFiles
// gives them, or "" when it may. A file the task already owns is not refused. A file grantRefusal refuses, or one an
// orchestrator decision refused on the task, is: the try ends with a text that names each refused file and what the
// implementer can do instead, so the commit is not guarded.
func declaredRefusal(task store.ChangeTask, declared []store.DeclaredFile) string {
	var refusals []string
	for _, file := range declared {
		if slices.Contains(task.Files, file.Path) {
			continue
		}
		if reason := grantRefusal(file.Path, task, nil); reason != "" {
			refusals = append(refusals, reason)
		} else if slices.Contains(task.Refused, file.Path) {
			refusals = append(refusals, file.Path+" was refused on the task by an orchestrator decision")
		}
	}
	if len(refusals) == 0 {
		return ""
	}
	return fmt.Sprintf(
		"%s implementer declared files the task may not own: %s; take those files out of the commit, and the work in "+
			"the worktree is kept",
		taskLabel(task.Seq), strings.Join(refusals, "; "),
	)
}

// declaredGrant returns the grant of the declared files task does not own: a version, from the implementer's step, that
// adds each of them, with each file's declared reason named in its reason, and no epic decision. It returns the zero
// version when the task owns every declared file.
func declaredGrant(view View, declared []store.DeclaredFile) store.TaskVersionInput {
	var files, named []string
	for _, file := range declared {
		if slices.Contains(view.Task.Files, file.Path) {
			continue
		}
		files = append(files, file.Path)
		named = append(named, file.Path+": "+file.Reason)
	}
	if len(files) == 0 {
		return store.TaskVersionInput{}
	}
	return store.TaskVersionInput{
		Source: store.SourceGrant, Step: view.Task.Build.Step, Files: files,
		Reason: fmt.Sprintf(
			"%s implementer declared files beyond its owned files, and the task owns them now: %s",
			taskLabel(view.Task.Seq), strings.Join(named, "; "),
		),
	}
}

// A reason on done is a note. Only the controller's checks establish the candidate.
func (ret implementerReturn) completed() bool {
	return ret.Status == statusDone && ret.Commit == "" && ret.Summary == "" && ret.Question == ""
}

// completionRefusal requires the checked HEAD, then its gate. A commit whose
// capture already failed keeps that failure in place of another gate.
func completionRefusal(view View, step *store.StepRow) (Action, bool) {
	head := step.CheckedHead()
	if head == "" || head == view.Task.Build.Base || head != view.Head || step.Revision != view.Task.Build.Base {
		why := fmt.Sprintf("checked HEAD %q does not cover task base %q and current HEAD %q",
			head, view.Task.Build.Base, view.Head)
		return spend(view, why), true
	}
	if head == view.returnedHead {
		why := "The Engineer returned the refused submission " + head +
			" unchanged. Resolve the outstanding finding or revise the work before another review."
		return Action{Kind: ActFail, Reason: why, Park: why}, true
	}
	if view.unchanged != nil {
		return Action{Kind: ActFail, Reason: view.unchanged.failure(view.Task), retained: view.unchanged}, true
	}
	if len(step.Gate) != 0 {
		if gate := lastGate(*step); !gate.OK || gate.Round != step.LoopRound {
			return spend(view, "missing passing task gate for HEAD "+head), true
		}
	}
	return Action{}, false
}

// decideDone guards only the candidate checked in the final round. A
// previous dispatch may instead ask a question or name its own commit.
func decideDone(view View, step *store.StepRow) Action {
	ret, ok := parseImplementerReturn(step.Result)
	if !ok {
		return silentSpend(view, endText(step))
	}
	if step.Schema == ImplementerSchema {
		if !ret.completed() {
			return silentSpend(view, "invalid implementer completion")
		}
		if failure, refused := completionRefusal(view, step); refused {
			return failure
		}
	} else if ret.Question != "" {
		return request(view)
	}
	if enginehost.HasTaskProofGate(*step) {
		if !enginehost.TaskGateProved(*step, view.Head) {
			return spend(view, "task proof gate does not cover current HEAD "+view.Head)
		}
		ret.Commit = view.Head
	}
	return finishedAction(view, ret)
}

// decideReturned returns the action for an implementer step that ended returned. A return that does not parse gives no
// verdict. Every other return is a request, whatever its status and whether or not it asks a question, so the
// orchestrator decides it (request) and no file is granted by rule.
func decideReturned(view View, step *store.StepRow) Action {
	if _, ok := parseImplementerReturn(step.Result); !ok {
		return silentSpend(view, endText(step))
	}
	return request(view)
}

// implementerMoves returns what the implementer's ref moves do. Reason is the text of the first move that parks, empty
// when none does. Tells is the text of each move that does not park, in order.
func implementerMoves(view View) (string, []string) {
	label := taskLabel(view.Task.Seq)
	reason := ""
	var tells []string
	for _, move := range view.RefMoves {
		text := fmt.Sprintf("%s implementer moved %s (%s to %s)", label, move.Ref, move.From, move.To)
		switch {
		case !move.Parks:
			tells = append(tells, text)
		case reason == "":
			reason = text
		}
	}
	return reason, tells
}

// parseImplementerReturn also reads stored returns from before the branch check.
// Historically a nonblank question took precedence even on done.
func parseImplementerReturn(result string) (implementerReturn, bool) {
	ret, _, ok := decodeImplementerReturn([]byte(result))
	return ret, ok
}

// Retain key presence for branch checks and use the exact declaration keys
// from the stored assignment for both fresh and historical returns.
func decodeImplementerReturn(value []byte) (implementerReturn, map[string]json.RawMessage, bool) {
	var ret implementerReturn
	var fields map[string]json.RawMessage
	if json.Unmarshal(value, &ret) != nil || json.Unmarshal(value, &fields) != nil {
		return implementerReturn{}, nil, false
	}
	var err error
	ret.DeclaredFiles, ret.GateChanges, err = enginehost.WriterDeclarations(fields)
	if err != nil {
		return implementerReturn{}, nil, false
	}
	ret.Question = strings.Join(strings.Fields(ret.Question), " ")
	return ret, fields, true
}
