package build

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// statusNeedsContext is the status of an implementer return that asks for the files it needs beyond its owned list.
const statusNeedsContext = "needs_context"

// needsFilesKey is the key of the paths an implementer's return names as needed beyond its owned list.
const needsFilesKey = "needs_files"

// gateChangesKey is the key of the gate-needed changes an implementer's return declares.
const gateChangesKey = "gate_changes"

// declaredFilesKey is the key of the files beyond its owned list an implementer's return declares, each with a reason.
const declaredFilesKey = "declared_files"

// questionKey is the key of the question an implementer's return asks.
const questionKey = "question"

// implementerReturn is the part of the implementer's kept return Decide reads: its summary, the commit it made, the
// files it names as needed beyond its owned list, which parseImplementerReturn reads from needsFilesKey, the
// gate-needed changes it declares, which parseImplementerReturn reads from gateChangesKey, the files beyond its owned
// list it declares with a reason each, which parseImplementerReturn reads from declaredFilesKey, and the question it
// asks, which parseImplementerReturn reads from questionKey.
type implementerReturn struct {
	Summary       string               `json:"summary"`
	Commit        string               `json:"commit"`
	NeedsFiles    []string             `json:"-"`
	GateChanges   []store.GateChange   `json:"-"`
	DeclaredFiles []store.DeclaredFile `json:"-"`
	Question      string               `json:"-"`
}

// Decide returns the next action for an open task from its view. A stopped build waits until the owner releases it, and
// a parked build waits until the epic is unparked or the park of its own task is released. A waiting build waits until
// the tasks it waits for are integrated (decideWait), and an asked build until its question is answered (decideAsked).
// A parked build's release clears its no verdicts and the orchestrator decisions carried out, since the planner's retry
// is new input for its unit. A task whose try waits for its change of approach before its first unit (approachAwaited),
// and a task whose change of approach is checking moves to red before its implementer (approachDue). A unit an
// infrastructure failure reran waits out its rerun's wait before it begins (faultWaiting). Every other build is decided
// by its stage (decideStage).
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
		if view.Parked || view.TaskParked {
			return Action{Kind: ActNone}
		}
		build.NoVerdicts = ""
		build.Decided = ""
		return releaseHold(build)
	}
	if approachAwaited(view) {
		return Action{Kind: ActNone}
	}
	if approachDue(view) {
		build.Stage = StageRed
		build.Step = ""
		build.NoVerdicts = ""
		return Action{Kind: ActMove, Next: build}
	}
	if action, waiting := faultWaiting(view); waiting {
		return action
	}
	return decideStage(view)
}

