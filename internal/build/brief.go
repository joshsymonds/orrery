package build

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/taskspec"
)

// ImplementerSchema keeps the provider grammar flat. implementerCheck enforces the selected branch.
//
//go:embed implementer.json
var ImplementerSchema string

// Match previously dispatched steps by their stored schema. They keep their original return semantics.
//
//go:embed implementer_v1.json
var previousImplementerSchema string

func implementerStep(row store.StepRow) bool {
	return (row.Caller == "" || row.Role == roleImplementer) &&
		(row.Schema == ImplementerSchema || row.Schema == previousImplementerSchema)
}

// redLogTailBytes is how many bytes of each of a red run's logs the brief carries: the end of the log, where the
// failure is.
const redLogTailBytes = 8192

// gateNeededRule is the brief's line on a gate-needed change: the one change beyond the Deliverable an implementer may
// make, when its gate or Capture cannot pass without it, and only declared in its return's gate_changes.
const gateNeededRule = "Gate-needed change: when the gate or the Capture cannot pass without a change the Deliverable " +
	"does not name, such as an existing test whose expectation your change rightly moves, or a race or flake the gate " +
	"exposes in code your change runs, make the smallest such change and declare it in gate_changes: each file it " +
	"touches, with the reason the gate or Capture needs it. When the Deliverable itself fixes a gate failure the " +
	"Requirements do not name, such as a flake the epic's gates failed on, declare each file it changes the same way. " +
	"Reviewers judge a declared gate-needed change in scope when the gate needs it and it is no larger than that " +
	"need, and an undeclared change the Deliverable does not ask for fails review. The guard still judges a " +
	"gate-needed change: it refuses a changed capture file, and a removed test, a lowered assertion or an added " +
	"skip goes to the floor reviewer. For a gate-needed change in a file outside the owned files, declare that file " +
	"in declared_files with its reason, as the owned files rule says."

const writerHistoryHint = `Use command_metrics {"part":"writer"} for queued, running and recent writer commands. ` +
	"Compare launch source observations before inferring repetition. They exclude ignored files, environment and remote copies. " +
	"Matching observations are hints only, never proof."

const siblingHint = `Check change_get part tasks ({"part":"tasks"} with this Change id) before returning done or retrying an expensive check. ` +
	"If a sibling may have fixed a failure or changed a dependency, compare your base with the current candidate " +
	"(otherwise stored base) using git diff and read the task and evidence. For a relevant fix, preserve your work and " +
	"ask for a refresh in the needs_context question, identifying the sibling and the relevant fix. Do not merge it yourself."

const writerChecks = "Use lightweight targeted lint or preflight where available and avoid duplicate broad suites. " +
	"Inspect existing results before diagnosing or rerunning a failure. If the tail is incomplete, " +
	"page earlier output with command_result on the same id and an absolute byte offset (0 for the first retained page)."

// heavyCommandsRule is the brief's line on a build, a test suite or any substantial or uncertain load: it
// runs as `orrery command run`, which waits for a machine with room, prints the command's output and exits with the
// command's exit status.
const heavyCommandsRule = "Use the shell directly for lightweight inspection when permitted. Use command_start for builds, suites and substantial or uncertain load unless the owner explicitly authorizes direct execution within scope. Continue independently until command_end or block with command_wait, " +
	"then read command_result. Estimates guide admission only.\n" +
	"To stream scheduled work use " +
	"`orrery command run --limit S -- COMMAND ARGS...` from this worktree, with the command written as it is in a " +
	"shell there and S its limit in seconds. `orrery command run` waits for a machine with room, prints " +
	"the command's output and exits with the command's exit status. A pipeline is `bash -c '...'`, since the command " +
	"runs its arguments without a shell. " +
	"Estimate unfamiliar work before `--` with optional `--cores N --memory BYTES --gpus N --vram BYTES`; " +
	"omit unknowns and revise from prior pairs, completion errors (actual minus submitted) and `run_estimates`."

// declaredHeading heads the brief's list of the gate-needed changes a task's earlier tries declared.
const declaredHeading = "Gate-needed changes declared on this task so far:"

// reviewDeclaredHeading heads the list of a task's declared gate-needed changes in the prompts of its reviewers and
// verifiers, and says when such a change is in scope.
const reviewDeclaredHeading = "Gate-needed changes the implementer declared (independently check necessity, " +
	"proportionality and the owner agreement):"

