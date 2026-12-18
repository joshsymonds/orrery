package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/planner"
)

// The farewell Change is the joint delivery's second Change. It starts from the released greeting, where greeting()
// returns "hello" and FarewellFile, seeded with the project, has farewell() return the greeting alone. Its one task
// makes farewell() return the greeting followed by ", goodbye" and adds FarewellTest, which fails at that base with the
// test overlaid and passes once the change is made: a red witness from the test's own assertion, not a build failure.
const (
	// FarewellRequirement is the agreement's second Requirement, which the farewell task claims.
	FarewellRequirement = "R2"
	// FarewellFile holds farewell(), which the task changes.
	FarewellFile = "farewell.go"
	// FarewellTestFile holds FarewellTest, which the task adds.
	FarewellTestFile = "farewell_test.go"
	// FarewellTest is the named Go test the farewell task's evidence runs.
	FarewellTest = "TestFarewell"
)

// FarewellSeed is FarewellFile as the project starts and the greeting Change leaves it: farewell() returns the
// greeting alone.
const FarewellSeed = `package main

// farewell returns the line the program says on leaving.
func farewell() string {
	return greeting()
}
`

// FarewellFixed is FarewellFile as the farewell writer leaves it: farewell() returns the greeting, then goodbye.
const FarewellFixed = `package main

// farewell returns the line the program says on leaving.
func farewell() string {
	return greeting() + ", goodbye"
}
`

// FarewellWitness is FarewellTestFile as the farewell writer adds it.
const FarewellWitness = `package main

import "testing"

func TestFarewell(t *testing.T) {
	if got := farewell(); got != "hello, goodbye" {
		t.Errorf("farewell() = %q, want %q", got, "hello, goodbye")
	}
}
`

// FarewellCapture is the capture of the farewell's evidence: the named, uncached FarewellTest.
func FarewellCapture() []string { return captureCommand(FarewellTest) }

// farewellTitle is the farewell task's title.
const farewellTitle = "Say goodbye after the greeting"

// goodbye is what farewell() returns once the task is done.
const goodbye = hello + ", goodbye"

// FarewellPlanner returns the farewell Change's planner return: outcome complete with one task that claims
// FarewellRequirement, owns FarewellFile and FarewellTestFile, names Gate, chooses Writer with its reason, and proves
// itself by FarewellCapture in FarewellTestFile, judged by Judge.
func FarewellPlanner() ([]byte, error) {
	const (
		reason = "One expression and one new test, proven by that test: the builder's implementer fits a bounded " +
			"edit at its cost."
		deliverable = "farewell() in " + FarewellFile + " returns greeting() followed by \", goodbye\", so it " +
			"returns \"" + goodbye + "\", and " + FarewellTest + " in the new " + FarewellTestFile + " expects that."
		oneTask = "One task: the released greeting is the interface, so the farewell builds on it with no design " +
			"task."
		redAtBase = "Evidence is " + FarewellTest + ", which fails at the base with the test overlaid, where " +
			"farewell() returns the greeting alone."
	)
	task := &planner.Task{
		Writer:       Writer,
		WriterReason: reason,
		Title:        farewellTitle,
		Deliverable:  deliverable,
		Files:        []string{FarewellFile, FarewellTestFile},
		Requirements: []string{FarewellRequirement},
		Contributes:  []string{},
		TestChanges:  []string{FarewellTestFile},
		Gate:         Gate,
		Evidence: evidence.Item{
			Kind:       evidence.KindTest,
			Capture:    FarewellCapture(),
			Limit:      captureLimit,
			Artifacts:  []string{},
			Supplied:   []string{},
			Tests:      []string{FarewellTestFile},
			Conclusion: "The capture exits 0 and its -v output shows --- PASS: " + FarewellTest + ".",
			Judge:      Judge,
		},
	}
	raw, err := json.Marshal(map[string]any{
		keyStatus:        statusDone,
		"decisions":      []string{oneTask, redAtBase},
		"tasks":          []*planner.Task{task},
		"outline":        "One task makes farewell() say goodbye after the greeting, proven by " + FarewellTest + ".",
		"questions":      []any{},
		"actions":        []any{},
		"question_calls": "",
		"outcome":        "complete",
		"unresolvable":   "",
	})
	if err != nil {
		return nil, fmt.Errorf("workflow: encode the farewell planner return: %w", err)
	}
	return raw, nil
}

