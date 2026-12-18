package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
)

// fanoutAudience is one dependent's audience: the table key its task adds, the greeting it maps to, and the Go test
// and test file that assert it.
type fanoutAudience struct{ task, key, greeting, test, file string }

func fanoutAudiences() []fanoutAudience {
	return []fanoutAudience{
		{task: fanoutFormal, key: "formal", greeting: "Good day", test: "TestFormal", file: "formal_test.go"},
		{task: fanoutBrief, key: "brief", greeting: "Hi", test: "TestBrief", file: "brief_test.go"},
	}
}

// entry is the audience's line of the table.
func (a fanoutAudience) entry() string { return fmt.Sprintf("\t%q: %q,\n", a.key, a.greeting) }

// source is the audience's test file. Its test fails on its own assertion until the table maps the key to the
// greeting.
func (a fanoutAudience) source() string {
	const format = "package main\n\nimport \"testing\"\n\nfunc %s(t *testing.T) {\n" +
		"\tif got := audiences[%q]; got != %q {\n" +
		"\t\tt.Errorf(\"audiences[%%q] = %%q, want %%q\", %q, got, %q)\n\t}\n}\n"
	return fmt.Sprintf(format, a.test, a.key, a.greeting, a.key, a.greeting)
}

// fanoutTable is fanoutPath holding entries: fanoutInterface lands it with none.
func fanoutTable(entries ...string) string {
	const head = "package main\n\n" +
		"// audiences maps each audience to the greeting it hears. Each audience's task adds its entry.\n" +
		"var audiences = map[string]string{\n"
	return head + strings.Join(entries, "") + "}\n"
}

// fanoutPrior is the resolution Setup records for the dependents' conflict: fanoutFormal's line alone.
func fanoutPrior() string { return fanoutTable(fanoutAudiences()[0].entry()) }

// fanoutSides returns the dependents whose lines text holds.
func fanoutSides(text string) []string {
	var sides []string
	for _, a := range fanoutAudiences() {
		if strings.Contains(text, a.entry()) {
			sides = append(sides, a.task)
		}
	}
	return sides
}

// fanoutFiles are the files the fan-out's tasks change.
func fanoutFiles() []string {
	return []string{
		workflow.GreetingFile, workflow.TestFile, fanoutPath, fanoutAudiences()[0].file, fanoutAudiences()[1].file,
	}
}

// fanoutExample is the CLI example of main the Change's approach asks fanoutInterface to append to
// workflow.TestFile.
const fanoutExample = "\nfunc Example() {\n\tmain()\n\t// Output: hello\n}\n"

// fanoutArgv is the capture of the evidence item that proves test, as workflow.Planner's item captures TestGreeting.
func fanoutArgv(test string) []string {
	return []string{"/usr/bin/env", "go", "test", "-count=1", "-v", "-run", "^" + test + "$", "."}
}

func fanoutItem(test, file string) evidence.Item {
	return evidence.Item{
		Kind: evidence.KindTest, Capture: fanoutArgv(test), Limit: 300, Artifacts: []string{},
		Supplied: []string{}, Tests: []string{file}, Judge: workflow.Judge,
		Conclusion: "The capture exits 0 and its -v output shows --- PASS: " + test + ".",
	}
}

// fanoutWork is the case's scripted participants. A turn the fan-out does not change is the successful delivery's.
type fanoutWork struct{ d *delivery }

func (w *fanoutWork) play(ctx context.Context, t *turn) (string, error) {
	var raw []byte
	var err error
	switch {
	case t.role == "planner" && strings.Contains(t.Prompt, "These briefs you hold have no capture:"):
		raw, err = w.capture(t)
	case t.role == "planner" && fanoutCaptureBrief.MatchString(t.Prompt):
		raw, err = w.capture(t)
	case t.role == "planner":
		raw, err = w.plan(t)
	case t.role == "implementer":
		raw, err = fanoutWrite(ctx, t)
	case t.role == "integrator" && fanoutSchema(t, "Task integrator return"):
		raw, err = fanoutIntegrate(t)
	case t.role == "verifier" && stageReview(t.Prompt):
		raw, err = witness.VerifySelected(ctx, t.call, t.Prompt)
	case t.role == "verifier" && fanoutSchema(t, "Design judge return"):
		raw, err = fanoutDesign(t)
	case t.role == "judge" && strings.HasPrefix(t.Prompt, "You choose the verification one commit"):
		raw, err = fanoutChoice(t)
	case t.role == "judge" && strings.Contains(t.Prompt, "Gate: evidence_judge"):
		return fanoutEvidence(t)
	case strings.HasPrefix(t.role, "orrery-reviewer-"):
		raw, err = fanoutReview(t)
	default:
		return w.d.standard(ctx, t)
	}
	t.Structured = raw
	return string(raw), err
}