// reviewDeclaredFilesHeading heads the list of a task's declared files in the prompts of its reviewers and verifiers:
// each file its implementer declared beyond its owned files, with the reason its work needs it. A change to a declared
// file is in the task's files.
const reviewDeclaredFilesHeading = "Files the implementer declared beyond the owned files, each with the reason its " +
	"work needs it. A change to a declared file is in the task's files; an undeclared change outside them stays a " +
	"defect:"

// PreviousAttempt is what the brief of an implementer step carries of the implementer step before it on its task.
// Outcome is the controller handoff and any unresolved context. Answer is
// the text of the orchestrator's decision on that step, when the orchestrator recorded one after it ended. A first
// attempt has neither, and an attempt no orchestrator answered carries only its Outcome.
type PreviousAttempt struct {
	Step, Outcome, Answer string
}

// A correction starts on the rejected candidate, while checks and receipts
// still compare the whole change with the original agreement base.
func workHead(epic store.ChangeRow, task store.ChangeTask) string {
	if task.DirectAssignment() && epic.Phase == "correcting" && epic.StoredBase != "" {
		return epic.StoredBase
	}
	return task.Build.Base
}

// A release return starts a rung with the reviewer step and no task gate.
// Its cause outlives later requests, checks and retries in this generation.
func submissionFinding(task store.ChangeTask) string {
	if task.DirectAssignment() {
		for i := len(task.Rungs) - 1; i >= 0; i-- {
			rung := task.Rungs[i]
			if rung.MovedBy == store.MovedByFinding && rung.Step != "" && rung.Gate == "" {
				return rung.Cause
			}
		}
	}
	return ""
}

func assignmentLines(epic store.ChangeRow, task store.ChangeTask, failure string) []string {
	if !task.DirectAssignment() {
		return []string{fmt.Sprintf("You implement task T%d of epic %s (%s) in this worktree, whose task base is %s.",
			task.Seq, epic.ID, epic.Title, task.Build.Base), "Task: " + task.Title}
	}
	lines := []string{
		fmt.Sprintf(
			"You are the responsible Engineer for Change %s (%s) in this worktree, whose task base is %s.",
			epic.ID,
			epic.Title,
			task.Build.Base,
		),
		`Owner (2026-12-22): "this didn't exist. Now it does. And this is how we know."`,
		"Investigate the agreed outcome. Choose tests and capture a real failure before editing the implementation. " +
			"Keep passing controls and reconstructed comparisons distinct. Establish shared interfaces, then use step_start " +
			"for independent contributions on eligible members. Inspect each returned diff and checks. You own assembly, " +
			"demonstration and correction of the whole candidate.",
	}
	if head := workHead(epic, task); head != task.Build.Base {
		lines = append(
			lines,
			"Continue from the retained submission "+head+". Address the review findings below with a corrective commit. If you dispute the finding, commit the evidence for reassessment or raise the issue with needs_context. Returning the same commit will pause for judgment. If the refused candidate includes upstream changes, inspect that merge too. Keep upstream edits out of this submission.",
		)
	}
	if finding := submissionFinding(task); finding != "" && !strings.Contains(failure, finding) {
		lines = append(lines, "Outstanding independent review: "+finding)
	}
	return lines
}

// Brief renders the prompt of an implementer step for task T<seq> of epic, as BriefAfter does for a step with no
// previous attempt: a first attempt, or one whose task has no earlier implementer step.
func Brief(
	epic store.ChangeRow, task store.ChangeTask, gate gates.Gate, red store.EvidenceRun, redLog, redStderr []byte,
	failure string,
) string {
	return BriefAfter(epic, task, gate, red, redLog, redStderr, failure, PreviousAttempt{})
}

