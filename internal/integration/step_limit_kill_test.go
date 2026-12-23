package integration_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// The test in this file SIGKILLs orreryd after a writing step's turn is limited. The LIMIT prompt makes the fake claude
// end its turn at a seven_day usage limit, which frees its process and holds the step open. The test restarts orreryd on
// the same store and state directory, checks that the step still reads open and limited with the limit's kind and reset,
// and that no fake claude was respawned. It then resumes the step, whose fake claude holds its turn until the release
// exists, and checks that the step ends done.

// limitKillPrompt is the prompt that makes the fake claude end its turn at a usage limit.
const limitKillPrompt = "LIMIT"

// limitKillResets is the reset, in unix seconds, of the seven_day limit the LIMIT turn reports.
const limitKillResets = 1900000000

// limitKillDueAt is the --due-at both orreryds run with, an hour before limitKillResets, so their due passes never find
// the limit reset and resume the step: the test resumes it itself.
const limitKillDueAt = limitKillResets - 3600

// TestStepLimitSigkillKeepsLimitedStepAndResumesDone proves that a writing step whose turn ends at a usage limit stays
// limited across a SIGKILL and restart of orreryd, with its limit's kind and reset, and that a resume after the restart
// ends the step done.
func TestStepLimitSigkillKeepsLimitedStepAndResumesDone(t *testing.T) {
	t.Parallel()
	r := newStepReadoptRig(t)
	dueAt := strconv.Itoa(limitKillDueAt)
	r.f.nodeClock = newClockDriver(t)
	daemon := r.f.startOrreryd(t, true, "--holder-scope", r.scope, "--due-at", dueAt)
	r.f.waitHostReport(t, time.Time{})
	id := r.startStep(t, limitKillPrompt)
	t.Cleanup(func() { clearHolder(t, filepath.Join(r.stateDir, "holders", id)) })
	waitUntil(t, func() bool { return r.step(t, id).GetLimited() })
	// The limit frees the fake claude before the kill. Checking after the restart would not show that: a kill closes the
	// fake's stdin, and the fake exits at once.
	waitGone(t, fakeClaudePID(t, r.worktree))

	killOrreryd(t, daemon)
	prior := r.f.priorHostReport(t)
	restarted := r.f.startOrreryd(t, true, "--holder-scope", r.scope, "--due-at", dueAt)
	step := r.step(t, id)
	if end := step.GetEnd(); end != "" {
		t.Fatalf("step %s ended %q after the restart, want it open", id, end)
	}
	if !step.GetLimited() {
		t.Fatalf("step %s is not limited after the restart, want it limited", id)
	}
	if kind := step.GetLimitKind(); kind != "seven_day" {
		t.Fatalf("limit kind of step %s = %q after the restart, want seven_day", id, kind)
	}
	if resets := step.GetLimitResets(); resets != limitKillResets {
		t.Fatalf("limit reset of step %s = %d after the restart, want %d", id, resets, limitKillResets)
	}
	if starts := limitKillStarts(t, r.worktree); len(starts) != 1 {
		t.Fatalf("fake claude starts after the restart = %q, want only the start before the kill", starts)
	}

	// The turn is released before the resume, so the resumed turn returns at once.
	stepReadoptWrite(t, filepath.Join(r.worktree, "fakeclaude.next"), stepReadoptPrompt)
	stepReadoptTouch(t, r.turnRelease)
	r.f.waitHostReport(t, prior)
	if _, err := r.steps().ResumeStep(t.Context(), connect.NewRequest(&v1.ResumeStepRequest{Id: id})); err != nil {
		t.Fatalf("resume step %s: %v\n%s", id, err, r.resumeEvidence(id))
	}
	r.requireDone(t, r.awaitEnd(t, restarted, id))
	starts := limitKillStarts(t, r.worktree)
	if len(starts) != 2 || !strings.Contains(starts[1], "--resume session_1") {
		t.Fatalf("fake claude starts = %q, want two, the second with --resume session_1", starts)
	}
	wantExit(t, restarted.stop(t), 0)
}

// limitKillStarts returns the argument line of each start of the fake claude in dir, one line per start.
func limitKillStarts(t *testing.T, dir string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "fakeclaude.args"))
	if err != nil {
		t.Fatalf("read fake claude args: %v", err)
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

// resumeEvidence returns what a resume that failed left behind, for its failure message: every start of the fake claude
// with its argv, the --resume it was given among them, the lines it read, and the exit record of the step's holder,
// which holds the child's exit and its stderr tail. A file that is missing is named so.
func (r *stepReadoptRig) resumeEvidence(id string) string {
	var b strings.Builder
	for _, path := range []string{
		filepath.Join(r.worktree, "fakeclaude.args"),
		filepath.Join(r.worktree, "fakeclaude.stdin"),
		filepath.Join(r.stateDir, "holders", id, holder.ExitName),
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(&b, "%s: %v\n", path, err)
			continue
		}
		fmt.Fprintf(&b, "%s:\n%s\n", path, raw)
	}
	return b.String()
}
