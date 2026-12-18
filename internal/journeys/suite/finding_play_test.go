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
	"strings"
	"sync"

	"github.com/joshsymonds/orrery/internal/build"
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
	// findingReviewed is the range a review prompt names, as reviewGreeting reads it.
	findingReviewed = regexp.MustCompile(`The change under review is [^\n]*?([a-f0-9]{40})[.][.]([a-f0-9]{40})[;,]`)
	// findingVerifying is the range a finding's verifier prompt names.
	findingVerifying = regexp.MustCompile(`The change is ([a-f0-9]{40})[.][.]([a-f0-9]{40}); this worktree`)
)

// findingPlay scripts the case's turns: the writer's two tries, every reviewer, the finding's verifier and the
// orchestrator of the failed try. seeded and fixed are the observer's runs of the writer's two commits.
type findingPlay struct {
	d             *delivery
	mu            sync.Mutex
	seeded, fixed findingRun
}

func (f *findingPlay) play(ctx context.Context, t *turn) (string, error) {
	switch {
	case t.role == findingWriter:
		return f.write(ctx, t)
	case strings.HasPrefix(t.role, "orrery-reviewer-"):
		return f.review(ctx, t)
	case findingHeldTo(t, build.VerifierSchema) && strings.Contains(t.Prompt, "\nFinding "+findingPrintsBefore+": "):
		return findingVerify(t)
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

// write is the writer's turn. The first try commits findingSource. The second must be the engine's handback of the
// confirmed finding, which it reports, and corrects greeting.go from wherever the engine left the worktree.
func (f *findingPlay) write(ctx context.Context, t *turn) (string, error) {
	f.mu.Lock()
	seeded, fixed := f.seeded, f.fixed
	f.mu.Unlock()
	switch {
	case seeded.Commit == "":
		base, err := findingGit(t, "rev-parse", "HEAD")
		if err != nil {
			return "", err
		}
		raw, err := workflow.Write(t.call, findingSource)
		if err != nil {
			return "", err
		}
		run, err := f.observe(ctx, t, findingSeeded, base, raw)
		if err != nil {
			return "", err
		}
		f.mu.Lock()
		f.seeded = run
		f.mu.Unlock()
		t.Structured = raw
		return string(raw), nil
	case fixed.Commit != "":
		return "", errors.New("finding: a writer turn after the correction")
	}
	cited := ""
	if m := findingCited.FindStringSubmatch(t.Prompt); m != nil {
		cited = m[1]
	}
	t.rec.Emit(journeys.Event{
		Source: "writer", Kind: journeys.Prompt, Name: findingRetry, Phase: "start",
		Role: t.role, Attempt: t.Attempt, Host: t.Host, Data: []byte(cited),
	})
	if cited != findingPrintsBefore {
		return "", errors.New("finding: the retry's brief does not hand back the confirmed finding")
	}
	head, err := findingGit(t, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	var raw []byte
	switch head {
	case seeded.Commit:
		raw, err = findingRewrite(t)
	case seeded.Base:
		raw, err = workflow.Write(t.call, project.Fixed)
	default:
		err = fmt.Errorf("finding: the retry starts at %s, neither the seeded commit nor its base", head)
	}
	if err != nil {
		return "", err
	}
	run, err := f.observe(ctx, t, findingCorrected, seeded.Base, raw)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	f.fixed = run
	f.mu.Unlock()
	t.Structured = raw
	return string(raw), nil
}

// findingRewrite replaces greeting.go at the seeded commit with project.Fixed, commits it and returns the writer's
// return, as workflow.Write does for a try that starts at the base.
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

// review is every reviewer's turn. It reads greeting.go at the reviewed commit and raises findingPrintsBefore when an
// init prints; otherwise the successful delivery's reviewer judges the diff. Either way it reports the review it
// returned.
func (f *findingPlay) review(ctx context.Context, t *turn) (string, error) {
	m := findingReviewed.FindStringSubmatch(t.Prompt)
	_, list, listed := strings.Cut(t.Prompt, "\nAssertions:\n")
	block, _, _ := strings.Cut(list, "\n\n")
	if m == nil || !listed || block == "" {
		return "", errors.New("finding: missing review range or assertions")
	}
	verdict := findingVerdict{Base: m[1], Commit: m[2]}
	line, err := findingPrints(t, verdict.Commit)
	if err != nil {
		return "", err
	}
	failed := line > 0
	if failed {
		t.Structured, err = findingRaise(t, verdict.Base, verdict.Commit, line, strings.Count(block, "\n")+1)
		verdict.Finding = findingPrintsBefore
	} else if _, err = f.d.standard(ctx, t); err == nil {
		verdict.Finding, failed, err = findingRaised(t.Structured)
	}
	if err != nil {
		return "", err
	}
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
	failed := len(ret.Findings) > 0
	for _, r := range ret.Results {
		failed = failed || r.Result == "fails"
	}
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

// findingRaise returns the review that fails the first of assertions with findingPrintsBefore, citing the diff of
// greeting.go from base to commit, and holds the others.
func findingRaise(t *turn, base, commit string, line, assertions int) ([]byte, error) {
	diff, err := findingGit(t, "diff", "--no-color", base, commit, "--", workflow.GreetingFile)
	if err != nil {
		return nil, err
	}
	claim := fmt.Sprintf("%s:%d prints from init, which runs before main, so the program prints before and then "+
		"the greeting instead of exactly hello.", workflow.GreetingFile, line)
	held := fmt.Sprintf("%s..%s changes only %s and %s; the init is the only departure.", base, commit,
		workflow.GreetingFile, workflow.TestFile)
	results := make([]map[string]string, assertions)
	for i := range results {
		results[i] = map[string]string{"result": "holds", "evidence": held}
	}
	results[0] = map[string]string{"result": "fails", "evidence": claim}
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
		"results":              results,
	})
}

// findingVerify is the finding's verifier. It reads greeting.go at the revision its prompt names on its own and
// confirms the finding when an init prints there.
func findingVerify(t *turn) (string, error) {
	m := findingVerifying.FindStringSubmatch(t.Prompt)
	if m == nil {
		return "", errors.New("finding: the verifier's prompt names no range")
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