// BriefAfter renders the prompt of an implementer step for task T<seq> of epic: the task, the standing rules a commit
// is rejected for, the lines naming its spec version when it is past version 1 (taskspec.Lines), its Deliverable and
// files, with the rule for a file beyond them, its test changes and the guard's rules, its gate with the command
// orreryd runs and what happens when it fails, the rule for a gate-needed change and the gate-needed changes the task's
// earlier tries declared, when they declared any, its evidence with the line on how the evidence judge reads it, the
// Requirements it covers, the epic's Must Not Ship entries, the rules the epic's task-stage
// reviewers judge by, the red run's exit and verdict with the end of its stdout log and, when redStderr is not empty,
// the end of its stderr log, the note from the previous try when failure is set, with the step it came from when the
// try stored it (previousTryLines), the previous attempt's handoff and the orchestrator's answer to it, each on its own
// line when previous holds it (previousAttemptLines), and the closing instructions:
// continue from the worktree's earlier work, run a build, a test suite or any longer command through `orrery command
// run`, finish every command before returning, run the Capture, commit on top of the start commit, what each return
// status means, and how to raise a material limitation. The task spec carries the applicable decisions.
//
// A closure-kind task's brief differs in three ways: it has no red block (neither the red run's exit and verdict nor
// its logs), its evidence is the closure lines of evidenceLines, and it leaves out the standing rule on an Evidence
// clause and the closing line on the Capture, since the round's closure check settles it, not an evidence judge.
func BriefAfter(
	epic store.ChangeRow, task store.ChangeTask, gate gates.Gate, red store.EvidenceRun, redLog, redStderr []byte,
	failure string, previous PreviousAttempt,
) string {
	closure := task.Evidence.Kind == evidence.KindClosure
	rules := []string{
		"changing anything the Deliverable does not ask for, including tidying, reformatting, or fixing code or " +
			"tests that are already broken, other than a declared gate-needed change; this overrides any standing " +
			"instruction to fix what you find",
		"editing, renaming, or deleting an existing test the Deliverable does not name, other than a declared " +
			"gate-needed change",
		"a test that repeats an existing assertion or passes with the change removed",
		"a real timer or clock in a test",
	}
	if !closure {
		rules = append(rules, "an Evidence clause left unproved")
	}
	rules = append(rules, "dead code, an unhandled error, a skip, or a suppressed check")
	lines := slices.Concat(
		assignmentLines(epic, task, failure),
		[]string{
			"Standing rules a commit is rejected for:",
		},
		bullets(rules),
		taskspec.Lines(task),
		[]string{
			"Deliverable: " + task.Deliverable,
			ownedFilesHeading,
		},
		bullets(task.Files),
		[]string{
			writerFilesRule,
			"Test changes this task may make to the guarded tests:",
		},
		bullets(task.TestChanges),
		[]string{
			"Outside those test changes, orreryd's guard refuses a commit that changes a file a capture runs.",
			writerGate(task, gate),
			gateNeededRule,
		},
		declaredLines(task.GateChanges),
		evidenceLines(task.Evidence), extraProofLines(task),
		[]string{"Requirements:"},
		requirementLines(epic.Requirements, task.Requirements),
		[]string{"Must Not Ship:"},
		bullets(epic.Exclusions),
		[]string{"After the gate passes, reviewers judge your commit by these rules:"},
		bullets(reviewerRules(epic.Reviewers)),
	)
	if !closure {
		lines = append(lines,
			fmt.Sprintf("Red at the base: exit %d, verdict %s", red.Exit, red.Verdict),
			"Red log (last 8 KiB):",
			"```",
			string(logTail(redLog)),
			"```",
		)
		if len(redStderr) > 0 {
			lines = append(lines, "Red stderr (last 8 KiB):", "```", string(logTail(redStderr)), "```")
		}
	}
	if failure != "" {
		lines = append(lines, previousTryLines(task, failure)...)
	}
	lines = append(lines, previousAttemptLines(previous)...)
	lines = append(lines, worktreeLines(task.Build.Base, "Confirm the intended failure, then verify the fix.")...)
	if !closure {
		lines = append(lines, "Run the Capture, when Evidence names one, and wait for it to finish before committing.")
	}
	return strings.Join(append(lines, writerReturnLines()...), "\n")
}

const writerFilesRule = "Declare each file you change beyond this list in declared_files with its repository-relative " +
	"path and reason. Ownership checks and prior refusals still apply. To request a grant, use needs_context " +
	"and list the requested paths and reasons in declared_files. An undeclared outside edit is sent back."

func writerGate(task store.ChangeTask, gate gates.Gate) string {
	return fmt.Sprintf("Required gate %s: %s. The controller handles the gate. Do not run the gate yourself. "+
		"If sent a failure, inspect the receipt and fix the cause before returning done again.", task.Gate, shellWords(gate.Argv))
}

