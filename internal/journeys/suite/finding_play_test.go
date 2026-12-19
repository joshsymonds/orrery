package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// The participants of the repair-review case (findingCase). Every turn the case does not script is the successful
// delivery's own (delivery.standard).
const (
	// findingWriter is the role the task's writer runs as: the profile the planner chooses.
	findingWriter = workflow.Writer
	// findingPrintsBefore is the finding the case's reviewer raises against a greeting.go that prints from init.
	findingPrintsBefore = "prints-before"
)

// findingSource is the writer's first try at greeting.go. greeting returns hello, so TestGreeting and the appended CLI
// example pass, but init prints before main does, so the program prints before and then hello.
const findingSource = `package main

import "fmt"

// greeting returns the line the program prints.
func greeting() string {
	return "hello"
}

func init() {
	fmt.Println("before")
}
`

var (
	// findingCited is the line of a writer's brief that hands back the confirmed finding of its previous try.
	findingCited = regexp.MustCompile(`(?m)^From your previous try on this task: confirmed: (\S+) `)
	// findingReviewed is the range a review prompt names, used by the project specialist checks.
	findingReviewed = regexp.MustCompile(`The change under review is [^\n]*?([a-f0-9]{40})[.][.]([a-f0-9]{40})[;,]`)
	// findingVerifying is the range a finding's verifier prompt names.
	findingVerifying = regexp.MustCompile(`The change is ([a-f0-9]{40})[.][.]([a-f0-9]{40}); this worktree`)
)

// findingPlay scripts the case's turns: the writer's two tries, the CLI reviewer, the finding's verifier and the
// orchestrator of the failed try. seeded and fixed are the observer's runs of the writer's two commits.
type findingPlay struct {
	d             *delivery
	mu            sync.Mutex
	baseline      ordinaryWriterBrief
	seeded, fixed findingRun
}

func (f *findingPlay) play(ctx context.Context, t *turn) (string, error) {
	switch {
	case t.role == findingWriter:
		return f.write(ctx, t)
	case t.role == findingReviewer:
		return findingReviewCLI(t)
	case t.role == ordinaryVerifier && findingHeldTo(t, build.VerifierSchema):
		return f.verify(t)
	case t.role == ordinaryVerifier && ordinaryReviewPrompt(t.Prompt):
		p, err := parseOrdinaryReview(t.Prompt)
		if err != nil {
			return "", err
		}
		f.mu.Lock()
		baseline, fixed := f.baseline, f.fixed
		f.mu.Unlock()
		if !findingReceipts(p.brief.BeforeAfter, baseline, fixed.Commit) {
			return "", errors.New("finding: release review lacks the original baseline and corrected capture")
		}
	case findingHeldTo(t, build.OrchestratorSchema) && t.role == "planner":
		return findingOrchestrate(t)
	}
	return f.d.standard(ctx, t)
}

// findingHeldTo reports whether t's return is held to schema, a production schema, by the title both carry.
func findingHeldTo(t *turn, schema string) bool {
	want := findingTitle([]byte(schema))
	return t.Policy != nil && want != "" && findingTitle(t.Policy.Schema) == want
}

// findingTitle is a JSON schema's title, "" when it has none.
func findingTitle(schema []byte) string {
	var s struct {
		Title string `json:"title"`
	}
	if json.Unmarshal(schema, &s) != nil {
		return ""
	}
	return s.Title
}