// fanoutSchema reports whether the turn's step returns under a schema that holds text, such as its title.
func fanoutSchema(t *turn, text string) bool {
	return t.Policy != nil && strings.Contains(string(t.Policy.Schema), text)
}

func fanoutGit(t *turn, args ...string) (string, error) {
	out, err := t.run(append([]string{"git"}, args...)...)
	return strings.TrimSpace(string(out)), err
}

// fanoutEmit records a fan-out event of the turn, from its role and process.
func (t *turn) fanoutEmit(kind journeys.Kind, name, phase string, f fanoutFact) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	e := journeys.Event{Source: "peer", Kind: kind, Name: name, Phase: phase, Data: data}
	e.Role, e.Attempt, e.Host = t.role, t.Attempt, t.Host
	if phase == "end" {
		e.Outcome = "ok"
	}
	t.rec.Emit(e)
	return nil
}

func (w *fanoutWork) plan(t *turn) ([]byte, error) {
	closing := strings.Contains(t.Prompt, "## Unclaimed requirements\nNone.") &&
		!slices.ContainsFunc([]string{fanoutInterface, fanoutFormal, fanoutBrief}, func(task string) bool {
			return !strings.Contains(t.Prompt, "\n- "+task+" [done] ")
		})
	if closing && !w.d.closed.Swap(true) {
		return []byte(`{"status":"done","decisions":["T1 proved R1, and T2 and T3 integrated after it."],` +
			`"tasks":[],"outline":"The audience table and both audiences are integrated.","questions":[],` +
			`"actions":[],"question_calls":"","outcome":"complete","unresolvable":""}`), nil
	}
	if w.d.planned.Swap(true) {
		return nil, errors.New("unexpected replan")
	}
	const (
		title  = "Land the audience table and return hello"
		reason = "A bounded edit with a named test: the builder's implementer fits it at its cost."
	)
	tasks := []*planner.Task{{
		Writer: workflow.Writer, WriterReason: reason, Title: title, Kind: store.TaskKindDesign,
		Deliverable: fanoutPath + " declares the empty table audiences, map[string]string, that each audience's " +
			"task adds one entry to, and greeting() in " + workflow.GreetingFile + " returns \"hello\", so " +
			workflow.TestName + " in " + workflow.TestFile + " passes. Append an Example of main to " +
			workflow.TestFile + ".",
		Files:        []string{workflow.GreetingFile, workflow.TestFile, fanoutPath},
		Requirements: []string{workflow.Requirement},
		Contributes:  []string{},
		TestChanges:  []string{workflow.TestFile},
		Gate:         workflow.Gate,
		Evidence:     fanoutItem(workflow.TestName, workflow.TestFile),
	}}
	for _, a := range fanoutAudiences() {
		tasks = append(tasks, &planner.Task{
			Writer: workflow.Writer, WriterReason: reason, Title: "Greet the " + a.key + " audience",
			Deliverable: fmt.Sprintf("%s maps %q to %q, and %s in %s asserts that entry. It fails at the base, "+
				"whose table is empty.", fanoutPath, a.key, a.greeting, a.test, a.file),
			Files: []string{fanoutPath, a.file}, Requirements: []string{}, Contributes: []string{},
			TestChanges: []string{a.file}, DependsOn: []string{title}, Gate: workflow.Gate,
			Evidence: fanoutItem(a.test, a.file),
		})
	}
	return json.Marshal(map[string]any{
		"status": "done",
		"decisions": []string{
			"T1 is a design task: the audience table is the interface both audiences build against, landed " +
				"with the greeting R1 claims.",
			"T2 and T3 depend on T1 alone and build in parallel. Both add a line to " + fanoutPath +
				", which integration merges.",
		},
		"tasks":          tasks,
		"outline":        "Land the audience table and hello first, then add both audiences in parallel.",
		"questions":      []any{},
		"actions":        []any{},
		"question_calls": "",
		"outcome":        "complete",
		"unresolvable":   "",
	})
}