func writerReturnLines() []string {
	return []string{
		"Commit changes on top of the task branch. Never amend or rewrite commits. If the retained candidate already " +
			"meets the task, keep it. Never create an empty commit. Leave the worktree clean for handoff.",
		`Return {"status":"done"} when complete. The controller checks HEAD and the diff and records the receipts.`,
		`If a fact or decision is missing, return {"status":"needs_context","question":"what you need to proceed"}.`,
		`If the task cannot be completed as written, return {"status":"blocked","reason":"what prevents completion"}.`,
		"Include any material limitation and its impact in the question or blocker. Choose exactly one outcome. " +
			"Add file declarations only for the exceptions above. Witness and reviewer instructions belong to their own roles.",
	}
}

func worktreeLines(base, verification string) []string {
	return []string{
		fmt.Sprintf("This worktree keeps any earlier work on this task. Read `git status` and "+
			"`git log --oneline %s..HEAD` first, and continue from what is there.", base),
		"Work test first with focused tests. " + verification + " " + writerChecks,
		heavyCommandsRule,
		"For a known sequence of related development commands, propose the remaining exact argv arrays in related on the first command_start. " +
			"In the same turn use the worktree root, same limit and credible common estimates for cores, memory, gpus and vram (explicit zeros for no GPU). Omit related for unknown demand, secrets or proof checks. " +
			"Only the first command starts. Submit each next command separately after the previous one ends, without related. Warden decides whether to cover the sequence.",
		writerHistoryHint,
		siblingHint,
		"Finish every command before returning. Use command_wait for outstanding IDs. Start no background shell or monitor. " +
			"If step_start is available, delegate independent edits in separate linked worktrees with ownedPaths. " +
			"End a turn without done to await step_end. Inspect and merge accepted commits before returning done.",
	}
}

// knownFailuresHeading heads the known failures block an implementer's prompt ends with.
const knownFailuresHeading = "Known failures:"

// listedFailureRule is the rule on a failure the known failures block lists, or one that fails alike at the commit the
// task started from: it is reported in upkeep, naming its item when it is listed or the search the block names finds
// it.
const listedFailureRule = "A listed failure, or one that fails alike at the commit the task started from, is not the " +
	"task's to diagnose or fix. Run it once at the base to confirm, then report it in upkeep with item set to its " +
	"id, listed above or found by the search above, or with no item when no open item is it, and go on with the task."

// searchedFailureRule is the rule on a failure that fails alike at the commit the task started from when the block
// lists no item: it is reported in upkeep, naming its item when the search the block names finds it.
const searchedFailureRule = "A failure that fails alike at the commit the task started from is not the task's to " +
	"diagnose or fix. Run it once at the base to confirm, then report it in upkeep with item set to its id when the " +
	"search above finds it open, or with no item, and go on with the task."

// unlistedFailureRule is the rule on a failure that fails alike at the commit the task started from when the known
// failures could not be read: it is reported in upkeep with no item.
const unlistedFailureRule = "A failure that fails alike at the commit the task started from is not the task's to " +
	"diagnose or fix. Run it once at the base to confirm, then report it in upkeep with no item, and go on with the task."

// knownFailuresBlock returns the known failures block an implementer's prompt ends with, after Brief's text. When
// known holds items, the open items the epic reported, it gives one line to each with its id, package, test, file, kind and description, how many other
// items of the repository are open and the commands that search them (store.LedgerSlice.OthersLine), and the rule on a
// listed failure. When none is listed it says so, counts the open items with the same commands, and keeps the rule on an
// unlisted failure. A read that failed, readErr, is stated in the block, and the step starts with no item listed.
func knownFailuresBlock(known store.LedgerSlice, readErr error) string {
	if readErr != nil {
		return strings.Join([]string{
			knownFailuresHeading,
			fmt.Sprintf("orreryd could not read the known failures, so none is listed here: %v.", readErr),
			unlistedFailureRule,
		}, "\n")
	}
	if len(known.Items) == 0 {
		return strings.Join([]string{
			knownFailuresHeading,
			"This epic reported no open item of the failure ledger.",
			known.OthersLine(),
			searchedFailureRule,
		}, "\n")
	}
	lines := []string{
		knownFailuresHeading,
		"This epic reported these failures, one line each with its item's id, package, test, file, kind and " +
			"description:",
	}
	for _, failure := range known.Items {
		lines = append(lines, knownFailureLine(failure))
	}
	return strings.Join(append(lines, known.OthersLine(), listedFailureRule), "\n")
}

