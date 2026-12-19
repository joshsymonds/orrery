package suite

import (
	"encoding/json"
	"errors"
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