// decideStage returns the action for a build that no hold or approach move decides, by its stage. A fresh task starts at
// red, or at implement when it is closure-kind, since a closure-kind task runs no red and no green.
func decideStage(view View) Action {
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
			ID: RunID(unitScope(view.Epic, view.Task), view.Task.Seq, StageRed, build.Attempt, build.Rerun),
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
// when red holds at the base and there is nothing to note. The build goes on to implement with the run kept as its red
// run, and the note recorded with the move. A checking version applies whatever red gave (settleVersion). Its note
// lands first, on a move that keeps the build at red, so the settle follows on the next pass once the note is kept.
func redOutcome(view View, run *store.EvidenceRun, outcome string) Action {
	note := ""
	if outcome != "" {
		note = fmt.Sprintf("%s red: %s", taskLabel(view.Task.Seq), outcome)
	}
	if version, ok := view.Task.Checking(); ok {
		if note != "" && !slices.Contains(view.Task.Notes, note) {
			return noted(view, view.Task.Build, note)
		}
		return settleVersion(view, version, run.ID)
	}
	build := view.Task.Build
	build.Stage = StageImplement
	build.Attempt = max(build.Attempt, 1)
	build.Rerun = 0
	build.NoVerdicts = ""
	build.RedRun = run.ID
	if note == "" {
		return Action{Kind: ActMove, Next: build}
	}
	return noted(view, build, note)
}

// settleVersion returns the action that applies the checking version and moves the build to implement, with its attempt,
// its rerun and its refs kept, no no verdicts and no step, and redRun as its red run.
func settleVersion(view View, version store.TaskVersion, redRun string) Action {
	build := view.Task.Build
	build.Stage = StageImplement
	build.NoVerdicts = ""
	build.Step = ""
	build.RedRun = redRun
	settle := store.TaskVersionSettle{Version: version.Version, State: store.VersionApplied, RedRun: redRun}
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
// the unit. A returned end that ruleGrant cannot grant, a checks_failed end whose only failed check is owned, and an
// escalated end, which its watch stopped on its evidence, are requests: the orchestrator decides them (request). A step
// its watch holds on an escalation, with no end yet, is a request too, since the watch stops its turn until the
// orchestrator rules (escalationHeld). A return that asks a question is a request whatever its status, so a finished
// return with a question is not guarded.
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
		return holdStopped(build)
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
func declaredRefusal(task store.EpicTask, declared []store.DeclaredFile) string {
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

// decideDone returns the action for an implementer step that ended done. A return that does not parse gives no verdict.
// A return that asks a question is a request, whatever its status. Any other finished return is guarded at its commit
// (finishedAction), and the build moves on from there (finishedBuild).
func decideDone(view View, step *store.StepRow) Action {
	ret, ok := parseImplementerReturn(step.Result)
	if !ok {
		return silentSpend(view, endText(step))
	}
	if ret.Question != "" {
		return request(view)
	}
	return finishedAction(view, ret)
}

// decideReturned returns the action for an implementer step that ended returned. A return that does not parse gives no
// verdict. A return that asks a question is a request, whatever its status. A needs_context return that ruleGrant
// grants is granted. Any other return is a request (request).
func decideReturned(view View, step *store.StepRow) Action {
	ret, ok := parseImplementerReturn(step.Result)
	if !ok {
		return silentSpend(view, endText(step))
	}
	if ret.Question == "" && step.Status == statusNeedsContext {
		if grant, granted := ruleGrant(view, returnedFail(step, ret)); granted {
			return grant
		}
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

// parseImplementerReturn decodes the implementer's kept return, the paths under needsFilesKey, the changes under
// gateChangesKey, the files under declaredFilesKey and the question under questionKey when it has them. A question is
// kept on one line, its white space run to single spaces, so a question of only white space asks nothing. It reports
// false when the return does not decode, when needsFilesKey is not a list of paths, when gateChangesKey is not a list
// of changes, when declaredFilesKey is not a list of files, or when questionKey is not a string.
func parseImplementerReturn(result string) (implementerReturn, bool) {
	var ret implementerReturn
	if err := json.Unmarshal([]byte(result), &ret); err != nil {
		return ret, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result), &fields); err != nil {
		return ret, false
	}
	if raw, ok := fields[needsFilesKey]; ok {
		if err := json.Unmarshal(raw, &ret.NeedsFiles); err != nil {
			return implementerReturn{}, false
		}
	}
	if raw, ok := fields[gateChangesKey]; ok {
		if err := json.Unmarshal(raw, &ret.GateChanges); err != nil {
			return implementerReturn{}, false
		}
	}
	if raw, ok := fields[declaredFilesKey]; ok {
		if err := json.Unmarshal(raw, &ret.DeclaredFiles); err != nil {
			return implementerReturn{}, false
		}
	}
	if raw, ok := fields[questionKey]; ok {
		if err := json.Unmarshal(raw, &ret.Question); err != nil {
			return implementerReturn{}, false
		}
		ret.Question = strings.Join(strings.Fields(ret.Question), " ")
	}
	return ret, true
}

// ruleGrant returns the grant for an implementer that returned needs_context naming the files fail carries, and true,
// when it names a file the task does not own and every such file passes grantRefusal and is not one of the task's
// refused files: the task is granted those files and its implementer runs again in the same worktree, with a note naming
// them. The grant is carried out each time a request names a file the task does not own, however many grants and
// reruns came before, since each one adds a file. A file another task holds, open or accepted and not yet integrated, is
// granted like a free file. When a file fails either test, or the request names no file the task does not own, it
// reports false, no file is granted by rule, and the request goes to the orchestrator, which decides it.
func ruleGrant(view View, fail Action) (Action, bool) {
	var grant []string
	for _, file := range fail.NeedsFiles {
		if slices.Contains(view.Task.Files, file) || slices.Contains(grant, file) {
			continue
		}
		if grantRefusal(file, view.Task, nil) != "" || slices.Contains(view.Task.Refused, file) {
			return Action{}, false
		}
		grant = append(grant, file)
	}
	if len(grant) == 0 {
		return Action{}, false
	}
	next := view.Task.Build
	next.Rerun++
	next.NoVerdicts = ""
	next.Step = ""
	next.Failure = "you returned needs_context for files outside your list, and these are now yours: " +
		strings.Join(grant, ", ") + ". Your earlier work is in this worktree; continue from it."
	return Action{Kind: ActGrant, Next: next, NeedsFiles: grant, Reason: fail.Reason}, true
}
