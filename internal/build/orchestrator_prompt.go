package build

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/taskspec"
)

// promptTailLimit is the most bytes of each log tail an orchestrator's prompt carries.
const promptTailLimit = 4 << 10

// orchestratorPrompt renders the prompt of the orchestrator step that decides the request of view's task in epic, with
// peers the epic's tasks, read from host: the role text, then the sections Contract, Decisions, Task, Worktree, Watch,
// Tasks, Return, Gate, Tries and History, each under a `## ` heading and None. when it has no lines
// (planner.WriteSection). The facts orreryd reads come before the implementer's own account of them. The worktree is
// given as pointers, its path, HEAD, base and counts, and never as a listing of its files or its diff, which the step
// reads with git. It returns an error when the contract or the task's evidence item cannot be encoded.
func (r *Runner) orchestratorPrompt(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, view View, peers []Peer,
) (string, error) {
	task := view.Task
	var out strings.Builder
	out.WriteString(strings.TrimRight(OrchestratorRole, "\n") + "\n")
	contract, err := planner.CompactContractLines(epic)
	if err != nil {
		return "", fmt.Errorf("contract section: %w", err)
	}
	contract = append(contract, fmt.Sprintf(`Parent agreement and Plan: plan_get {"change":%q}.`, epic.ID))
	planner.WriteSection(&out, "Contract", contract)
	decisions := planner.DecisionsSummary(epic, math.MaxInt64, taskLabel(task.Seq))
	planner.WriteSection(&out, "Decisions", decisions)
	taskSection, err := r.requestTaskLines(ctx, host, epic, task)
	if err != nil {
		return "", err
	}
	planner.WriteSection(&out, "Task", taskSection)
	path := ImplementWorktree(r.stateDir, epic.ID, task)
	if view.Returned != nil && view.Returned.Workspace != "" {
		path = view.Returned.Workspace
	}
	tree := readWorktree(ctx, host, path, task.Build.Base, task.Files)
	planner.WriteSection(&out, "Worktree", tree.lines())
	watch := append(watchLines(view.Returned, tree), r.watchMeasuredLines(ctx, host, epic)...)
	planner.WriteSection(&out, "Watch", watch)
	planner.WriteSection(&out, "Tasks", peerLines(ctx, host, epic, task, peers))
	planner.WriteSection(&out, "Return", returnLines(view.Returned))
	gate := r.gateLines(ctx, task, view.Returned)
	if task.OrdinaryCaptures() {
		reds, readErr := r.ordinaryBaseline(ctx, epic.ID, task)
		if readErr != nil {
			return "", readErr
		}
		gate = append(captureLines(reds), gate...)
	}
	planner.WriteSection(&out, "Gate", gate)
	planner.WriteSection(&out, "Tries", r.triesLines(ctx, epic.ID, task))
	planner.WriteSection(&out, "History", r.historyLines(ctx, epic.ID, task))
	return out.String(), nil
}

// requestTaskLines returns the Task section: the task's label and title, the lines naming its spec version when it is
// past version 1 (taskspec.Lines), its deliverable, files, test_changes, the gate-needed changes its implementers
// declared, each as `<path>: <reason>`, the Requirements it claims and contributes to,
// its gate with its argv when it resolves on host, its evidence item as compact JSON, its base, attempt, rerun and
// decisions, and the turn that planned it with that turn's outline.
func (r *Runner) requestTaskLines(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, task store.ChangeTask,
) ([]string, error) {
	item, err := json.Marshal(task.Evidence)
	if err != nil {
		return nil, fmt.Errorf("encode evidence of %s: %w", taskLabel(task.Seq), err)
	}
	gate := "Gate: " + task.Gate
	resolved, gateErr := ResolveGate(ctx, host, epic, task.Gate)
	if gateErr == nil && len(resolved.Argv) > 0 {
		argv, encodeErr := json.Marshal(resolved.Argv)
		if encodeErr == nil {
			gate += " " + string(argv)
		}
	}
	lines := []string{fmt.Sprintf("%s: %s", taskLabel(task.Seq), task.Title)}
	lines = append(lines, taskspec.Lines(task)...)
	tests := noneText
	if len(task.TestChanges) != 0 {
		tests = fmt.Sprint(len(task.TestChanges))
	}
	lines = append(
		lines,
		"Deliverable: "+task.Deliverable,
		fmt.Sprintf(
			`Files: %d; change_get {"id":%q,"part":"task","task":%q}`,
			len(task.Files),
			epic.ID,
			taskLabel(task.Seq),
		),
		"Test changes: "+tests,
		"Gate-needed changes declared: "+listText(GateChangeItems(task.GateChanges)),
		"Requirements: "+listText(task.Requirements),
		"Contributes: "+listText(task.Contributes),
		gate,
		"Evidence item: "+string(item),
		"Base: "+task.Build.Base,
		fmt.Sprintf("Attempt %d, rerun %d, decisions %d", task.Build.Attempt, task.Build.Rerun, task.Build.Decisions),
	)
	for _, turn := range epic.Turns {
		if turn.Seq == task.Turn {
			lines = append(lines, fmt.Sprintf("Planned by turn %d: %s", turn.Seq, turn.Outline))
		}
	}
	if task.Writer != "" {
		lines = append(lines, "Current writer: "+task.Writer+" — "+task.WriterReason)
	} else {
		lines = append(lines, "Current writer: implementer (no profile recorded)")
	}
	return append(lines, extraProofLines(task)...), nil
}

