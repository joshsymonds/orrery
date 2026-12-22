// Package workflow scripts the model participants of the delivery journey: the planner that plans one task, the writer
// that edits and commits it, and the task-stage reviewer that inspects the actual diff. Each script answers with the
// structured return its production role is held to: planner.Schema, build.ImplementerSchema and gates.VerdictSchema.
//
// The project is a tiny Go module, journey.local/greeting, that prints greeting() and a newline. Its greeting.go
// returns "before" and its TestGreeting expects "hello". The scripts read and change the project only through a Call,
// which the caller runs in the participant's own working directory, so no script reaches a host or the fixture.
//
// The writer and the reviewer judge greeting.go by what greeting() returns, not by its text: the file is parsed and
// type-checked on its own, and greeting's body must be one return of a constant string. Layout, comments and how the
// constant is spelled do not matter.
package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/planner"
)

// Call runs argv in the participant's working directory with input on its stdin and returns its stdout. An argv that
// fails is an error.
type Call func(input []byte, argv ...string) ([]byte, error)

// The plan's names. The fixture defines each: Requirement on the Design, Gate as a command gate in the project, Writer
// as an eligible writer profile and Judge as a role.
const (
	// Requirement is the Design's one Requirement, which the task claims.
	Requirement = "R1"
	// Gate is the project's command gate the task names.
	Gate = "check"
	// Writer is the writer profile the planner chooses: implementer, the role the builder has always run a task's
	// writer under, offered as a profile by its writer_guide.
	Writer = "implementer"
	// Judge is the role that judges the task's red and green runs.
	Judge = "verifier"
	// GreetingFile is the file the task owns and the writer overwrites.
	GreetingFile = "greeting.go"
	// TestFile holds TestGreeting, the task's named Go test.
	TestFile = "greeting_test.go"
	// TestName is the named Go test the task's evidence runs.
	TestName = "TestGreeting"
)

// The project's files at its first commit, by name: go.mod, main.go, GreetingFile and TestFile.
const (
	GoMod = "module journey.local/greeting\n\ngo 1.22\n"
	Main  = `package main

import "fmt"

func main() {
	fmt.Println(greeting())
}
`
	Greeting = `package main

func greeting() string {
	return "before"
}
`
	Test = `package main

import "testing"

func TestGreeting(t *testing.T) {
	if got := greeting(); got != "hello" {
		t.Fatalf("greeting() = %q, want %q", got, "hello")
	}
}
`
)

// Fixed is GreetingFile as the delivery leaves it: greeting returns "hello".
const Fixed = `package main

func greeting() string {
	return "hello"
}
`

// The greetings: the one the project starts with and the one the request asks for.
const (
	before = "before"
	hello  = "hello"
)

// captureLimit is the task evidence's limit in seconds: room for a cold go test of one tiny package.
const keyReason = "reason"
const keyRun = "run"
const captureLimit = 300

// The keys of the returns this package writes, as the production schemas spell them.
const (
	keyStatus   = "status"
	keyEvidence = "evidence"
	keyResult   = "result"
	statusDone  = "done"
	gitProgram  = "git"
)

func captureCommand(name string, flags ...string) []string {
	cmd := append([]string{"/usr/bin/env", "go", "test"}, flags...)
	return append(cmd, "-count=1", "-v", "-run", "^"+name+"$", ".")
}

// Planner returns the planner turn's return: outcome complete with one task that claims Requirement, owns GreetingFile,
// names Gate, chooses Writer with its reason, and proves itself by TestName in TestFile, judged by Judge. The task is
// encoded by planner.Task's own MarshalJSON, the form planner.Parse reads.
func Planner() ([]byte, error) {
	return GatePlan(Gate)
}

// GatePlan selects verification in the same turn as the task. A project
// may name a narrower task gate and additional Done gates.
func GatePlan(taskGate string, extra ...kinds.GateChoice) ([]byte, error) {
	return greetingPlan(taskGate, extra, false)
}

// OverlapPlanner overlays the stronger test until the writer commits it.
// The other Change can run the original package on their shared base.
func OverlapPlanner() ([]byte, error) { return greetingPlan(Gate, nil, true) }