// Both attempts must see the same failing baseline. Change only the first writer's implementation,
// leaving the ordinary test-first edit, commit and return intact.
func (f *findingPlay) write(ctx context.Context, t *turn) (string, error) {
	brief, err := readOrdinaryBrief(t.Prompt)
	if err != nil {
		return "", fmt.Errorf("finding: writer brief: %w", err)
	}
	f.mu.Lock()
	seeded, fixed, baseline := f.seeded, f.fixed, f.baseline
	f.mu.Unlock()
	var raw []byte
	name := findingSeeded
	switch {
	case seeded.Commit == "":
		raw, err = ordinaryWrite(ctx, t, func(input []byte, argv ...string) ([]byte, error) {
			if slices.Equal(argv, []string{"tee", "--", workflow.GreetingFile}) {
				input = []byte(findingSource)
			}
			return t.call(input, argv...)
		})
	case fixed.Commit != "":
		return "", errors.New("finding: a writer turn after the correction")
	case brief != baseline:
		return "", errors.New("finding: the retry lost the original failing baseline")
	default:
		name = findingCorrected
		raw, err = findingCorrect(t, seeded.Commit)
	}
	if err != nil {
		return "", err
	}
	run, err := f.observe(ctx, t, name, brief.base, raw)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	if name == findingSeeded {
		f.baseline, f.seeded = brief, run
	} else {
		f.fixed = run
	}
	f.mu.Unlock()
	t.Structured = raw
	return string(raw), observeParticipant(t, string(raw))
}

// The orchestrator returns the same task and worktree to the writer.
func findingCorrect(t *turn, seeded string) ([]byte, error) {
	cited := ""
	if m := findingCited.FindStringSubmatch(t.Prompt); m != nil {
		cited = m[1]
	}
	t.rec.Emit(journeys.Event{
		Source: "writer", Kind: journeys.Prompt, Name: findingRetry, Phase: "start",
		Role: t.role, Attempt: t.Attempt, Host: t.Host, Data: []byte(cited),
	})
	if cited != findingPrintsBefore {
		return nil, errors.New("finding: the retry's brief does not hand back the confirmed finding")
	}
	head, err := findingGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	if head != seeded {
		return nil, fmt.Errorf("finding: the retry starts at %s, want the rejected commit %s", head, seeded)
	}
	return findingRewrite(t)
}

// Replace the premature print and retain the CLI example appended on the first try.
func findingRewrite(t *turn) ([]byte, error) {
	dirty, err := findingGit(t, "status", "--porcelain")
	if err != nil {
		return nil, err
	}
	if dirty != "" {
		return nil, errors.New("finding: the retry's working tree is not clean")
	}
	if _, err = t.call([]byte(project.Fixed), "tee", "--", workflow.GreetingFile); err != nil {
		return nil, fmt.Errorf("finding: write %s: %w", workflow.GreetingFile, err)
	}
	if _, err = findingGit(t, "add", "--", workflow.GreetingFile); err != nil {
		return nil, err
	}
	if _, err = findingGit(t, "commit", "--quiet", "--message", "Print only the greeting"); err != nil {
		return nil, err
	}
	commit, err := findingGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"status": "done",
		"summary": fmt.Sprintf("Removed the init in %s that printed before the greeting (finding %s) and committed "+
			"it as %s.", workflow.GreetingFile, findingPrintsBefore, commit),
		"commit": commit,
	})
}