// listText returns items joined with commas, or None. when there are none.
func listText(items []string) string {
	if len(items) == 0 {
		return "None."
	}
	return strings.Join(items, ", ")
}

// worktreeState is what an orchestrator's prompt reads of the implement worktree: its path and base, its HEAD, its
// commits since the base, how many paths differ from the base with uncommitted work included or are untracked, how
// many of those are outside the task's files and how many are untracked, and why the worktree could not be read, ""
// when it could. The Worktree section gives the counts and the git commands that list them, never the paths.
type worktreeState struct {
	path, base, head            string
	log                         []string
	changed, outside, untracked int
	missing                     string
}

// readWorktree reads the implement worktree at path on host against base, counting the paths outside files, the task's
// own. A git command that fails leaves its part empty and records the first failure, so the prompt says what it could
// not read.
func readWorktree(ctx context.Context, host hostexec.Host, path, base string, files []string) worktreeState {
	tree := worktreeState{path: path, base: base}
	read := func(args ...string) string {
		out, err := runGit(ctx, host, path, args...)
		if err != nil && tree.missing == "" {
			tree.missing = err.Error()
		}
		return out
	}
	tree.head = read("rev-parse", "HEAD")
	if tree.missing != "" {
		return tree
	}
	tree.log = splitLines(read("log", "--oneline", base+"..HEAD"))
	changed := splitLines(read("diff", "--name-only", "--no-renames", base))
	for _, path := range splitLines(read("ls-files", "--others", "--exclude-standard")) {
		if !slices.Contains(changed, path) {
			changed = append(changed, path)
			tree.untracked++
		}
	}
	tree.changed = len(changed)
	for _, path := range changed {
		if !slices.Contains(files, path) {
			tree.outside++
		}
	}
	return tree
}

// lines returns the Worktree section of tree: its path, HEAD and base, the counts of its commits and changed paths,
// and the git commands that read them in the worktree.
func (tree worktreeState) lines() []string {
	lines := []string{"Path: " + tree.path}
	if tree.head == "" {
		return append(lines, "The worktree could not be read: "+tree.missing)
	}
	lines = append(lines,
		"HEAD: "+tree.head,
		"Base: "+tree.base,
		fmt.Sprintf("Commits since the base: %d", len(tree.log)),
		fmt.Sprintf("Paths changed from the base, uncommitted work included: %d, of which %d are outside the task's "+
			"files and %d are untracked", tree.changed, tree.outside, tree.untracked),
		fmt.Sprintf("Read them in the worktree with git: `git -C %[1]s status --short`, `git -C %[1]s log --oneline "+
			"%[2]s..HEAD`, `git -C %[1]s diff --stat %[2]s` and `git -C %[1]s diff %[2]s`.", tree.path, tree.base),
	)
	if tree.missing != "" {
		lines = append(lines, "Not all of the worktree could be read: "+tree.missing)
	}
	return lines
}

// watchSubjects is how many of the newest commits' subjects the Watch section gives.
const watchSubjects = 3

// watchVerdictKind is the kind the step watch stores a monitor verdict with, on the step's verdicts beside the judge's.
// It is enginehost's own kind for the same verdicts.
const watchVerdictKind = "monitor"

