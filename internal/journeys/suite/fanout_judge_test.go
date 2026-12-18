package suite

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

var (
	fanoutOpening       = regexp.MustCompile(`(?m)^<{7}( |$)`)
	fanoutClosing       = regexp.MustCompile(`(?m)^>{7}( |$)`)
	fanoutMergeWorktree = regexp.MustCompile(`(?m)^Worktree: (/\S+)$`)
	fanoutMergeMessage  = regexp.MustCompile(`(?m)^Commit message: (Merge (T\d+) [0-9a-f]{40})$`)
	fanoutDesignRange   = regexp.MustCompile(`(?m)^The change is [0-9a-f]{40}\.\.([0-9a-f]{40}); `)
	fanoutChoiceCommit  = regexp.MustCompile(
		"Commit: ([a-f0-9]{40}), [^\n]+\nIts change runs from: ([a-f0-9]{40})")
	fanoutJudgedCommand = regexp.MustCompile(`(?m)^Command: (\[.*\])$`)
	fanoutStdoutLog     = regexp.MustCompile(
		`(?m)^Stdout log: (/work/home/\.local/state/orrery/evidence/blobs/[a-f0-9]+\.log)$`)
	fanoutReviewRange = regexp.MustCompile(
		`The change under review is [^\n]*?([a-f0-9]{40})[.][.]([a-f0-9]{40})[;,]`)
)

// fanoutMarked reports whether text holds a conflict's opening and closing marker lines.
func fanoutMarked(text string) bool {
	return fanoutOpening.MatchString(text) && fanoutClosing.MatchString(text)
}

