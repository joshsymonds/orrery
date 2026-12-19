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

// FarewellOverlay pins the witness for both task captures. The first release
// can run the whole package before the second Change adds the new test.
// The agreement, reproduction and published checkout run the committed test.
const FarewellOverlay = `{"Replace":{"farewell_test.go":"farewell.witness"}}`

// FarewellCapture names the command used for the second delivery.
func FarewellCapture() []string {
	return []string{
		"/usr/bin/env",
		"go",
		"test",
		"-overlay=farewell-overlay.json",
		"-count=1",
		"-v",
		"-run",
		"^" + FarewellTest + "$",
		".",
	}
}

// farewellTitle is the farewell task's title.
const farewellTitle = "Say goodbye after the greeting"

// goodbye is what farewell() returns once the task is done.
const goodbye = hello + ", goodbye"

// FarewellPlanner returns the farewell Change's planner return: outcome complete with one task that claims
// FarewellRequirement, owns FarewellFile and FarewellTestFile, names Gate, chooses Writer with its reason, and proves
// itself by FarewellCapture in FarewellTestFile, judged by Judge.
func FarewellPlanner() ([]byte, error) { return farewellPlan(false) }

// ConcurrentFarewellPlanner uses the greeting interface on either side of a merge.
func ConcurrentFarewellPlanner() ([]byte, error) { return farewellPlan(true) }

func farewellPlan(overlap bool) ([]byte, error) {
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
	decision := oneTask
	if overlap {
		task.Deliverable = "Append goodbye to greeting() and add the pinned TestFarewell comparing against the current greeting."
		decision = "The greeting interface is already present on main."
	}
	verification, err := json.Marshal(map[string]any{
		"gates": []any{
			map[string]any{
				"gate":    Gate,
				keyRun:    true,
				keyReason: "Check both the greeting and farewell in the package.",
			},
		},
		"reproductions": []any{map[string]any{"requirement": FarewellRequirement, keyRun: true, keyReason: redAtBase}},
	})
	if err != nil {
		return nil, fmt.Errorf("workflow: encode farewell verification: %w", err)
	}
	raw, err := json.Marshal(map[string]any{
		"verification":   string(verification),
		keyStatus:        statusDone,
		"decisions":      []string{decision, redAtBase},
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
	greet, said, err := farewellAt(call, base)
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

// ReviewFarewell checks the actual diff and behavior for the integrated
// review. The committed test must be the very witness used at the base.
func ReviewFarewell(call Call, base, commit string) (string, bool, error) {
	names, err := gitRun(call, "diff", "--name-only", "--no-renames", base, commit, "--")
	if err != nil {
		return "", false, err
	}
	changed := strings.Split(names, "\n")
	greet, said, readErr := farewellAt(call, commit)
	if readErr != nil {
		return "", false, readErr
	}
	witness, err := fileAt(call, commit, FarewellTestFile)
	if err != nil {
		return "", false, err
	}
	source, err := fileAt(call, commit, FarewellFile)
	if err != nil {
		return "", false, err
	}
	// A literal answer would accidentally pass on this particular greeting.
	other, otherErr := farewellOf(source, before)
	holds := slices.Equal(changed, []string{FarewellFile, FarewellTestFile}) && greet == hello && said == goodbye &&
		otherErr == nil && other == before+", goodbye" && string(witness) == FarewellWitness
	return fmt.Sprintf(
		"%s..%s changes %v. farewell() returns %q. Uses the greeting and pinned witness within scope: %t.",
		base,
		commit,
		changed,
		said,
		holds,
	), holds, nil
}

// farewellAt returns what greeting() and farewell() return at rev.
func farewellAt(call Call, rev string) (greet, said string, err error) {
	src, err := show(call, rev)
	if err != nil {
		return "", "", err
	}
	if greet, _, err = greetingOf(src); err != nil {
		return "", "", fmt.Errorf("greeting(): %w", err)
	}
	src, err = fileAt(call, rev, FarewellFile)
	if err != nil {
		return "", "", err
	}
	said, err = farewellOf(src, greet)
	if err != nil {
		return "", "", fmt.Errorf("farewell(): %w", err)
	}
	return greet, said, nil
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

// farewellOf returns the value farewell() returns in src, a FarewellFile in which greeting() returns greet.
// farewell must take nothing and have a body of one return of string constants and greeting()
// calls joined by +.
func farewellOf(src []byte, greet string) (string, error) {
	if len(src) == 0 {
		return "", errors.New("the file is absent")
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, FarewellFile, src, parser.SkipObjectResolution)
	if err != nil {
		return "", fmt.Errorf("parse: %w", err)
	}
	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && d.Recv == nil && d.Name.Name == "farewell" {
			fn = d
			break
		}
	}
	if fn == nil {
		return "", errors.New("no func farewell")
	}
	if fn.Type.Params.NumFields() != 0 || fn.Body == nil || len(fn.Body.List) != 1 {
		return "", errors.New("farewell takes arguments or its body is not one statement")
	}
	ret, isReturn := fn.Body.List[0].(*ast.ReturnStmt)
	if !isReturn || len(ret.Results) != 1 {
		return "", errors.New("farewell's body is not one return of one value")
	}
	value, err := evaluate(ret.Results[0], greet)
	if err != nil {
		return "", err
	}
	return value, nil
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