// watchLines returns the Watch section of the implementer step step that a request names: its start, end and wall time;
// its commits from the base, as a count with the newest few subjects, read from tree (the Worktree section's read); the
// watch evidence of its escalation, held or ended escalated (escalationOf), which holds the long commands and the rest
// of the watch evidence; and each monitor verdict stored on it with its trip, verdict and doing line. A part with
// nothing says None., and a request with no step has no lines.
func watchLines(step *store.StepRow, tree worktreeState) []string {
	if step == nil {
		return nil
	}
	lines := []string{
		"Started: " + watchTimeText(step.Started),
		"Ended: " + watchTimeText(step.Ended),
		"Wall time: " + watchWallText(step),
	}
	if tree.head == "" {
		lines = append(lines,
			"Commits from the base: "+noneText+" The worktree could not be read; the Worktree section says why.")
	} else {
		subjects := make([]string, 0, watchSubjects)
		for _, commit := range tree.log {
			if len(subjects) == watchSubjects {
				break
			}
			_, subject, _ := strings.Cut(commit, " ")
			subjects = append(subjects, "- "+subject)
		}
		lines = append(lines, planner.ListLines(
			fmt.Sprintf("Commits from the base: %d, newest first", len(tree.log)), subjects)...)
	}
	escalation := noneText
	if reason := escalationOf(step); reason != "" {
		escalation = reason
	}
	lines = append(lines, "Escalation: "+escalation)
	var verdicts []string
	for _, verdict := range step.Verdicts {
		if verdict.Kind != watchVerdictKind {
			continue
		}
		text := verdict.Verdict
		if text == "" {
			text = "no verdict"
		}
		line := fmt.Sprintf("- %s trip, verdict %s, doing: %s", verdict.Trip, text, watchOrNone(verdict.Detail))
		if verdict.Error != "" {
			line += "; the monitor call failed: " + verdict.Error
		}
		verdicts = append(verdicts, line)
	}
	return append(lines, planner.ListLines("Monitor verdicts", verdicts)...)
}

// watchMeasuredLines returns the lines the Watch section adds to watchLines: where the measured run times of the
// epic's project are read, the command_metrics tool by argv and project, and the epic's rulings on escalated requests,
// oldest first, each as a `- ` line under its label. A project that cannot be read has the one line that says why in
// place of the pointer, and no rulings add no lines.
func (r *Runner) watchMeasuredLines(ctx context.Context, host hostexec.Host, epic store.ChangeRow) []string {
	var lines []string
	project, err := projectOn(ctx, host, epic, r.getenv)
	if err != nil {
		lines = append(lines, "The project's measured run times cannot be pointed to: "+err.Error())
	} else {
		lines = append(lines, measuredPointer(project))
	}
	if rulings := escalationRulings(epic); len(rulings) > 0 {
		lines = append(lines, planner.ListLines(
			"Earlier rulings on escalated requests, oldest first", bulleted(rulings))...)
	}
	return lines
}

// measuredPointer returns the Watch section's line that points to the measured run times of project's commands.
func measuredPointer(project string) string {
	return fmt.Sprintf("Measured run times: the command_metrics tool, with a command's argv and project %q, gives its "+
		"newest runs in this repository, newest first, with how each ended and how long it ran. ", project) + writerHistoryHint
}

// bulleted returns each line of lines prefixed with `- `.
func bulleted(lines []string) []string {
	items := make([]string, 0, len(lines))
	for _, line := range lines {
		items = append(items, "- "+line)
	}
	return items
}

// noneText is what a part of the Watch section says when it has nothing.
const noneText = "None."

// watchTimeText returns t in RFC 3339, or None. for the zero time.
func watchTimeText(t time.Time) string {
	if t.IsZero() {
		return noneText
	}
	return t.Format(time.RFC3339)
}

// watchWallText returns the wall time from step's start to its end, to the second, or None. when either is unknown.
func watchWallText(step *store.StepRow) string {
	if step.Started.IsZero() || step.Ended.IsZero() {
		return noneText
	}
	return step.Ended.Sub(step.Started).Round(time.Second).String()
}

// watchOrNone returns text, or None. when it is blank.
func watchOrNone(text string) string {
	if text == "" {
		return noneText
	}
	return text
}

