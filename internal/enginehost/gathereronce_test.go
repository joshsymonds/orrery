package enginehost

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The shape of the commit the once-per-commit tests share: the briefs at it and the captures at it.
const (
	onceBriefs   = 20
	onceCaptures = 30
)

// onceCaptureAt stores capture id of the gatherer epic in repo at commit, created at the second created, running
// argv `echo <id>` on the local runner.
func onceCaptureAt(t *testing.T, st *store.Store, repo, commit, id string, created int64) {
	t.Helper()
	if err := st.AddCapture(t.Context(), store.Capture{
		ID: id, Epic: gathererTestEpic, Repository: repo, Step: "step", Role: captureRoleStep,
		Runner: localRunnerName, Commit: commit, Argv: []string{"/bin/sh", "-c", "echo " + id},
		Limit: 60, Created: time.Unix(created, 0),
	}); err != nil {
		t.Fatalf("AddCapture %s: %v", id, err)
	}
}

// onceStartedPrompt wakes the gatherer epic in st and returns the prompt of the gatherer step it starts, once that step
// is watched, with the Gatherers that started it.
func onceStartedPrompt(t *testing.T, st *store.Store, deliveries *captureTestDeliveries) (string, *Gatherers) {
	t.Helper()
	steps := &gathererTestSteps{}
	g := gathererTestRunner(t, st, steps, deliveries, gathererTestRoles)
	g.Wake(t.Context(), gathererTestEpic)
	waittest.UntilIdle(t, g.idle, "the gatherer's step starts", func() bool { return len(steps.startedSteps()) == 1 })
	waittest.UntilIdle(t, g.idle, "the gatherer watches its step", func() bool { return steps.subscriptions() == 1 })
	return steps.startedSteps()[0].Prompt, g
}

// TestGathererOncePerCommitListsEachCaptureOnce starts a gatherer for 20 briefs at one commit, where 30 captures were
// started. The prompt has one line for the commit, one heading for its captures, each capture's line once, and each
// brief after the commit's captures and before the earlier judged runs.
func TestGathererOncePerCommitListsEachCaptureOnce(t *testing.T) {
	t.Parallel()
	repo, base := captureTestRepo(t)
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, repo, base)
	for n := 1; n <= onceBriefs; n++ {
		gathererTestAddBrief(t, st, fmt.Sprintf("brief-%02d", n), base, []string{"/bin/sh", "-c", "cat marker"})
	}
	for n := 1; n <= onceCaptures; n++ {
		onceCaptureAt(t, st, repo, base, fmt.Sprintf("capture-%02d", n), 1700000000+int64(n))
	}
	prompt, _ := onceStartedPrompt(t, st, &captureTestDeliveries{})

	for _, once := range []string{"Commit " + base + ":\n", "  captures at " + base + ", oldest first:\n"} {
		if n := strings.Count(prompt, once); n != 1 {
			t.Errorf("prompt holds %q %d times, want once:\n%s", once, n, prompt)
		}
	}
	for n := 1; n <= onceCaptures; n++ {
		line := fmt.Sprintf("    capture-%02d: epic %s, argv [\"/bin/sh\",\"-c\",\"echo capture-%02d\"]",
			n, gathererTestEpic, n)
		if count := strings.Count(prompt, line); count != 1 {
			t.Errorf("prompt lists capture-%02d %d times, want once", n, count)
		}
	}
	lastCapture := strings.Index(prompt, fmt.Sprintf("    capture-%02d: ", onceCaptures))
	judged := strings.Index(prompt, "Earlier judged runs of each item, oldest first:\n")
	if lastCapture < 0 || judged < 0 {
		t.Fatalf("prompt lacks the captures or the earlier judged runs:\n%s", prompt)
	}
	for n := 1; n <= onceBriefs; n++ {
		head := fmt.Sprintf("  Brief brief-%02d:\n    item: R1\n    phase: red\n    commit: %s\n", n, base)
		at := strings.Index(prompt, head)
		if at < lastCapture || at > judged || strings.Count(prompt, head) != 1 {
			t.Errorf("brief-%02d is not once under commit %s, after its captures and before the judged runs",
				n, base)
		}
	}
}