func greetingPlan(taskGate string, extra []kinds.GateChoice, overlap bool) ([]byte, error) {
	const (
		reason = "A constant and a CLI example, proven by the example and an existing named " +
			"test: the builder's implementer fits a bounded edit at its cost."
		deliverable = "greeting() in " + GreetingFile + " returns \"hello\", so the program prints hello and a " +
			"newline and " + TestName + " in " + TestFile + " passes. Append an Example of main to " + TestFile + "."
		oneTask = "One task: the request changes one constant in " + GreetingFile + ", so there is no interface " +
			"to land first and no design task."
		redAtBase = "Evidence is " + TestName + ", which fails at the base, where greeting() returns \"before\"."
	)
	item := evidence.Item{
		Kind:       evidence.KindTest,
		Capture:    captureCommand(TestName),
		Limit:      captureLimit,
		Artifacts:  []string{},
		Supplied:   []string{},
		Tests:      []string{TestFile},
		Conclusion: "The capture exits 0 and its -v output shows --- PASS: " + TestName + ".",
		Judge:      Judge,
	}
	task := &planner.Task{
		Writer:       Writer,
		WriterReason: reason,
		Title:        "Return hello from greeting",
		Deliverable:  deliverable,
		Files:        []string{GreetingFile, TestFile},
		Requirements: []string{Requirement},
		Contributes:  []string{},
		TestChanges:  []string{TestFile},
		Gate:         taskGate,
		Evidence:     item,
	}
	if overlap {
		task.Evidence.Capture = captureCommand(TestName, "-overlay=greeting-overlay.json")
		task.Deliverable = "Commit the stronger greeting.witness as greeting_test.go and return hello without changing the signature."
		task.WriterReason = "The change is confined to the greeting value and its test."
	}
	return taskPlan(task, Requirement, oneTask, redAtBase, extra)
}

// ControlsPlan pairs a test that the writer will introduce with an existing
// control. Both selectors exit zero before the change for different reasons.
func ControlsPlan() ([]byte, error) {
	task := &planner.Task{
		Writer: Writer, WriterReason: "A small greeting function and one new test.",
		Title: "Return hello from greeting",
		Deliverable: "Add TestGreeting to greeting_test.go. Show it fails for the old greeting, then " +
			"make greeting return hello. Preserve TestNonEmpty.",
		Files: []string{GreetingFile, TestFile}, TestChanges: []string{TestFile},
		Requirements: []string{Requirement}, Contributes: []string{}, Gate: Gate,
		Evidence: evidence.Item{
			Kind: evidence.KindTest, Tests: []string{TestFile},
			Capture: captureCommand(TestName), Limit: captureLimit, Judge: Judge,
			Conclusion: "TestGreeting runs and passes.", BaselineShows: "no tests to run",
		},
		AdditionalEvidence: []evidence.Item{{
			Kind: evidence.KindCapture, Capture: captureCommand("TestNonEmpty"),
			Limit: captureLimit, Judge: Judge, Conclusion: "TestNonEmpty still runs and passes.",
			BaselineShows: "--- PASS: TestNonEmpty",
		}},
	}
	return taskPlan(
		task,
		Requirement,
		"One change preserves the existing control.",
		"TestGreeting is absent at the base.",
		nil,
	)
}

// CLIPlan keeps the named red capture and selects both reported gates.
func CLIPlan() ([]byte, error) {
	task := &planner.Task{
		Writer:       Writer,
		WriterReason: "One formatter and its in-process test fit a single implementer.",
		Title:        "Escape names for greet --json",
		Deliverable:  "Use encoding/json for machine output. Add a plain-mode Example in greeting_test.go.",
		Files:        []string{GreetingFile, TestFile},
		Requirements: []string{Requirement},
		Contributes:  []string{},
		TestChanges:  []string{TestFile},
		Gate:         "check_changed",
		Evidence: evidence.Item{
			Kind:       evidence.KindTest,
			Capture:    captureCommand(TestName),
			Limit:      captureLimit,
			Artifacts:  []string{},
			Supplied:   []string{},
			Tests:      []string{TestFile},
			Conclusion: "TestGreeting passes and decodes the original name.",
			Judge:      Judge,
		},
	}
	return taskPlan(
		task, Requirement,
		"One task preserves the parser and plain mode.",
		"Reproduce malformed JSON with TestGreeting before editing.",
		[]kinds.GateChoice{
			{Gate: "check_changed", Run: true, Reason: "Check the affected CLI alongside the whole module."},
		},
	)
}

func taskPlan(task *planner.Task, reproduced, oneTask, redAtBase string, extra []kinds.GateChoice) ([]byte, error) {
	gates := append([]kinds.GateChoice{{
		Gate: Gate, Run: true, Reason: "The task changes Go code the check gate builds and tests.",
	}}, extra...)
	verification, err := json.Marshal(map[string]any{
		"gates":         gates,
		"reproductions": []any{map[string]any{"requirement": reproduced, keyRun: true, keyReason: redAtBase}},
	})
	if err != nil {
		return nil, fmt.Errorf("workflow: encode verification: %w", err)
	}
	raw, err := json.Marshal(map[string]any{
		"verification": string(verification),
		keyStatus:      statusDone,
		"decisions":    []string{oneTask, redAtBase},
		"tasks":        []*planner.Task{task},
		"questions":    []any{},
		"actions":      []any{},
		"outcome":      "complete",
	})
	if err != nil {
		return nil, fmt.Errorf("workflow: encode the planner return: %w", err)
	}
	return raw, nil
}