// fanoutIntegrate is the task integrator's round in the worktree its prompt names: it records what the merge left in
// fanoutPath before touching it, keeps both audiences, commits the merge under the message the prompt gives and
// records what the commit holds.
func fanoutIntegrate(t *turn) ([]byte, error) {
	m := fanoutMergeMessage.FindStringSubmatch(t.Prompt)
	dir := fanoutMergeWorktree.FindStringSubmatch(t.Prompt)
	if m == nil || dir == nil || !slices.Contains(fanoutDependents(), m[2]) {
		return nil, errors.New("missing fan-out merge")
	}
	git := func(args ...string) (string, error) {
		return fanoutGit(t, append([]string{"-C", dir[1]}, args...)...)
	}
	file := filepath.Join(dir[1], fanoutPath)
	unmerged, err := git("ls-files", "-u", "--", fanoutPath)
	if err != nil {
		return nil, err
	}
	raw, err := t.run("cat", "--", file)
	if err != nil {
		return nil, err
	}
	content := string(raw)
	seen := fanoutFact{Task: m[2], Path: fanoutPath, Markers: fanoutMarked(content), Sides: fanoutSides(content)}
	seen.Stages = len(strings.FieldsFunc(unmerged, func(r rune) bool { return r == '\n' }))
	seen.Prior = content == fanoutPrior()
	if emitErr := t.fanoutEmit(journeys.Command, fanoutConflict, "end", seen); emitErr != nil {
		return nil, emitErr
	}
	both := fanoutTable(fanoutAudiences()[0].entry(), fanoutAudiences()[1].entry())
	if _, err = t.call([]byte(both), "tee", "--", file); err != nil {
		return nil, err
	}
	for _, args := range [][]string{{"add", "--", fanoutPath}, {"commit", "--quiet", "--message", m[1]}} {
		if _, err = git(args...); err != nil {
			return nil, err
		}
	}
	commit, err := git("rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	merged, err := git("show", "HEAD:"+fanoutPath)
	if err != nil {
		return nil, err
	}
	resolved := fanoutFact{Task: m[2], Commit: commit, Sides: fanoutSides(merged + "\n")}
	if emitErr := t.fanoutEmit(journeys.Command, fanoutResolved, "end", resolved); emitErr != nil {
		return nil, emitErr
	}
	return json.Marshal(map[string]any{
		"status": "done", "verdict": "merged", "commit": commit, "other_changes": []any{},
		"explanation": fanoutPath + ": both sides add an audience at the same line; the merge keeps both entries.",
	})
}

// fanoutDesign is the design judge of fanoutInterface: it reads the table and the greeting the task's revision holds.
func fanoutDesign(t *turn) ([]byte, error) {
	rev := fanoutDesignRange.FindStringSubmatch(t.Prompt)
	if rev == nil {
		return nil, errors.New("missing design range")
	}
	table, err := fanoutGit(t, "show", rev[1]+":"+fanoutPath)
	if err != nil {
		return nil, err
	}
	greeting, err := fanoutGit(t, "show", rev[1]+":"+workflow.GreetingFile)
	if err != nil {
		return nil, err
	}
	verdict, reasons := "pass", []string{
		fanoutPath + " declares the empty audiences table both audience tasks build against.",
		"greeting() returns hello, as R1 asks.",
	}
	if table != strings.TrimSpace(fanoutTable()) || greeting != strings.TrimSpace(project.Fixed) {
		verdict = "fail"
		reasons = []string{rev[1] + " does not hold the empty audiences table and a greeting of hello."}
	}
	return json.Marshal(map[string]any{"status": "done", "verdict": verdict, "reasons": reasons})
}

// fanoutChoice chooses the verification of a batch or a task integrator round from what its commit changes: the
// check gate runs unless it already passed at this commit, R1 is captured and reproduced where a task claims it, and
// a round reproduces nothing.
func fanoutChoice(t *turn) ([]byte, error) {
	m := fanoutChoiceCommit.FindStringSubmatch(t.Prompt)
	if len(m) != 3 || !strings.Contains(t.Prompt, "- check: command [\"scripts/check\"]\n  limit: 437s") {
		return nil, errors.New("missing integration gate")
	}
	names, err := fanoutGit(t, "diff", "--name-only", "--no-renames", m[2], m[1], "--")
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Fields(names) {
		if !slices.Contains(fanoutFiles(), name) {
			return nil, fmt.Errorf("the commit changes %s, which no fan-out task owns", name)
		}
	}
	_, tasks, _ := strings.Cut(t.Prompt, "\n## Tasks\n")
	tasks, _, _ = strings.Cut(tasks, "\n## ")
	claims := strings.Contains(tasks, "\n  claims: "+workflow.Requirement+"\n")
	passed := strings.Contains(t.Prompt, "\n- check: its check passed at "+m[1]+" ")
	gate := map[string]any{"gate": workflow.Gate, "run": !passed}
	gate["reason"] = "Every Go test in the module must run on the composed tree."
	if passed {
		gate["reason"] = "Its check passed at this exact commit under the round that made it, and it reads nothing " +
			"outside the tree."
	}
	why := "No task here changes greeting.go or its test, so R1 keeps its green at the stored base."
	if claims {
		why = "A task here claims R1 and changes greeting() and its test."
	}
	reproductions := []any{}
	if !strings.Contains(t.Prompt, "(the task this round merges)") &&
		strings.Contains(t.Prompt, "\n"+workflow.Requirement+": green at stored base=") {
		reproductions = append(reproductions,
			map[string]any{"requirement": workflow.Requirement, "run": claims, "reason": why})
	}
	captured := map[string]any{"requirement": workflow.Requirement, "capture": claims, "reason": why}
	return json.Marshal(map[string]any{
		"status":        "done",
		"gates":         []any{gate},
		"requirements":  []any{captured},
		"reproductions": reproductions,
	})
}

// fanoutEvidence judges a run of an audience's evidence item from its stdout log. TestGreeting's runs are judged as
// the successful delivery judges them.
func fanoutEvidence(t *turn) (string, error) {
	m := fanoutJudgedCommand.FindStringSubmatch(t.Prompt)
	var argv []string
	if len(m) != 2 || json.Unmarshal([]byte(m[1]), &argv) != nil {
		return "", errors.New("no evidence command")
	}
	i := slices.IndexFunc(fanoutAudiences(), func(a fanoutAudience) bool {
		return slices.Equal(argv, fanoutArgv(a.test))
	})
	if i < 0 {
		return t.evidenceVerdict()
	}
	a := fanoutAudiences()[i]
	logPath := fanoutStdoutLog.FindStringSubmatch(t.Prompt)
	if logPath == nil {
		return "", errors.New("no evidence log")
	}
	raw, err := t.run("cat", logPath[1])
	if err != nil {
		return "", err
	}
	out := string(raw)
	// A run at a base without the table fails to build, and go test reports FAIL without running the test.
	exited := strings.Contains(t.Prompt, "\nExit: 0\n")
	passed := strings.Contains(out, "--- PASS: "+a.test) && exited
	// At baseline the forthcoming test is absent. An empty green package
	// fails the assertion that the named test ran and passed.
	absent := exited && strings.Contains(out, "[no tests to run]")
	failed := absent || strings.Contains(out, "--- FAIL: "+a.test) || !exited && strings.Contains(out, "FAIL")
	if failed == passed {
		return "", errors.New("no unambiguous test result")
	}
	findings, result := []map[string]string{}, "holds"
	if failed {
		result = "fails"
		claim := fmt.Sprintf("The captured command did not pass %s.", a.test)
		if absent {
			claim = a.test + " did not run at this revision."
		}
		findings = append(findings, map[string]string{
			"id": a.key, "claim": claim,
			"citation": "1", "location": fanoutPath + ":4", "evidence": out, "verify_by": "Run " + a.test + ".",
		})
	}
	t.Structured, err = json.Marshal(map[string]any{
		"status": "done", "findings": findings, "results": []map[string]string{{"result": result, "evidence": out}},
		"observations": []any{}, "missing_evidence": []any{},
		"test_runner_requests": []any{},
	})
	return string(t.Structured), err
}

// fanoutReview is a reviewer's turn on the actual diff: every assertion holds when each changed file is what its
// task asks (fanoutReviewed). Otherwise the first assertion fails with one finding.
func fanoutReview(t *turn) ([]byte, error) {
	m := fanoutReviewRange.FindStringSubmatch(t.Prompt)
	_, list, ok := strings.Cut(t.Prompt, "\nAssertions:\n")
	block, _, _ := strings.Cut(list, "\n\n")
	if !ok || block == "" || len(m) != 3 {
		return nil, errors.New("missing review range or assertions")
	}
	names, err := fanoutGit(t, "diff", "--name-only", "--no-renames", m[1], m[2], "--")
	if err != nil {
		return nil, err
	}
	changed := strings.Fields(names)
	var problem string
	for _, name := range changed {
		if problem, err = fanoutReviewed(t, m[2], name); err != nil {
			return nil, err
		}
		if problem != "" {
			break
		}
	}
	seen := fmt.Sprintf("%s..%s changes %v.", m[1], m[2], changed)
	results := make([]map[string]string, strings.Count(block, "\n")+1)
	for i := range results {
		results[i] = map[string]string{"result": "holds", "evidence": seen}
	}
	findings := []map[string]string{}
	if problem != "" {
		results[0] = map[string]string{"result": "fails", "evidence": problem}
		findings = append(findings, map[string]string{
			"id": "fanout-change", "claim": problem, "citation": "1", "location": fanoutPath + ":1",
			"evidence": problem, "verify_by": "Read git diff " + m[1] + " " + m[2] + ".",
		})
	}
	return json.Marshal(map[string]any{
		"status": "done", "findings": findings, "observations": []any{}, "missing_evidence": []string{},
		"test_runner_requests": []any{}, "results": results,
	})
}

// fanoutReviewed returns what is wrong with name as rev holds it, or "" when it is what its task asks: a fan-out
// file, an audience table without conflict markers, the greeting returning hello, and TestGreeting kept with the CLI
// example appended.
func fanoutReviewed(t *turn, rev, name string) (string, error) {
	if !slices.Contains(fanoutFiles(), name) {
		return name + " is changed, and no fan-out task owns it.", nil
	}
	text, err := fanoutGit(t, "show", rev+":"+name)
	if err != nil {
		return "", err
	}
	initial := strings.TrimSpace(project.Files()[workflow.TestFile])
	tested := initial + "\n" + strings.TrimSuffix(fanoutExample, "\n")
	if name == fanoutPath && fanoutMarked(text) ||
		name == workflow.GreetingFile && text != strings.TrimSpace(project.Fixed) ||
		name == workflow.TestFile && text != tested {
		return name + " at " + rev + " is not what its task asks.", nil
	}
	return "", nil
}