// TestGathererOncePerCommitListsAnItemsJudgedRunsOnce starts a gatherer for two briefs of R1 at two commits, over an
// epic that holds judged runs of R1. The prompt lists the judged runs of R1 once, each run's line once.
func TestGathererOncePerCommitListsAnItemsJudgedRunsOnce(t *testing.T) {
	t.Parallel()
	repo, base := captureTestRepo(t)
	other := stepGitTestCommit(t, repo, map[string]string{"marker": "other\n"})
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, repo, base)
	gathererTestHistory(t, st, repo, base)
	gathererTestAddBrief(t, st, "brief-1", base, []string{"/bin/sh", "-c", "cat marker"})
	gathererTestAddBrief(t, st, "brief-2", other, []string{"/bin/sh", "-c", "cat marker"})
	prompt, _ := onceStartedPrompt(t, st, &captureTestDeliveries{})

	if n := strings.Count(prompt, gathererTestHistoryLines(base)); n != 1 {
		t.Errorf("prompt lists the judged runs of R1 %d times, want once:\n%s", n, prompt)
	}
	for _, run := range []string{"judged-1", "judged-2", "judged-3", "judged-4", "judged-5"} {
		if n := strings.Count(prompt, "    "+run+" at "); n != 1 {
			t.Errorf("prompt lists %s %d times, want once", run, n)
		}
	}
	for _, commit := range []string{base, other} {
		if n := strings.Count(prompt, "Commit "+commit+":\n"); n != 1 {
			t.Errorf("prompt holds commit %s %d times, want once", commit, n)
		}
	}
}

// TestGathererOncePerCommitDeliversTheCommandForAShownCommit starts a gatherer for a brief at the base, where a capture
// was started, then files a brief at the base and two at another commit, where another capture was started. The brief
// at the base is delivered with the command that lists the captures there, not their list. Of the two at the other
// commit, the one delivered first carries the list of the captures there and the other the command.
func TestGathererOncePerCommitDeliversTheCommandForAShownCommit(t *testing.T) {
	t.Parallel()
	repo, base := captureTestRepo(t)
	other := stepGitTestCommit(t, repo, map[string]string{"marker": "other\n"})
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, repo, base)
	gathererTestAddBrief(t, st, "brief-1", base, []string{"/bin/sh", "-c", "cat marker"})
	onceCaptureAt(t, st, repo, base, "capture-base", 1700000001)
	onceCaptureAt(t, st, repo, other, "capture-other", 1700000002)
	deliveries := &captureTestDeliveries{}
	prompt, g := onceStartedPrompt(t, st, deliveries)
	if !strings.Contains(prompt, "    capture-base: ") {
		t.Fatalf("prompt lacks the capture at the base:\n%s", prompt)
	}

	for _, brief := range []struct{ id, commit string }{
		{"brief-2", base}, {"brief-3", other}, {"brief-4", other},
	} {
		gathererTestAddBrief(t, st, brief.id, brief.commit, []string{"/bin/sh", "-c", "cat marker"})
	}
	g.Wake(t.Context(), gathererTestEpic)
	waittest.UntilIdle(t, g.idle, "the briefs reach the gatherer", func() bool {
		return len(deliveries.requests()) == 3
	})
	g.Close()

	reqs := deliveries.requests()
	texts := make(map[string]string, len(reqs))
	order := make([]string, 0, len(reqs))
	for _, req := range reqs {
		texts[req.PromptID] = req.Text
		order = append(order, req.PromptID)
	}
	command := func(commit string) string {
		return "  captures at " + commit + ": listed earlier in this conversation; `orrery evidence captures " +
			"--commit " + commit + "` lists them as they are now\n"
	}
	listed := func(commit, capture string) string {
		return "  captures at " + commit + ", oldest first:\n    " + capture + ": "
	}
	base2 := texts["brief:brief-2"]
	if !strings.Contains(base2, command(base)) || strings.Contains(base2, "capture-base") {
		t.Errorf("brief-2 at the shown base carries %q, want the command and not the list:\n%s",
			command(base), base2)
	}
	first, second := "brief:brief-3", "brief:brief-4"
	if slices.Index(order, second) < slices.Index(order, first) {
		first, second = second, first
	}
	if text := texts[first]; !strings.Contains(text, listed(other, "capture-other")) {
		t.Errorf("%s, the first delivered at %s, lacks the captures there:\n%s", first, other, text)
	}
	if text := texts[second]; !strings.Contains(text, command(other)) || strings.Contains(text, "capture-other") {
		t.Errorf("%s, delivered after %s at %s, carries the list, want the command:\n%s", second, first, other, text)
	}
}