var fanoutCaptureBrief = regexp.MustCompile(`(?ms)^\s*Brief ([0-9a-f]{32}):.*?commit: ([0-9a-f]{40})\s+` +
	`capture argv: (\[[^\n]+\])\s+limit: (?:60|300) seconds\s+artifacts: none\s*$`)

// A second task can request a capture after the first brief has already
// gone out. The gatherer's return check supplies the outstanding work.
var fanoutAdditional = regexp.MustCompile(`(?m)^  ([0-9a-f]{32}): item T[123], phase [a-z]+, ` +
	`commit ([0-9a-f]{40}), capture argv (\[[^\n]+\]); conclusion:`)

// capture submits each requested test or attaches a matching prior capture.
func (w *fanoutWork) capture(t *turn) ([]byte, error) {
	matches := fanoutCaptureBrief.FindAllStringSubmatch(t.Prompt, -1)
	if len(matches) == 0 {
		matches = fanoutAdditional.FindAllStringSubmatch(t.Prompt, -1)
	}
	if len(matches) == 0 {
		return nil, errors.New("missing fan-out brief")
	}
	for _, match := range matches {
		if err := w.submit(t, match); err != nil {
			return nil, err
		}
	}
	return json.Marshal(map[string]string{
		"status": "done", "note": "Submitted each named test at its requested revision.",
	})
}

func (w *fanoutWork) submit(t *turn, match []string) error {
	brief, commit := match[1], match[2]
	var argv []string
	if err := json.Unmarshal([]byte(match[3]), &argv); err != nil {
		return err
	}
	i := slices.IndexFunc(fanoutTests(), func(test string) bool { return slices.Equal(argv, fanoutArgv(test)) })
	if i < 0 {
		return errors.New("wrong fan-out command")
	}
	identity := commit + match[3]
	if prior, duplicate := w.d.captured.LoadOrStore(brief, nil); duplicate {
		if prior != identity {
			return errors.New("changed or unfinished fan-out brief")
		}
		t.rec.Emit(journeys.Event{Source: "gatherer", Kind: journeys.Protocol, Name: "already-submitted"})
		return nil
	}
	tool := "evidence_capture"
	input := map[string]any{"briefs": []string{brief}, "commit": commit, "argv": argv}
	input["cores"], input["memory"] = 3, 800000000
	if previous := fanoutPrevious(t.Prompt, commit, match[3]); previous != "" {
		tool, input = "evidence_attach", map[string]any{"briefs": []string{brief}, "capture": previous}
	}
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	out, err := t.call(body, "/bin/orrery", "tool", tool)
	if err != nil {
		return err
	}
	w.d.captured.Store(brief, identity)
	t.Calls = append(t.Calls, peer.ToolCall{Name: "mcp__orrery__" + tool, Input: body, Output: string(out)})
	t.rec.Emit(journeys.Event{Source: "gatherer", Kind: journeys.Proof, Name: tool, Outcome: "ok"})
	return nil
}

// fanoutPrevious returns the finished capture of argv the prompt's inventory lists at commit, or "".
func fanoutPrevious(prompt, commit, argv string) string {
	line := regexp.MustCompile(`^([0-9a-f]{32}): epic [^,]+, argv ` + regexp.QuoteMeta(argv) +
		`, runner [^,]*, files none, ended at [^,]+, exit [01], timed out false, answers `)
	current := false
	for raw := range strings.Lines(prompt) {
		entry := strings.TrimSpace(raw)
		if strings.HasPrefix(entry, "captures at ") {
			current = entry == "captures at "+commit+", oldest first:"
			continue
		}
		if prior := line.FindStringSubmatch(entry); current && prior != nil {
			return prior[1]
		}
	}
	return ""
}

var fanoutTaskBrief = regexp.MustCompile(
	`(?m)^You implement task (T\d+) of epic .* whose task base is [0-9a-f]{40}\.$`)