func findingGit(t *turn, args ...string) (string, error) {
	out, err := t.run(append([]string{"git"}, args...)...)
	if err != nil {
		return "", fmt.Errorf("finding: git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}

// The project specialist reads startup code at each revision. Once init no longer prints,
// check the complete diff, including the preserved test and executable example.
func findingReviewCLI(t *turn) (string, error) {
	base, commit, count, err := t.reviewRange()
	if err != nil || count != 1 || !findingHeldTo(t, gates.VerdictSchema) ||
		!strings.Contains(t.Prompt, "\n1. must: "+findingAssertion+"\n") {
		return "", errors.New("finding: missing CLI review range, assertion or verdict schema")
	}
	line, err := findingPrints(t, commit)
	if err != nil {
		return "", err
	}
	if line > 0 {
		t.Structured, err = findingRaise(t, base, commit, line)
	} else {
		t.Structured, _, err = workflow.ReviewWithPaths(t.call, base, commit, count)
	}
	if err != nil {
		return "", err
	}
	id, failed, err := findingRaised(t.Structured)
	if err != nil {
		return "", err
	}
	verdict := findingVerdict{Base: base, Commit: commit, Finding: id}
	data, err := json.Marshal(verdict)
	if err != nil {
		return "", err
	}
	outcome := "holds"
	if failed {
		outcome = "fails"
	}
	t.rec.Emit(journeys.Event{
		Source: "reviewer", Kind: journeys.Ruling, Name: findingReview, Phase: "end", Outcome: outcome,
		Role: t.role, Attempt: t.Attempt, Host: t.Host, Data: data,
	})
	return string(t.Structured), nil
}

// findingRaised reads a review's return: its first finding's id, and whether it failed an assertion or raised a
// finding.
func findingRaised(raw []byte) (string, bool, error) {
	var ret struct {
		Findings []struct {
			ID string `json:"id"`
		} `json:"findings"`
		Results []struct {
			Result string `json:"result"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &ret); err != nil {
		return "", false, fmt.Errorf("finding: the review's return: %w", err)
	}
	if len(ret.Results) != 1 {
		return "", false, errors.New("finding: expected one CLI assertion")
	}
	failed := len(ret.Findings) > 0 || ret.Results[0].Result != "holds"
	if len(ret.Findings) == 0 {
		return "", failed, nil
	}
	return ret.Findings[0].ID, failed, nil
}

// findingPrints returns the line of the first fmt.Print call in an init of greeting.go at commit, and 0 when there is
// none. A greeting.go that does not parse has no such init; the delivery's own reviewer judges it.
func findingPrints(t *turn, commit string) (int, error) {
	src, err := t.run("git", "show", commit+":"+workflow.GreetingFile)
	if err != nil {
		return 0, fmt.Errorf("finding: read %s at %s: %w", workflow.GreetingFile, commit, err)
	}
	fset := token.NewFileSet()
	file, parseErr := parser.ParseFile(fset, workflow.GreetingFile, src, parser.SkipObjectResolution)
	line := 0
	if parseErr == nil {
		line = findingInitPrint(fset, file)
	}
	return line, nil
}

// findingInitPrint returns the line of the first fmt.Print call in an init of file, and 0 when there is none.
func findingInitPrint(fset *token.FileSet, file *ast.File) int {
	line := 0
	for _, decl := range file.Decls {
		fn, isFunc := decl.(*ast.FuncDecl)
		if line != 0 || !isFunc || fn.Recv != nil || fn.Name.Name != "init" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, isCall := n.(*ast.CallExpr)
			if line != 0 || !isCall {
				return line == 0
			}
			if sel, isSel := call.Fun.(*ast.SelectorExpr); isSel {
				if pkg, isIdent := sel.X.(*ast.Ident); isIdent && pkg.Name == "fmt" &&
					strings.HasPrefix(sel.Sel.Name, "Print") {
					line = fset.Position(call.Pos()).Line
				}
			}
			return line == 0
		})
	}
	return line
}

// Cite the exact changed line in the startup path and the diff that introduced it.
func findingRaise(t *turn, base, commit string, line int) ([]byte, error) {
	diff, err := findingGit(t, "diff", "--no-color", base, commit, "--", workflow.GreetingFile)
	if err != nil {
		return nil, err
	}
	claim := fmt.Sprintf("%s:%d prints from init, which runs before main, so the program prints before and then "+
		"the greeting instead of exactly hello.", workflow.GreetingFile, line)
	return json.Marshal(map[string]any{
		"status": "done",
		"findings": []map[string]string{{
			"id":        findingPrintsBefore,
			"claim":     claim,
			"citation":  "1",
			"location":  fmt.Sprintf("%s:%d", workflow.GreetingFile, line),
			"evidence":  diff,
			"verify_by": fmt.Sprintf("At %s build the program and run it: it prints before, then hello.", commit),
		}},
		"observations":         []any{},
		"missing_evidence":     []string{},
		"test_runner_requests": []any{},
		"results":              []map[string]string{{"result": "fails", "evidence": claim}},
	})
}

// Independently check the finding against the exact task range before confirming it.
func (f *findingPlay) verify(t *turn) (string, error) {
	m := findingVerifying.FindStringSubmatch(t.Prompt)
	f.mu.Lock()
	seeded := f.seeded
	f.mu.Unlock()
	if len(m) < 2 || m[1] != seeded.Base || m[2] != seeded.Commit ||
		!strings.Contains(t.Prompt, "\nFinding "+findingPrintsBefore+": ") {
		return "", errors.New("finding: the verifier did not receive the seeded finding and range")
	}
	line, err := findingPrints(t, m[2])
	if err != nil {
		return "", err
	}
	result := map[string]string{
		"id": findingPrintsBefore, "result": "dropped",
		"evidence": fmt.Sprintf("%s at %s has no init that prints.", workflow.GreetingFile, m[2]),
	}
	if line > 0 {
		result["result"] = "confirmed"
		result["evidence"] = fmt.Sprintf("git show %s:%s: line %d prints from init, before main runs.",
			m[2], workflow.GreetingFile, line)
	}
	if t.Structured, err = json.Marshal(map[string]any{"status": "done", "results": []any{result}}); err != nil {
		return "", err
	}
	return string(t.Structured), nil
}

// findingOrchestrate decides the try the confirmed finding ended: the same writer tries again under the same spec.
func findingOrchestrate(t *turn) (string, error) {
	if !strings.Contains(t.Prompt, "confirmed: "+findingPrintsBefore+" ") {
		return "", errors.New("finding: the orchestrator's prompt does not carry the confirmed finding")
	}
	var err error
	t.Structured, err = json.Marshal(map[string]any{
		"status":   "done",
		"evidence": "The try ended on the confirmed review finding " + findingPrintsBefore + ".",
		"decision": "rerun",
		"version": map[string]any{
			"changed": []string{}, "deliverable": "", "files": []string{}, "remove": []string{},
			"test_changes": []string{}, "gate": "",
			"evidence": map[string]any{
				"capture": []string{}, "limit": 0, "artifacts": []string{}, "supplied": []string{},
				"conclusion": "", "judge": "", "kind": "", "tests": []string{},
			},
		},
		"writer":      findingWriter,
		"after_tasks": []int64{},
		"failure":     "",
		"needs_files": []string{},
		"question": map[string]any{
			"label": "", "text": "", "choices": []any{}, "recommended": "", "why": "", "confidence": "",
			"catastrophe": "",
		},
		"reason": "The finding lies in the task's own file, so its writer removes the output before the greeting.",
	})
	if err != nil {
		return "", err
	}
	return string(t.Structured), nil
}

const (
	findingReviewer  = "orrery-reviewer-cli_output"
	findingAssertion = "The program prints exactly hello and one newline, including any output before main."
)

// The task gate catches output the example cannot see because init runs before the example starts capturing stdout.
// The release verifier still judges the integrated candidate and both of the project's claims.
func findingDelivery() *delivery {
	d := newDelivery()
	d.files[".orrery/project.toml"] += `
[[reviewers]]
name = "cli_output"
stage = ["task"]
model = "sonnet"
tools = ["Read", "Bash"]
verify = true
prompt = "Inspect program startup and the complete output of the greeting CLI."
must = ["` + findingAssertion + `"]
`
	return d
}

var findingReceipt = regexp.MustCompile(`(?m)^(red|green) receipt ([0-9a-f]{32}) at ([0-9a-f]{40}): exit ([0-9]+),`)

// The single task reuses its failing baseline and replaces the first passing capture with one at the correction.
func findingReceipts(evidence string, brief ordinaryWriterBrief, fixed string) bool {
	runs := findingReceipt.FindAllStringSubmatch(evidence, -1)
	return len(runs) == 2 && runs[0][1] == "red" && runs[0][2] == brief.receipt &&
		runs[0][3] == brief.base && runs[0][4] == "1" && runs[1][1] == "green" &&
		runs[1][2] != brief.receipt && runs[1][3] == fixed && runs[1][4] == "0"
}