// peerLines returns the Tasks section: each other open task and each accepted task not yet integrated, with its unit,
// title, the lines naming its spec version when it is past version 1 (taskspec.Lines), a deliverable preview,
// path count and lookup key, and the tasks it waits for; then the tasks integrated since this task's base and failed tasks
// with their failures.
func peerLines(
	ctx context.Context,
	host hostexec.Host,
	epic store.ChangeRow,
	task store.ChangeTask,
	peers []Peer,
) []string {
	var lines, integrated, failed []string
	target := epic.StoredBase
	if epic.Candidate != "" {
		target = epic.Candidate
	}
	var commits []string
	if target != "" && target != task.Build.Base {
		lines = append(
			lines,
			fmt.Sprintf(
				"Refresh target %s (candidate if present, otherwise stored base). Compare git diff %s %s.",
				target,
				task.Build.Base,
				target,
			),
		)
		var err error
		commits, err = stepCommits(ctx, host, epic.Repository, task.Build.Base, target)
		if err != nil {
			lines = append(
				lines,
				"Composition ancestry unavailable. Inspect change_get part tasks before choosing a move.",
			)
		}
	}
	for _, peer := range peers {
		other := peer.Task
		if other.Seq == task.Seq {
			continue
		}
		label := taskLabel(other.Seq)
		switch {
		case other.Status == taskOpen:
			lines = append(lines, fmt.Sprintf("- %s [open, %s] %s", label, unitOf(other), other.Title))
			lines = append(lines, specInBlock(other)...)
			lines = append(lines, fmt.Sprintf("  deliverable: %.120s", other.Deliverable),
				fmt.Sprintf("  files: %d; change_get part task, task %s", len(other.Files), label))
			if after := AfterSeqs(other.Build.After); Waiting(other) && len(after) > 0 {
				lines = append(lines, "  waits for: "+labelsOf(after))
			}
		case peer.State == Pending:
			lines = append(lines, fmt.Sprintf("- %s [accepted, not yet integrated] %s", label, other.Title))
			lines = append(lines, specInBlock(other)...)
			lines = append(lines, fmt.Sprintf("  deliverable: %.120s", other.Deliverable),
				fmt.Sprintf("  changed: %d; change_get part task, task %s", len(peer.Changed), label))
		case peer.State == Integrated && slices.Contains(commits, peer.Composed):
			integrated = append(integrated, fmt.Sprintf("- %s %s, composed as %s", label, other.Title, peer.Composed))
		case other.Status == taskFailed:
			failed = append(failed, fmt.Sprintf("- %s %s", label, other.Title), "  failure: "+other.Build.Failure)
		}
	}
	lines = append(lines, planner.ListLines("Composed in the target since this task's base", integrated)...)
	return append(lines, planner.ListLines("Failed", failed)...)
}

// specInBlock returns the spec version lines of task (taskspec.Lines), each indented two spaces to sit inside the
// task's block in the Tasks section. It returns nothing for a task at version 1 or lower.
func specInBlock(task store.ChangeTask) []string {
	spec := taskspec.Lines(task)
	block := make([]string, 0, len(spec))
	for _, line := range spec {
		block = append(block, "  "+line)
	}
	return block
}

// labelsOf returns the labels of seqs joined with commas.
func labelsOf(seqs []int64) string {
	labels := make([]string, 0, len(seqs))
	for _, seq := range seqs {
		labels = append(labels, taskLabel(seq))
	}
	return strings.Join(labels, ", ")
}

// returnLines presents the actionable request once. Gate diagnostics have
// their own section. The original result stays available by step ID.
func returnLines(step *store.StepRow) []string {
	if step == nil {
		return nil
	}
	end := "Step end: " + step.End
	if step.Reason != "" {
		end += ": " + step.Reason
	}
	lines := []string{end, "Status: " + step.Status}
	if step.ID != "" {
		lines = append(lines, "Step: "+step.ID+" (step_result, step_check)")
	}
	if ret, ok := parseImplementerReturn(step.Result); ok {
		if ret.Question != "" {
			lines = append(lines, "Question: "+ret.Question)
		}
		if ret.Reason != "" {
			lines = append(lines, "Blocker: "+ret.Reason)
		}
		if step.End == endReturned && ret.Summary != "" && ret.Summary != ret.Question {
			lines = append(lines, "Prior context: "+ret.Summary)
		}
		for _, file := range ret.DeclaredFiles {
			lines = append(lines, "Declared file: "+file.Path+" — "+file.Reason)
		}
		for _, change := range ret.GateChanges {
			lines = append(lines, "Gate change: "+change.Path+" — "+change.Reason)
		}
	}
	return append(lines, planner.ListLines("Send-backs", sendBacks(step.Checks))...)
}

