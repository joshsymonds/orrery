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

// The limits of what an orchestrator's prompt carries: the bytes of the implementer's diff, whose middle is cut past
// it, and the bytes of each log tail.
const (
	promptDiffLimit = 48 << 10
	promptTailLimit = 4 << 10
)

// orchestratorPrompt renders the prompt of the orchestrator step that decides the request of view's task in epic, with
// peers the epic's tasks, read from host: the role text, then the sections Contract, Decisions, Task, Worktree, Watch,
// Requested files, Tasks, Return, Gate, Tries and History, each under a `## ` heading and None. when it has no lines
// (planner.WriteSection). The facts orreryd reads come before the implementer's own account of them. It returns an
// error when the contract or the task's evidence item cannot be encoded.
func (r *Runner) orchestratorPrompt(
	ctx context.Context, host hostexec.Host, epic store.EpicRow, view View, peers []Peer,
) (string, error) {
	task := view.Task
	var out strings.Builder
	out.WriteString(strings.TrimRight(OrchestratorRole, "\n") + "\n")
	contract, err := planner.ContractLines(epic)
	if err != nil {
		return "", fmt.Errorf("contract section: %w", err)
	}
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
	tree := readWorktree(ctx, host, path, task.Build.Base)
	planner.WriteSection(&out, "Worktree", tree.lines())
	watch := append(watchLines(view.Returned, tree), r.watchMeasuredLines(ctx, host, epic)...)
	planner.WriteSection(&out, "Watch", watch)
	var declared []string
	if view.Returned != nil {
		ret, _ := parseImplementerReturn(view.Returned.Result)
		declared = declaredPaths(ret.DeclaredFiles)
	}
	planner.WriteSection(
		&out,
		"Requested files",
		requestedLines(ctx, host, epic.Repository, task, declared, tree.changed, peers),
	)
	planner.WriteSection(&out, "Tasks", peerLines(ctx, host, epic.Repository, task, peers))
	planner.WriteSection(&out, "Return", returnLines(view.Returned))
	planner.WriteSection(&out, "Gate", r.gateLines(ctx, task, view.Returned))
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
	ctx context.Context, host hostexec.Host, epic store.EpicRow, task store.EpicTask,
) ([]string, error) {
	item, err := json.Marshal(task.Evidence)
	if err != nil {
		return nil, fmt.Errorf("encode evidence of %s: %w", taskLabel(task.Seq), err)
	}
	gate := "Gate: " + task.Gate
	resolved, gateErr := ResolveGate(ctx, host, epic, task.Gate, r.getenv)
	if gateErr == nil && len(resolved.Argv) > 0 {
		argv, encodeErr := json.Marshal(resolved.Argv)
		if encodeErr == nil {
			gate += " " + string(argv)
		}
	}
	lines := []string{fmt.Sprintf("%s: %s", taskLabel(task.Seq), task.Title)}
	lines = append(lines, taskspec.Lines(task)...)
	lines = append(lines,
		"Deliverable: "+task.Deliverable,
		"Files: "+listText(task.Files),
		"Test changes: "+listText(task.TestChanges),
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
	return lines, nil
}

// listText returns items joined with commas, or None. when there are none.
func listText(items []string) string {
	if len(items) == 0 {
		return "None."
	}
	return strings.Join(items, ", ")
}

// worktreeState is what an orchestrator's prompt reads of the implement worktree: its path, HEAD, status, commits since
// the base, diff stat and diff from the base, uncommitted work included, the paths that differ from the base or are
// untracked, and why the worktree could not be read, "" when it could.
type worktreeState struct {
	path, head, stat, diff string
	status, log, changed   []string
	missing                string
}

// readWorktree reads the implement worktree at path on host against base. A git command that fails leaves its part
// empty and records the first failure, so the prompt says what it could not read.
func readWorktree(ctx context.Context, host hostexec.Host, path, base string) worktreeState {
	tree := worktreeState{path: path}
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
	tree.status = splitLines(read("status", "--short", "--untracked-files=all"))
	tree.log = splitLines(read("log", "--oneline", base+"..HEAD"))
	tree.stat = read("diff", "--stat", base)
	tree.diff = read("diff", base)
	tree.changed = splitLines(read("diff", "--name-only", "--no-renames", base))
	for _, path := range splitLines(read("ls-files", "--others", "--exclude-standard")) {
		if !slices.Contains(tree.changed, path) {
			tree.changed = append(tree.changed, path)
		}
	}
	return tree
}

// lines returns the Worktree section of tree.
func (tree worktreeState) lines() []string {
	lines := []string{"Path: " + tree.path}
	if tree.head == "" {
		return append(lines, "The worktree could not be read: "+tree.missing)
	}
	lines = append(lines, "HEAD: "+tree.head)
	lines = append(lines, planner.ListLines("Status (git status --short)", tree.status)...)
	lines = append(lines, planner.ListLines("Commits since the base (git log --oneline)", tree.log)...)
	lines = append(
		lines,
		planner.ListLines("Diff stat from the base, uncommitted work included", splitLines(tree.stat))...)
	lines = append(lines, planner.ListLines("Diff from the base, uncommitted work included; untracked files are only "+
		"in the status", splitLines(cutMiddle(tree.diff, promptDiffLimit)))...)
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

// watchMeasuredLines returns the lines the Watch section adds to watchLines: the measured run time of each command of
// the epic's project, the latest run of each, newest first, and the epic's rulings on escalated requests, oldest first,
// each as a `- ` line under its label. A part with nothing has no lines, so a Watch section with neither is the one
// watchLines gives. A part that cannot be read has the one line that says why.
func (r *Runner) watchMeasuredLines(ctx context.Context, host hostexec.Host, epic store.EpicRow) []string {
	var lines []string
	project, err := projectOn(ctx, host, epic, r.getenv)
	var durations []store.MeasuredDuration
	if err == nil {
		durations, err = r.store.MeasuredDurations(ctx, project)
	}
	switch {
	case err != nil:
		lines = append(lines, unreadDurations(err))
	case len(durations) > 0:
		lines = append(lines, planner.ListLines(
			"Measured durations, the latest run of each command this repository has run, newest first",
			bulleted(durationLines(durations)))...)
	}
	if rulings := escalationRulings(epic); len(rulings) > 0 {
		lines = append(lines, planner.ListLines(
			"Earlier rulings on escalated requests, oldest first", bulleted(rulings))...)
	}
	return lines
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

// halves is how many parts cutMiddle keeps of a text it cuts: its head and its tail.
const halves = 2

// cutMiddle returns text, or, when it is longer than limit bytes, its first and last halves of limit with a line that
// says how many bytes were cut between them.
func cutMiddle(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	half := limit / halves
	head, tail := text[:half], text[len(text)-half:]
	return fmt.Sprintf("%s\n[%d bytes cut]\n%s", head, len(text)-2*half, tail)
}

// requestedLines returns the Requested files section: one line for each path the return declared beyond the task's
// owned list, given as declared, and each path the worktree changed outside the task's files, in that order and once
// each, saying whether it exists at the base and who holds it (holderOf).
func requestedLines(
	ctx context.Context, host hostexec.Host, repo string, task store.EpicTask, declared, changed []string, peers []Peer,
) []string {
	var paths []string
	for _, path := range declared {
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	for _, path := range changed {
		if !slices.Contains(task.Files, path) && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	existing := existsAtBase(ctx, host, repo, task.Build.Base, paths)
	lines := make([]string, 0, len(paths))
	for i, path := range paths {
		exists := "new at the base"
		if existing[i] {
			exists = "exists at the base"
		}
		origin := "changed outside the task's files"
		if slices.Contains(declared, path) {
			origin = "asked for"
		}
		lines = append(lines, fmt.Sprintf("- %s: %s; %s; %s", path, origin, exists, holderOf(path, task, peers).Text))
	}
	return lines
}

// existsAtBase reports, for each of paths, whether it exists at base in repo on host. It asks in one git call for all
// of them: `git cat-file --batch-check -z` gets each `<base>:<path>` NUL-terminated and answers each in input order,
// with the object's line, `<oid> <type> <size>`, for a path that exists, or `<name> missing` for one that does not. A
// failed call leaves every path new, as a failed `cat-file -e` for each path would.
func existsAtBase(ctx context.Context, host hostexec.Host, repo, base string, paths []string) []bool {
	exists := make([]bool, len(paths))
	var names []byte
	var asked []int
	for i, path := range paths {
		// A NUL ends a name for git, and per-path cat-file could never take such a path either, so it is not asked.
		if strings.Contains(path, "\x00") {
			continue
		}
		asked = append(asked, i)
		names = append(names, base+":"+path+"\x00"...)
	}
	if len(asked) == 0 {
		return exists
	}
	out, err := host.Git(ctx, hostexec.GitCall{
		Dir: repo, Args: []string{"cat-file", "--batch-check", "-z"}, Stdin: names,
	})
	if err != nil {
		return exists
	}
	// A path's answer is either its own name with " missing", which git echoes exactly, or one line for its object. The
	// echoed name is matched, not the line count, so a path with a newline in it still lines up with its answer.
	answers := string(out)
	for _, i := range asked {
		missing := base + ":" + paths[i] + " missing\n"
		if strings.HasPrefix(answers, missing) {
			answers = answers[len(missing):]
			continue
		}
		var line string
		line, answers, _ = strings.Cut(answers, "\n")
		exists[i] = len(strings.Fields(line)) == objectFields
	}
	return exists
}

// objectFields is how many fields the answer for an object has in `git cat-file --batch-check`: its oid, type and size.
const objectFields = 3

// peerLines returns the Tasks section: each other open task and each accepted task not yet integrated, with its unit,
// title, the lines naming its spec version when it is past version 1 (taskspec.Lines), its deliverable, files or
// changed paths, and the tasks it waits for; then the tasks integrated since this task's base; then the failed tasks
// with their failures.
func peerLines(ctx context.Context, host hostexec.Host, repo string, task store.EpicTask, peers []Peer) []string {
	var lines, integrated, failed []string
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
			lines = append(lines, "  deliverable: "+other.Deliverable, "  files: "+listText(other.Files))
			if after := AfterSeqs(other.Build.After); Waiting(other) && len(after) > 0 {
				lines = append(lines, "  waits for: "+labelsOf(after))
			}
		case peer.State == Pending:
			lines = append(lines, fmt.Sprintf("- %s [accepted, not yet integrated] %s", label, other.Title))
			lines = append(lines, specInBlock(other)...)
			lines = append(lines, "  deliverable: "+other.Deliverable, "  changed: "+listText(peer.Changed))
		case peer.State == Integrated && !reaches(ctx, host, repo, peer.Composed, task.Build.Base):
			integrated = append(integrated, fmt.Sprintf("- %s %s, composed as %s", label, other.Title, peer.Composed))
		case other.Status == taskFailed:
			failed = append(failed, fmt.Sprintf("- %s %s", label, other.Title), "  failure: "+other.Build.Failure)
		}
	}
	lines = append(lines, planner.ListLines("Integrated since this task's base", integrated)...)
	return append(lines, planner.ListLines("Failed", failed)...)
}

// specInBlock returns the spec version lines of task (taskspec.Lines), each indented two spaces to sit inside the
// task's block in the Tasks section. It returns nothing for a task at version 1 or lower.
func specInBlock(task store.EpicTask) []string {
	spec := taskspec.Lines(task)
	block := make([]string, 0, len(spec))
	for _, line := range spec {
		block = append(block, "  "+line)
	}
	return block
}

// reaches reports whether descendant reaches ancestor in repo on host. A comparison git cannot make reaches nothing.
func reaches(ctx context.Context, host hostexec.Host, repo, ancestor, descendant string) bool {
	if ancestor == "" || descendant == "" {
		return false
	}
	ok, err := isAncestor(ctx, host, repo, ancestor, descendant)
	return err == nil && ok
}

// labelsOf returns the labels of seqs joined with commas.
func labelsOf(seqs []int64) string {
	labels := make([]string, 0, len(seqs))
	for _, seq := range seqs {
		labels = append(labels, taskLabel(seq))
	}
	return strings.Join(labels, ", ")
}

// returnLines returns the Return section: how the implementer's step ended, its status, the question its return asks
// on a line of its own when it asks one, its whole kept return, then every failed check of its rounds, by round. A
// check of the last round is given whole, with its tails. A check of an earlier round is given by its name and its
// distinct failure lines (earlierFailureLines), so the section stays the size of one round however many rounds the
// step had.
func returnLines(step *store.StepRow) []string {
	if step == nil {
		return nil
	}
	end := "Step end: " + step.End
	if step.Reason != "" {
		end += ": " + step.Reason
	}
	lines := []string{end, "Status: " + step.Status}
	if ret, _ := parseImplementerReturn(step.Result); ret.Question != "" {
		lines = append(lines, "Question: "+ret.Question)
	}
	lines = append(lines, "Kept return: "+step.Result)
	last := 0
	for _, check := range step.Checks {
		last = max(last, check.Round)
	}
	var sent []string
	for _, check := range step.Checks {
		switch {
		case check.OK:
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
	return append(lines, planner.ListLines("Send-backs", sent)...)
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

// gateLines returns the Gate section: the red run at the base with its exit, verdict, judge reason and the end of its
// log, the green run when the build has one, and each run of the task's gate the implementer's step made, with its
// output tails.
func (r *Runner) gateLines(ctx context.Context, task store.EpicTask, step *store.StepRow) []string {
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
	for _, check := range step.Checks {
		if check.Name != gateCheck {
			continue
		}
		result := "passed"
		if !check.OK {
			result = "failed"
		}
		lines = append(lines, fmt.Sprintf("Gate %s in round %d %s: %s", task.Gate, check.Round, result, check.Detail))
		lines = appendTail(lines, "stdout", check.Stdout)
		lines = appendTail(lines, "stderr", check.Stderr)
	}
	return lines
}

// triesLines returns the Tries section of task: each try of its current generation in order, with its number and kind.
// A try that has ended names the failure that ended it, its moved_by, gate and step, read from its outcome
// (store.Store.TryFailureOf), and its outcome: how it ended, its reason, which is the cause, and the tree it ran against.
// A try with no outcome is open. A read that fails is logged and leaves that try's failure out.
func (r *Runner) triesLines(ctx context.Context, epic string, task store.EpicTask) []string {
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
func (r *Runner) historyLines(ctx context.Context, epic string, task store.EpicTask) []string {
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
func historyOf(rows []store.StepRow, task store.EpicTask) []string {
	var lines []string
	for i, row := range rows {
		if row.Schema != OrchestratorSchema || row.End == "" {
			continue
		}
		ret, ok := parseOrchestratorReturn(row.Result)
		switch {
		case ok && ret.Status == statusBlocked:
			lines = append(lines, fmt.Sprintf("- %s: blocked, lacking: %s", row.ID, ret.Evidence))
			continue
		case !ok || ret.Status != statusDone:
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
		if reruns && row.Schema == OrchestratorSchema {
			return "orreryd did not carry it out, and " + row.ID + " decided the request again"
		}
		if row.Schema != ImplementerSchema {
			continue
		}
		if row.End == "" {
			return "the implementer is running"
		}
		ret, _ := parseImplementerReturn(row.Result)
		text := fmt.Sprintf("the implementer ended %s", row.End)
		if row.Status != "" {
			text += fmt.Sprintf(", returning %s: %s", row.Status, ret.Summary)
		}
		return text
	}
	return "no implementer run since"
}