// knownFailureLine returns the line of a known failure in the known failures block: its item's id, package, test, file,
// kind and description, with each empty field read as none and the description kept on one line.
func knownFailureLine(failure store.FailureItem) string {
	id := failure.Identity
	return fmt.Sprintf("- item %d: package %s, test %s, file %s, kind %s: %s",
		failure.ID, orNone(id.Package), orNone(id.Test), orNone(id.File), orNone(id.Kind),
		orNone(strings.Join(strings.Fields(id.Description), " ")))
}

// orNone returns text, or none when text is empty.
func orNone(text string) string {
	if text == "" {
		return "none"
	}
	return text
}

// previousTryLines returns the brief's lines on the failure of the task's previous try: `From your previous try on this
// task: <failure>`, then, when the try the task is on stored failure as its cause and names the step the failure came
// from, the line that names the step and the commands that read its checks whole. A failure the try cut keeps its head,
// the lines before the stream it quotes, and its end, and the step's checks retain logs or tails.
func previousTryLines(task store.ChangeTask, failure string) []string {
	note := "From your previous try on this task: " + failure
	step := failureStep(task, failure)
	if step == "" {
		return []string{note}
	}
	return []string{note, fmt.Sprintf("That failure came from step %s, with retained checks. "+
		"step_status with {\"id\":\"%s\"} lists them, and step_check with {\"id\":\"%s\",\"check\":\"<check>\"} reads "+
		"one. It defaults to the last 40 lines of the retained log or tail. Use its before argument to page back. "+
		"Its match argument keeps only the lines that hold its text. Each is the MCP tool of its name, or `orrery tool step_status` or "+
		"`orrery tool step_check` with that JSON on stdin.", step, step, step)}
}

// previousAttemptLines returns the brief's lines on the implementer step before the task's current one: `Your previous
// attempt returned: <outcome>` and `The orchestrator answered: <answer>`, each only when previous holds it. Each text
// is kept on its line, so a text with line breaks takes one.
func previousAttemptLines(previous PreviousAttempt) []string {
	var lines []string
	if outcome := strings.Join(strings.Fields(previous.Outcome), " "); outcome != "" {
		lines = append(lines, "Your previous attempt returned: "+outcome)
	}
	if previous.Step != "" {
		lines = append(
			lines,
			"Previous step "+previous.Step+" (step_check for diagnostics, step_result with field for the original value).",
		)
	}
	if answer := strings.Join(strings.Fields(previous.Answer), " "); answer != "" {
		lines = append(lines, "The orchestrator answered: "+answer)
	}
	return lines
}

// failureStep returns the step the try the task is on names, when that try's cause is failure: the step whose failure
// ended the try before it. It returns "" when no such try names a step, as for a failure no try stored.
func failureStep(task store.ChangeTask, failure string) string {
	try := store.RungOf(task.Build)
	for _, stored := range task.Rungs {
		if stored.Rung == try && stored.Cause == failure {
			return stored.Step
		}
	}
	return ""
}

// reviewerRules returns the must and must-not rules of the epic's enabled task-stage reviewers, each as
// `<reviewer> must: <rule>` or `<reviewer> must not: <rule>`, in reviewer order.
func reviewerRules(rs []reviewers.Reviewer) []string {
	var rules []string
	for _, rev := range reviewers.ForStage(rs, reviewers.StageTask) {
		for _, rule := range rev.Must {
			rules = append(rules, rev.Name+" must: "+rule)
		}
		for _, rule := range rev.MustNot {
			rules = append(rules, rev.Name+" must not: "+rule)
		}
	}
	return rules
}

// shellWords renders argv as one shell command line: each element as it is when it holds only characters a shell
// leaves alone, and otherwise in single quotes, so the line runs the argv it names.
func shellWords(argv []string) string {
	words := make([]string, len(argv))
	for i, arg := range argv {
		words[i] = shellWord(arg)
	}
	return strings.Join(words, " ")
}