func sendBacks(checks []store.StepCheck) []string {
	last := 0
	for _, check := range checks {
		last = max(last, check.Round)
	}
	var sent []string
	for _, check := range checks {
		switch {
		case check.OK || check.Name == gateCheck:
		case check.Round == last:
			sent = append(sent, fmt.Sprintf("- round %d, check %s: %s", check.Round, check.Name, check.Detail))
			sent = appendTail(sent, "stdout", check.Stdout)
			sent = appendTail(sent, "stderr", check.Stderr)
		default:
			sent = append(sent, fmt.Sprintf("- round %d, check %s:", check.Round, check.Name))
			for _, line := range earlierFailureLines(check) {
				sent = append(sent, "    "+line)
			}
		}
	}
	return sent
}

// earlierLineLimit is the most bytes of one failure line an earlier round's check gives.
const earlierLineLimit = 300

// earlierFailureLines returns the distinct failure lines of a check of an earlier round, in the order they first came:
// the failure lines of its tails (failtext.FailureLines), or, for a check with no such line, the "; "-separated
// failures of its detail. Each is trimmed and cut to earlierLineLimit bytes.
func earlierFailureLines(check store.StepCheck) []string {
	lines := failtext.FailureLines(check.Stdout + "\n" + check.Stderr)
	if len(lines) == 0 {
		lines = strings.Split(check.Detail, "; ")
	}
	seen := map[string]bool{}
	var out []string
	for _, line := range lines {
		line = cutBytes(strings.TrimSpace(line), earlierLineLimit)
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
	}
	return out
}

// cutBytes returns text cut to at most limit bytes on a rune boundary.
func cutBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// appendTail appends a tail of a check's stream to lines under label, when it has one.
func appendTail(lines []string, label, tail string) []string {
	if tail == "" {
		return lines
	}
	return append(lines, "  "+label+":", indent(lastBytes(tail, promptTailLimit)))
}

// indent returns each line of text indented by four spaces.
func indent(text string) string {
	return "    " + strings.ReplaceAll(strings.TrimRight(text, "\n"), "\n", "\n    ")
}

// lastBytes returns the last limit bytes of text, from a character start.
func lastBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[len(text)-limit:], "")
}

func captureLines(reds []store.NodeCheck) []string {
	var lines []string
	for pos, red := range reds {
		if red.ID == "" {
			continue
		}
		lines = append(
			lines,
			fmt.Sprintf("Red at the base %s: proof %d, check %s, exit %d", red.Revision, pos+1, red.ID, red.Exit),
		)
		lines = appendTail(lines, "red stdout", red.Stdout)
		lines = appendTail(lines, "red stderr", red.Stderr)
	}
	return lines
}

// gateLines returns the Gate section: the red run at the base with its exit, verdict, judge reason and the end of its
// log, the green run when the build has one, and the task's gate runs. Failed
// checks have keyed reads. Include the latest failure here exactly once.
func (r *Runner) gateLines(ctx context.Context, task store.ChangeTask, step *store.StepRow) []string {
	var lines []string
	if task.Red != nil {
		red, redLog, redStderr := r.redEvidence(ctx, task)
		lines = append(lines, fmt.Sprintf("Red at the base %s: exit %d, verdict %s: %s", red.Revision, red.Exit,
			red.Verdict, red.JudgeReason))
		lines = appendTail(lines, "red stdout", string(redLog))
		lines = appendTail(lines, "red stderr", string(redStderr))
	}
	if task.Green != nil {
		lines = append(lines, fmt.Sprintf("Green at %s: exit %d, verdict %s: %s", task.Green.Revision,
			task.Green.Exit, task.Green.Verdict, task.Green.JudgeReason))
	}
	if step == nil {
		return lines
	}
	lastFailed := -1
	for i, c := range step.Checks {
		if c.Name == gateCheck && !c.OK {
			lastFailed = i
		}
	}
	for i, check := range step.Checks {
		if check.Name != gateCheck {
			continue
		}
		if check.OK {
			lines = append(lines, fmt.Sprintf("Gate %s in round %d passed: %s", task.Gate, check.Round, check.Detail))
		} else {
			lines = append(
				lines,
				fmt.Sprintf(
					`Gate %s failed. See step_check {"id":%q,"check":"gate","round":%d}`,
					task.Gate,
					step.ID,
					check.Round,
				),
			)
			if i != lastFailed {
				continue
			}
			lines = append(lines, check.Detail)
		}
		lines = appendTail(lines, "stdout", check.Stdout)
		lines = appendTail(lines, "stderr", check.Stderr)
	}
	return lines
}