// WriteFarewell is the farewell writer's turn. It checks that the working tree is clean, that greeting() at HEAD
// returns "hello" and that farewell() at HEAD returns the greeting alone, then writes FarewellFixed and FarewellWitness,
// commits both and returns a done implementer return naming the commit. Any other start is an error, with nothing
// written.
func WriteFarewell(call Call) ([]byte, error) {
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
	greet, said, _, err := farewellAt(call, base)
	if err != nil {
		return nil, fmt.Errorf("workflow: read the farewell at %s: %w", base, err)
	}
	if greet != hello || said != greet {
		return nil, fmt.Errorf("workflow: at %s greeting() returns %q and farewell() %q, want %q for both", base,
			greet, said, hello)
	}
	for name, content := range map[string]string{FarewellFile: FarewellFixed, FarewellTestFile: FarewellWitness} {
		if _, err = run(call, []byte(content), "tee", "--", name); err != nil {
			return nil, err
		}
	}
	if _, err = gitRun(call, "add", "--", FarewellFile, FarewellTestFile); err != nil {
		return nil, err
	}
	if _, err = gitRun(call, "commit", "--quiet", "--message", "Say goodbye after the greeting"); err != nil {
		return nil, err
	}
	commit, err := gitRun(call, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	summary := fmt.Sprintf("Made farewell() in %s, which returned the greeting alone at %s, return %q, added %s "+
		"in %s, and committed both as %s.", FarewellFile, base, goodbye, FarewellTest, FarewellTestFile, commit)
	raw, err := json.Marshal(map[string]any{keyStatus: statusDone, "summary": summary, "commit": commit})
	if err != nil {
		return nil, fmt.Errorf("workflow: encode the farewell writer return: %w", err)
	}
	return raw, nil
}

// ReviewFarewell is the task-stage and release reviewer's turn on the farewell change from base to commit, under a
// gate of assertions assertions. Every assertion holds when the change touches exactly FarewellFile and
// FarewellTestFile, farewell() at commit returns "hello, goodbye" and FarewellTestFile declares FarewellTest.
// Otherwise the first assertion fails with one finding and the others hold. Either verdict is done.
func ReviewFarewell(call Call, base, commit string, assertions int) ([]byte, error) {
	if assertions < 1 {
		return nil, fmt.Errorf("workflow: a gate of %d assertions has no first assertion to judge", assertions)
	}
	names, err := gitRun(call, "diff", "--name-only", "--no-renames", base, commit, "--")
	if err != nil {
		return nil, err
	}
	changed := strings.FieldsFunc(names, func(r rune) bool { return r == '\n' })
	_, said, line, readErr := farewellAt(call, commit)
	seen := fmt.Sprintf("%s..%s changes %v; farewell() at %s returns %q", base, commit, changed, commit, said)
	if readErr != nil {
		seen = fmt.Sprintf("%s..%s changes %v; farewell() at %s has no value: %v", base, commit, changed, commit,
			readErr)
	}
	witness, err := fileAt(call, commit, FarewellTestFile)
	if err != nil {
		return nil, err
	}
	var problem string
	switch {
	case readErr != nil:
		problem = seen + "."
	case !slices.Equal(changed, []string{FarewellFile, FarewellTestFile}):
		problem = seen + ". The task changes " + FarewellFile + " and adds " + FarewellTestFile + " only."
	case !declares(witness, FarewellTest):
		problem = fmt.Sprintf("%s at %s declares no %s.", FarewellTestFile, commit, FarewellTest)
	case said != goodbye:
		problem = fmt.Sprintf("%s, and the task asks for %q.", seen, goodbye)
	}
	results := make([]map[string]string, assertions)
	for i := range results {
		results[i] = map[string]string{keyResult: "holds", keyEvidence: seen + "."}
	}
	findings := []map[string]string{}
	if problem != "" {
		results[0] = map[string]string{keyResult: "fails", keyEvidence: problem}
		verify := fmt.Sprintf("At %s run go test -run '^%s$' -v . and read %s.", commit, FarewellTest, FarewellFile)
		findings = append(findings, map[string]string{
			"id":        "farewell-not-goodbye",
			"claim":     problem,
			"citation":  "1",
			"location":  fmt.Sprintf("%s:%d", FarewellFile, max(line, 1)),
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
		return nil, fmt.Errorf("workflow: encode the farewell verdict: %w", err)
	}
	return raw, nil
}

// CaptureFarewell reads the farewell brief from a gatherer prompt as Capture reads the greeting's: the brief whose
// capture argv is FarewellCapture, and the finished capture of that argv at the brief's commit, when there is one.
func CaptureFarewell(prompt string) (CapturePlan, error) {
	return captureOf(prompt, "farewell", FarewellCapture())
}

// farewellAt returns what greeting() and farewell() return at rev, and the line of farewell's return.
func farewellAt(call Call, rev string) (greet, said string, line int, err error) {
	src, err := show(call, rev)
	if err != nil {
		return "", "", 0, err
	}
	if greet, _, err = greetingOf(src); err != nil {
		return "", "", 0, fmt.Errorf("greeting(): %w", err)
	}
	src, err = fileAt(call, rev, FarewellFile)
	if err != nil {
		return "", "", 0, err
	}
	said, line, err = farewellOf(src, greet)
	if err != nil {
		return "", "", 0, fmt.Errorf("farewell(): %w", err)
	}
	return greet, said, line, nil
}

// fileAt returns name as rev holds it, or empty source when rev lacks it.
func fileAt(call Call, rev, name string) ([]byte, error) {
	listed, err := gitRun(call, "ls-tree", "--name-only", rev, "--", name)
	if err != nil {
		return nil, err
	}
	if listed == "" {
		return []byte{}, nil
	}
	out, err := call(nil, gitProgram, "show", rev+":"+name)
	if err != nil {
		return nil, fmt.Errorf("workflow: read %s at %s: %w", name, rev, err)
	}
	return out, nil
}

// farewellOf returns the value farewell() returns in src, a FarewellFile in which greeting() returns greet, and the
// line of its return. farewell must take nothing and have a body of one return of string constants and greeting()
// calls joined by +.
func farewellOf(src []byte, greet string) (string, int, error) {
	if len(src) == 0 {
		return "", 0, errors.New("the file is absent")
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, FarewellFile, src, parser.SkipObjectResolution)
	if err != nil {
		return "", 0, fmt.Errorf("parse: %w", err)
	}
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && d.Recv == nil && d.Name.Name == "farewell" {
			fn = d
			break
		}
	}
	if fn == nil {
		return "", 0, errors.New("no func farewell")
	}
	if fn.Type.Params.NumFields() != 0 || fn.Body == nil || len(fn.Body.List) != 1 {
		return "", 0, errors.New("farewell takes arguments or its body is not one statement")
	}
	ret, isReturn := fn.Body.List[0].(*ast.ReturnStmt)
	if !isReturn || len(ret.Results) != 1 {
		return "", 0, errors.New("farewell's body is not one return of one value")
	}
	value, err := evaluate(ret.Results[0], greet)
	if err != nil {
		return "", 0, err
	}
	return value, fset.Position(ret.Pos()).Line, nil
}

// evaluate returns the value of expr, a string constant, a call of greeting(), which returns greet, or a sum of those.
func evaluate(expr ast.Expr, greet string) (string, error) {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return evaluate(e.X, greet)
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			value, err := strconv.Unquote(e.Value)
			if err != nil {
				return "", fmt.Errorf("read farewell literal: %w", err)
			}
			return value, nil
		}
	case *ast.CallExpr:
		if name, isIdent := e.Fun.(*ast.Ident); isIdent && name.Name == "greeting" && len(e.Args) == 0 {
			return greet, nil
		}
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			left, err := evaluate(e.X, greet)
			if err != nil {
				return "", err
			}
			right, err := evaluate(e.Y, greet)
			return left + right, err
		}
	}
	return "", fmt.Errorf("farewell returns %T, not string constants and greeting()", expr)
}

// declares reports whether src, a Go file, declares the top-level function name.
func declares(src []byte, name string) bool {
	file, err := parser.ParseFile(token.NewFileSet(), FarewellTestFile, src, parser.SkipObjectResolution)
	return err == nil && slices.ContainsFunc(file.Decls, func(d ast.Decl) bool {
		fn, isFunc := d.(*ast.FuncDecl)
		return isFunc && fn.Recv == nil && fn.Name.Name == name
	})
}