// shellWord returns arg as one shell word.
func shellWord(arg string) string {
	if arg != "" && strings.Trim(arg, plainShellChars) == "" {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// plainShellChars are the characters a shell word may hold unquoted.
const plainShellChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-"

// ReviewPrompt renders the prompt of reviewer's review gate step for task T<seq> of epic: the task, the lines naming
// its spec version when it is past version 1 (taskspec.Lines), its files, its test changes, the files its implementer
// declared beyond them with each reason, when it declared any (declaredFilesLines), the gate-needed changes its
// implementer declared under the heading that says when each is in scope, its Requirements, and the range the change
// under review spans from base to revision. The floor reviewer's prompt ends the change with what the build's runs
// already proved (floorProvenLines), then the notes the task's build holds and the guard's facts of the commit, facts,
// when they have any. A reviewer that sets gate_output (among the
// epic's task-stage reviewers) ends its prompt with the gate output section (reviewers.GateOutputSection): gate, the
// gate check the implementer's commit passed, which is the zero check when the task has none, as the candidate, and
// baseRuns, the epic's base run, as the base.
func ReviewPrompt(
	epic store.ChangeRow, task store.ChangeTask, reviewer, base, revision string, gate store.StepCheck,
	baseRuns []reviewers.GateRun, facts ...string,
) string {
	change := fmt.Sprintf(
		"The change under review is %s..%s; this worktree is checked out at %s. Inspect it with `git diff %s %s`.",
		base, revision, revision, base, revision)
	lines := slices.Concat(
		[]string{
			fmt.Sprintf("Task T%d of epic %s (%s): %s", task.Seq, epic.ID, epic.Title, task.Title),
		},
		taskspec.Lines(task),
		[]string{
			"Deliverable: " + task.Deliverable,
			ownedFilesHeading,
		},
		bullets(task.Files),
		[]string{"Test changes:"},
		bullets(task.TestChanges),
		declaredFilesLines(task.DeclaredFiles),
		[]string{reviewDeclaredHeading},
		bullets(GateChangeItems(task.GateChanges)),
		[]string{"Requirements:"},
		requirementLines(epic.Requirements, task.Requirements),
		reviewScopeLines(epic),
		[]string{reviewEvidenceHeading},
		reviewEvidenceLines(task),
		[]string{change},
	)
	if reviewer == reviewFloor {
		lines = append(lines, floorProvenLines(task, gate)...)
		lines = append(lines, floorSections(task.Notes, facts)...)
	}
	if reviewerGateOutput(epic, reviewer) {
		lines = append(lines, reviewers.GateOutputSection(gateRuns(gate), baseRuns)...)
	}
	return strings.Join(lines, "\n")
}

// reviewerGateOutput reports whether the first task-stage reviewer of epic named reviewer sets gate_output.
func reviewerGateOutput(epic store.ChangeRow, reviewer string) bool {
	for _, rev := range reviewers.ForStage(epic.Reviewers, reviewers.StageTask) {
		if rev.Name == reviewer {
			return rev.GateOutput
		}
	}
	return false
}

// gateRuns returns the candidate gate run of a gate check the implementer's commit passed, labeled with the check's
// name and holding its kept stdout and stderr. The zero check, which the task has when no gate run passed, is no run.
func gateRuns(gate store.StepCheck) []reviewers.GateRun {
	if gate.Name == "" {
		return nil
	}
	return []reviewers.GateRun{{Label: gate.Name, Stdout: gate.Stdout, Stderr: gate.Stderr}}
}

// floorProvenHeading heads what the floor reviewer's prompt says the build's runs already proved at the revision.
const floorProvenHeading = "Already proven by the build's runs; judge what they leave open, by the narrowest check " +
	"that settles it:"

// floorProvenLines returns the floor reviewer's prompt's Already proven section: the task's gate, when the
// implementer's commit passed it (gate, the passed gate check), and the task's red run at the base and green run at the
// revision, each once it has ended, with its exit, verdict and judge's reason. A task with none of them has no lines.
func floorProvenLines(task store.ChangeTask, gate store.StepCheck) []string {
	var items []string
	if gate.Name != "" && gate.OK {
		items = append(items, fmt.Sprintf("the task's gate %s passed on the implementer's commit in round %d",
			task.Gate, gate.Round))
	}
	items = append(items, proofResults("the task's capture", task.Red, task.Green)...)
	for i, runs := range task.AdditionalRuns {
		items = append(items, proofResults(extraProofName(i), runs.Red, runs.Green)...)
	}
	if len(items) == 0 {
		return nil
	}
	return append([]string{floorProvenHeading}, bullets(items)...)
}

// The headings of the floor reviewer's prompt's notes and guard facts.
const (
	floorNotesHeading = "Notes the task's build recorded. Each is an outcome that did not gate the build, such as a red " +
		"run whose conclusion held at the base or a judge's ruling on whether a reproduction that passed on the base " +
		"contradicts red; weigh it as evidence about the tests:"
	floorFactsHeading = "Guard facts of the commit. Each is a change to a guarded test file that the guard does not " +
		"refuse; judge each as the mechanical floor asks:"
)

// floorSections returns the floor reviewer's prompt's sections of the notes the task's build holds and the guard's
// facts of the commit, each under its heading and only when it has items.
func floorSections(notes, facts []string) []string {
	var lines []string
	if len(notes) > 0 {
		lines = append(lines, floorNotesHeading)
		lines = append(lines, bullets(notes)...)
	}
	if len(facts) > 0 {
		lines = append(lines, floorFactsHeading)
		lines = append(lines, bullets(facts)...)
	}
	return lines
}

// GateChangeItems returns each declared gate-needed change as `<path>: <reason>`, in order.
func GateChangeItems(changes []store.GateChange) []string {
	items := make([]string, len(changes))
	for i, change := range changes {
		items[i] = change.Path + ": " + change.Reason
	}
	return items
}

// EpicDeclaredHeading heads the list of the gate-needed changes an epic's tasks declared in the prompts of its
// epic-stage reviewers and verifiers, and says when such a change is in scope.
const EpicDeclaredHeading = "Task claims of gate necessity (verify independently against the owner agreement):"

// EpicGateChangeItems returns the gate-needed changes each task of tasks that has not failed declared, as
// `T<seq> <path>: <reason>`, in task order and then in declared order.
func EpicGateChangeItems(tasks []store.ChangeTask) []string {
	var items []string
	for _, task := range tasks {
		if task.Status == taskFailed {
			continue
		}
		for _, item := range GateChangeItems(task.GateChanges) {
			items = append(items, taskLabel(task.Seq)+" "+item)
		}
	}
	return items
}

// declaredFilesLines returns the list of the files a task's implementer declared beyond its owned files, each as
// `<path>: <reason>` under reviewDeclaredFilesHeading, or nothing when it declared none.
func declaredFilesLines(files []store.DeclaredFile) []string {
	if len(files) == 0 {
		return nil
	}
	items := make([]string, len(files))
	for i, file := range files {
		items[i] = file.Path + ": " + file.Reason
	}
	return append([]string{reviewDeclaredFilesHeading}, bullets(items)...)
}

// declaredLines returns the brief's list of the gate-needed changes the task's earlier tries declared, headed by
// declaredHeading, or nothing when they declared none.
func declaredLines(changes []store.GateChange) []string {
	if len(changes) == 0 {
		return nil
	}
	return append([]string{declaredHeading}, bullets(GateChangeItems(changes))...)
}

// bullets prefixes each item with "- ", or returns the single line "- none" when there are no items.
func bullets(items []string) []string {
	if len(items) == 0 {
		return []string{"- none"}
	}
	lines := make([]string, len(items))
	for i, item := range items {
		lines[i] = "- " + item
	}
	return lines
}

// extraProofName numbers additional items after the primary proof.
func extraProofName(index int) string {
	const firstExtra = 2
	return fmt.Sprintf("proof %d", index+firstExtra)
}

// extraProofLines gives the writer and orchestrator each additional obligation and its own results. Logs remain on
// the named runs rather than multiplying the primary red log excerpt by the size of the slice.
func extraProofLines(task store.ChangeTask) []string {
	if len(task.AdditionalEvidence) == 0 {
		return nil
	}
	lines := []string{
		"The evidence above is proof 1. Each proof is judged independently on its own capture or files. " +
			"The implementer must run every named capture and wait for it to finish.",
	}
	for i, item := range task.AdditionalEvidence {
		name := extraProofName(i)
		if line, ok := reviewEvidenceLine(name, item); ok {
			lines = append(lines, line)
		}
		if i < len(task.AdditionalRuns) {
			runs := task.AdditionalRuns[i]
			lines = append(lines, proofResults(name, runs.Red, runs.Green)...)
		}
	}
	return lines
}

func proofResults(name string, red, green *store.EvidenceRun) []string {
	var lines []string
	for _, result := range []struct {
		label string
		run   *store.EvidenceRun
	}{{"red at the base", red}, {"green at the revision", green}} {
		run := result.run
		if run == nil || run.Ended.IsZero() {
			continue
		}
		line := fmt.Sprintf("%s, %s %s: exit %d, verdict %s", name, result.label, run.Revision, run.Exit, run.Verdict)
		if run.JudgeReason != "" {
			line += ": " + run.JudgeReason
		}
		if run.NotCaptured != "" {
			line += "; not captured: " + run.NotCaptured
		}
		if run.ID != "" {
			line += " (run " + run.ID + ")"
		}
		lines = append(lines, line)
	}
	return lines
}

// reviewEvidenceHeading heads the evidence a task reviewer judges: the task's own evidence items, with the conclusions
// they must show.
const reviewEvidenceHeading = "Evidence (the task's own evidence and the conclusion it must show):"

// reviewEvidenceLines renders, for a task reviewer, the task's own evidence item as a bullet, or none when it has no
// conclusion. A capture renders as `T<seq>: <conclusion> (capture: <argv>)`, supplied files as `T<seq>: <conclusion>
// (supplied: <files>)`, and a closure item as `T<seq>: <conclusion> (closure: the round's closure check settles it; a
// closure task changes only tests)`.
// The reviewer judges the task's change and its tests as a whole, so the contract's evidence for each Requirement the
// task claims is not listed.
func reviewEvidenceLines(task store.ChangeTask) []string {
	var items []string
	label := taskLabel(task.Seq)
	if line, ok := reviewEvidenceLine(label, task.Evidence); ok {
		items = append(items, line)
	}
	for i, item := range task.AdditionalEvidence {
		if line, ok := reviewEvidenceLine(label+" "+extraProofName(i), item); ok {
			items = append(items, line)
		}
	}
	return bullets(items)
}

// reviewEvidenceLine renders item under id for reviewEvidenceLines, and false when item has no conclusion.
func reviewEvidenceLine(id string, item evidence.Item) (string, bool) {
	switch {
	case item.Conclusion == "":
		return "", false
	case item.Kind == evidence.KindClosure:
		return id + ": " + item.Conclusion + " (closure: the round's closure check settles it; a closure task changes " +
			"only tests)", true
	case len(item.Capture) > 0:
		return id + ": " + item.Conclusion + " (capture: " + shellWords(item.Capture) + ")", true
	default:
		return id + ": " + item.Conclusion + " (supplied: " + strings.Join(item.Supplied, ", ") + ")", true
	}
}

// requirementLines renders the Requirements named by ids, in ids order, that epic declares. An id the epic does not
// declare renders nothing.
func requirementLines(declared []store.ChangeRequirement, ids []string) []string {
	var items []string
	for _, id := range ids {
		i := slices.IndexFunc(declared, func(r store.ChangeRequirement) bool { return r.ID == id })
		if i >= 0 {
			items = append(items, id+": "+declared[i].Text)
		}
	}
	return bullets(items)
}

// evidenceLines renders the conclusion of a task's evidence item, then the capture it runs or the files a person
// supplies in its place, then the line on how the evidence judge reads that capture's output or those files. A closure
// item has neither: evidenceLines renders instead the line that it runs no red and no green and that the round's
// closure check settles it, the line that a closure task changes only tests, then the conclusion that check must find.
func evidenceLines(item evidence.Item) []string {
	if item.Kind == evidence.KindClosure {
		return []string{
			"Closure: this task runs no red and no green, and no evidence judge reads it. After the gate passes and " +
				"the reviewers judge your commit, the round's closure check settles it: it judges each open finding " +
				"of the round again on the integrated change.",
			"A closure task changes only tests: change no file that is not a test.",
			"What that check must find: " + item.Conclusion,
		}
	}
	if len(item.Capture) > 0 {
		return []string{
			"Evidence: " + item.Conclusion,
			"Capture: " + shellWords(item.Capture),
			"The evidence judge reads only the Capture's exit and output, strictly: every clause of Evidence must be " +
				"visibly shown there, such as a named test the -v output shows passing.",
		}
	}
	return []string{
		"Evidence: " + item.Conclusion,
		"Supplied: " + strings.Join(item.Supplied, ", "),
		"The evidence judge reads only the Supplied files, strictly: every clause of Evidence must be visibly shown " +
			"in them.",
	}
}

// logTail returns the last redLogTailBytes bytes of log, or all of log when it is shorter.
func logTail(log []byte) []byte {
	if len(log) <= redLogTailBytes {
		return log
	}
	return log[len(log)-redLogTailBytes:]
}

const ownedFilesHeading = "Owned files:"