// fanoutWrite is a writer's turn. fanoutInterface's writer lands the empty table, hello and the CLI example on the
// project's first commit. A dependent's writer reports the interface its base holds, holds until the owner releases
// both dependents, and adds its audience to the table it finds there. Each commits its files and reports the commit.
func fanoutWrite(ctx context.Context, t *turn) ([]byte, error) {
	m := fanoutTaskBrief.FindStringSubmatch(t.Prompt)
	if m == nil {
		return nil, errors.New("missing fan-out task")
	}
	if dirty, err := fanoutGit(t, "status", "--porcelain"); err != nil || dirty != "" {
		return nil, errors.Join(err, errors.New("the working tree is not clean"))
	}
	task := m[1]
	var files map[string]string
	var err error
	if task == fanoutInterface {
		files, err = fanoutInterfaceFiles(t)
	} else {
		files, err = fanoutDependentFiles(ctx, t, task)
	}
	if err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(files))
	for _, name := range names {
		if _, err = t.call([]byte(files[name]), "tee", "--", name); err != nil {
			return nil, err
		}
	}
	if _, err = fanoutGit(t, append([]string{"add", "--"}, names...)...); err != nil {
		return nil, err
	}
	if _, err = fanoutGit(t, "commit", "--quiet", "--message", "Write "+task+" of the audiences"); err != nil {
		return nil, err
	}
	commit, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	written := fanoutFact{Task: task, Commit: commit}
	if emitErr := t.fanoutEmit(journeys.Command, fanoutWritten, "end", written); emitErr != nil {
		return nil, emitErr
	}
	summary := fmt.Sprintf("Wrote %v for %s and committed %s.", names, task, commit)
	return json.Marshal(map[string]string{"status": "done", "commit": commit, "summary": summary})
}

func fanoutInterfaceFiles(t *turn) (map[string]string, error) {
	start, err := fanoutGit(t, "show", "HEAD:"+workflow.GreetingFile)
	if err != nil {
		return nil, err
	}
	listed, err := fanoutGit(t, "ls-tree", "--name-only", "HEAD", "--", fanoutPath)
	if err != nil {
		return nil, err
	}
	if start != strings.TrimSpace(project.Files()[workflow.GreetingFile]) || listed != "" {
		return nil, errors.New("the base is not the project's first commit")
	}
	test, err := t.run("cat", "--", workflow.TestFile)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		workflow.GreetingFile: project.Fixed,
		workflow.TestFile:     string(test) + fanoutExample,
		fanoutPath:            fanoutTable(),
	}, nil
}

func fanoutDependentFiles(ctx context.Context, t *turn, task string) (map[string]string, error) {
	i := slices.IndexFunc(fanoutAudiences(), func(a fanoutAudience) bool { return a.task == task })
	if i < 0 {
		return nil, errors.New("unexpected fan-out task")
	}
	merges, err := fanoutGit(t, "log", "--merges", "--format=%P%x09%s", "HEAD")
	if err != nil {
		return nil, err
	}
	base := fanoutFact{Task: task}
	for line := range strings.Lines(merges) {
		parents, subject, _ := strings.Cut(strings.TrimSpace(line), "\t")
		fields := strings.Fields(parents)
		if len(fields) == 2 && strings.HasPrefix(subject, "Merge "+fanoutInterface+" ") {
			base.Interface = fields[1]
			break
		}
	}
	if emitErr := t.fanoutEmit(journeys.Proof, fanoutBase, "end", base); emitErr != nil {
		return nil, emitErr
	}
	if emitErr := t.fanoutEmit(journeys.Barrier, fanoutWriters, "hold", fanoutFact{Task: task}); emitErr != nil {
		return nil, emitErr
	}
	released, err := t.rec.Await(ctx, func(e journeys.Event) bool {
		return e.Source == "owner" && e.Kind == journeys.Barrier && e.Name == fanoutWriters && e.Phase != "hold"
	})
	if err != nil || released.Phase != "met" {
		return nil, errors.Join(err, errors.New("the owner did not release both writers"))
	}
	table, err := fanoutGit(t, "show", "HEAD:"+fanoutPath)
	if err != nil || table != strings.TrimSpace(fanoutTable()) {
		return nil, errors.Join(err, errors.New("the base lacks the empty audience table"))
	}
	a := fanoutAudiences()[i]
	return map[string]string{fanoutPath: fanoutTable(a.entry()), a.file: a.source()}, nil
}