// triesLines returns the Tries section of task: each try of its current generation in order, with its number and kind.
// A try that has ended names the failure that ended it, its moved_by, gate and step, read from its outcome
// (store.Store.TryFailureOf), and its outcome: how it ended, its reason, which is the cause, and the tree it ran against.
// A try with no outcome is open. A read that fails is logged and leaves that try's failure out.
func (r *Runner) triesLines(ctx context.Context, epic string, task store.ChangeTask) []string {
	var lines []string
	for _, rung := range task.Rungs {
		lines = append(lines, fmt.Sprintf("- try %d, kind %s", rung.Rung, rung.Kind))
		if rung.Outcome == "" {
			lines = append(lines, "  outcome: open")
			continue
		}
		failure, err := r.store.TryFailureOf(ctx, epic, task.Seq, rung.Rung)
		if err != nil {
			r.logger.WarnContext(ctx, "read try failure", "epic", epic, "task", task.Seq, "try", rung.Rung, "err", err)
		}
		if failure != (store.TryFailure{}) {
			lines = append(lines, fmt.Sprintf("  ended by %s: gate: %s; step: %s", failure.MovedBy, failure.Gate,
				failure.Step))
		}
		lines = append(lines, fmt.Sprintf("  outcome: %s; reason: %s; tree: %s", rung.Outcome, rung.Reason, rung.Tree))
	}
	return lines
}

// gateCheck is the name of the check a writing step's gate run is stored under.
const gateCheck = "gate"

// historyLines returns the History section of task from the steps of epic labeled with the task (historyOf). A store
// read that fails is logged and leaves the earlier steps out.
func (r *Runner) historyLines(ctx context.Context, epic string, task store.ChangeTask) []string {
	rows, err := r.store.LabelledSteps(ctx, epic, taskLabel(task.Seq))
	if err != nil {
		r.logger.WarnContext(ctx, "read task steps", "epic", epic, "task", task.Seq, "err", err)
	}
	return historyOf(rows, task)
}

// historyOf returns the History section of task from rows, its steps in the order they started: each earlier
// orchestrator step that ended, with its decision, the fields its version changes or its question, and its reason, and
// how the implementer's next run ended, or, for a rerun, grant or re_brief that another orchestrator step followed
// before any implementer ran, that orreryd did not carry it out; a blocked one with what it lacked; or that it reached
// no decision.
func historyOf(rows []store.StepRow, task store.ChangeTask) []string {
	var lines []string
	for i, row := range rows {
		if !isOrchestratorSchema(row.Schema) || row.End == "" {
			continue
		}
		ret, ok := parseOrchestratorReturn(&row)
		switch {
		case ok && ret.Status == statusBlocked:
			lines = append(lines, fmt.Sprintf("- %s: blocked, lacking: %s", row.ID, ret.Evidence))
			continue
		case !ok:
			lines = append(lines, fmt.Sprintf("- %s: no decision (%s)", row.ID, row.End))
			continue
		}
		lines = append(lines, "- "+decisionText(task.Seq, ret))
		reruns := false
		switch ret.Decision {
		case decisionRerun, decisionGrant, decisionReBrief:
			lines = append(lines, "  version: "+changesText(ret.Version.Changed))
			reruns = true
		case decisionAsk:
			lines = append(lines, "  question: "+ret.Question.Text)
		}
		lines = append(lines, "  then: "+nextRun(rows[i+1:], reruns))
	}
	return lines
}

// changesText returns the fields a version changes, comma-separated, or `changes nothing` when it changes none.
func changesText(changed []string) string {
	if len(changed) == 0 {
		return "changes nothing"
	}
	return "changes " + strings.Join(changed, ", ")
}

// nextRun returns how the first implementer step among rows ended, or that none has run. For a decision that reruns
// the implementer, an orchestrator step before any implementer step means orreryd did not carry the decision out: it
// refused it on the state then, or handed it to the planner as a repeat.
func nextRun(rows []store.StepRow, reruns bool) string {
	for _, row := range rows {
		if reruns && isOrchestratorSchema(row.Schema) {
			return "orreryd did not carry it out, and " + row.ID + " decided the request again"
		}
		if !implementerStep(row) {
			continue
		}
		if row.End == "" {
			return "the implementer is running"
		}
		text := fmt.Sprintf("implementer step %s ended %s", row.ID, row.End)
		if row.Status != "" && row.Status != row.End {
			text += " (" + row.Status + ")"
		}
		return text
	}
	return "no implementer run since"
}