// CLIExample is the agreed demonstration that accompanies the greeting implementation.
const CLIExample = `
func Example() {
	main()
	// Output: hello
}
`

// Write is the writer's turn. It checks that the working tree is clean and that GreetingFile at HEAD returns "before",
// then adds a CLI example, overwrites GreetingFile with fixed, commits both and returns done. It does
// not judge fixed: the reviewer and the proofs do. A start other than the one the project begins with is an error, with
// nothing written.
func Write(call Call, fixed string) ([]byte, error) {
	dirty, err := gitRun(call, "status", "--porcelain")
	if err != nil {
		return nil, err
	}
	if dirty != "" {
		return nil, fmt.Errorf("workflow: the working tree is not clean: %s", dirty)
	}
	base, err := gitRun(call, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	src, err := show(call, base)
	if err != nil {
		return nil, err
	}
	start, _, err := greetingOf(src)
	if err != nil {
		return nil, fmt.Errorf("workflow: read greeting() at %s: %w", base, err)
	}
	if start != before {
		return nil, fmt.Errorf("workflow: greeting() at %s returns %q, want %q", base, start, before)
	}
	if _, err = run(call, []byte(CLIExample), "tee", "-a", "--", TestFile); err != nil {
		return nil, err
	}
	if _, err = run(call, []byte(fixed), "tee", "--", GreetingFile); err != nil {
		return nil, err
	}
	if _, err = gitRun(call, "add", "--", GreetingFile, TestFile); err != nil {
		return nil, err
	}
	if _, err = gitRun(call, "commit", "--quiet", "--message", "Rewrite "+GreetingFile+" for the task"); err != nil {
		return nil, err
	}
	return []byte(`{"status":"done"}`), nil
}

// Review is the task-stage reviewer's turn on the change from base to commit, under a gate of assertions assertions. It
// reads the actual diff and the commit's GreetingFile. When the diff adds the CLI example and changes GreetingFile and its greeting returns
// "hello", every assertion holds. Otherwise the first assertion, the change does what the task asked, fails with one
// finding and the others hold. Either verdict is done.
func Review(call Call, base, commit string, assertions int) ([]byte, error) {
	result, _, err := ReviewWithPaths(call, base, commit, assertions)
	return result, err
}

// ReviewWithPaths returns the paths used for the judgment so the same
// reviewer can challenge earlier check selections against the same diff.
func ReviewWithPaths(call Call, base, commit string, assertions int) ([]byte, []string, error) {
	if assertions < 1 {
		return nil, nil, fmt.Errorf("workflow: a gate of %d assertions has no first assertion to judge", assertions)
	}
	names, err := gitRun(call, "diff", "--name-only", "--no-renames", base, commit, "--")
	if err != nil {
		return nil, nil, err
	}
	changed := strings.FieldsFunc(names, func(r rune) bool { return r == '\n' })
	result, err := reviewChanges(call, base, commit, assertions, changed)
	return result, changed, err
}

func reviewChanges(call Call, base, commit string, assertions int, changed []string) ([]byte, error) {
	src, err := show(call, commit)
	if err != nil {
		return nil, err
	}
	got, line, readErr := greetingOf(src)
	seen := fmt.Sprintf("%s..%s changes %v; greeting() at %s returns %q", base, commit, changed, commit, got)
	if readErr != nil {
		seen = fmt.Sprintf("%s..%s changes %v; %s at %s gives no greeting() value: %v", base, commit, changed,
			GreetingFile, commit, readErr)
	}
	initial, err := gitRun(call, "show", base+":"+TestFile)
	if err != nil {
		return nil, err
	}
	updated, err := gitRun(call, "show", commit+":"+TestFile)
	if err != nil {
		return nil, err
	}
	var problem string
	switch {
	case readErr != nil:
		problem = seen + "."
	case !slices.Equal(changed, []string{GreetingFile, TestFile}):
		problem = seen + ". The task requires the implementation and CLI example only."
	case updated != initial+"\n"+strings.TrimSuffix(CLIExample, "\n"):
		problem = "The diff must preserve TestGreeting and append the CLI example."
	case got != hello:
		problem = fmt.Sprintf("%s, and the task asks for %q.", seen, hello)
	}
	results := make([]map[string]string, assertions)
	for i := range results {
		results[i] = map[string]string{keyResult: "holds", keyEvidence: seen + "."}
	}
	findings := []map[string]string{}
	if problem != "" {
		results[0] = map[string]string{keyResult: "fails", keyEvidence: problem}
		verify := fmt.Sprintf("At %s run go test -run '^%s$' -v . and read %s.", commit, TestName, GreetingFile)
		findings = append(findings, map[string]string{
			"claim":     problem,
			"citation":  "#1",
			"location":  fmt.Sprintf("%s:%d", GreetingFile, max(line, 1)),
			keyEvidence: problem,
			"verify_by": verify,
		})
	}
	raw, err := json.Marshal(map[string]any{
		keyStatus:              statusDone,
		"findings":             findings,
		"observations":         []any{},
		"missing_evidence":     []string{},
		"test_runner_requests": []any{},
		"results":              results,
	})
	if err != nil {
		return nil, fmt.Errorf("workflow: encode the verdict: %w", err)
	}
	return raw, nil
}

// run returns the trimmed output of argv through call, with input on its stdin.
func run(call Call, input []byte, argv ...string) (string, error) {
	out, err := call(input, argv...)
	if err != nil {
		return "", fmt.Errorf("workflow: %v: %w", argv, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// gitRun returns the trimmed output of git args through call.
func gitRun(call Call, args ...string) (string, error) {
	return run(call, nil, append([]string{gitProgram}, args...)...)
}

// show returns GreetingFile as rev holds it. A rev without GreetingFile gives empty source, which greetingOf refuses.
func show(call Call, rev string) ([]byte, error) {
	listed, err := gitRun(call, "ls-tree", "--name-only", rev, "--", GreetingFile)
	if err != nil {
		return nil, err
	}
	if listed == "" {
		return []byte{}, nil
	}
	out, err := call(nil, gitProgram, "show", rev+":"+GreetingFile)
	if err != nil {
		return nil, fmt.Errorf("workflow: read %s at %s: %w", GreetingFile, rev, err)
	}
	return out, nil
}

// greetingOf returns the value greeting() returns in src, a GreetingFile, and the line of its return. src must parse
// and type-check on its own, and greeting must take nothing and have a body of one return of a constant string.
func greetingOf(src []byte) (string, int, error) {
	if len(src) == 0 {
		return "", 0, errors.New("the file is absent")
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, GreetingFile, src, parser.SkipObjectResolution)
	if err != nil {
		return "", 0, fmt.Errorf("parse: %w", err)
	}
	info := &types.Info{Types: make(map[ast.Expr]types.TypeAndValue)}
	if _, err = new(types.Config).Check(file.Name.Name, fset, []*ast.File{file}, info); err != nil {
		return "", 0, fmt.Errorf("type-check: %w", err)
	}
	fn := greetingDecl(file)
	if fn == nil {
		return "", 0, errors.New("no func greeting")
	}
	if fn.Type.Params.NumFields() != 0 || fn.Body == nil || len(fn.Body.List) != 1 {
		return "", 0, errors.New("greeting takes arguments or its body is not one statement")
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return "", 0, errors.New("greeting's body is not one return of one value")
	}
	value := info.Types[ret.Results[0]].Value
	if value == nil || value.Kind() != constant.String {
		return "", 0, errors.New("greeting does not return a constant string")
	}
	return constant.StringVal(value), fset.Position(ret.Pos()).Line, nil
}

func greetingDecl(file *ast.File) *ast.FuncDecl {
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if candidate, isFunc := decl.(*ast.FuncDecl); isFunc && candidate.Recv == nil &&
			candidate.Name.Name == "greeting" {
			fn = candidate
		}
	}
	return fn
}

// QueryPlan asks for a narrow SQL change against the existing test and key.
func QueryPlan() ([]byte, error) {
	task := &planner.Task{
		Writer:       Writer,
		WriterReason: "A single query and its plan fit one implementer.",
		Title:        "Read the latest greeting",
		Deliverable:  "Fix latest.sql to seek account 1's newest row. Compare executed plans and shared buffers.",
		Files:        []string{"latest.sql"},
		Requirements: []string{Requirement},
		Contributes:  []string{},
		TestChanges:  []string{},
		Gate:         Gate,
		Evidence: evidence.Item{
			Kind:       evidence.KindTest,
			Capture:    captureCommand(TestName),
			Limit:      captureLimit,
			Artifacts:  []string{},
			Supplied:   []string{},
			Tests:      []string{TestFile},
			Conclusion: "TestGreeting reads hello from account 1.",
			Judge:      Judge,
		},
	}
	return taskPlan(
		task, Requirement,
		"The existing key supports a reverse scan.",
		"Reproduce TestGreeting returning the oldest record before editing.",
		nil,
	)
}
