package build

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// T21's base and T34's corrected candidate were siblings. The candidate
// contained the fixture change even though its batch had not passed.
func TestSiblingRefreshDecision(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	epic := f.epic()
	task := f.task()
	task.Seq = 21
	task.Build.Base = commitOff(t, f.repo, f.base, "fixture", "broken")
	fix := commitOff(t, f.repo, f.base, "fixture", "correct")
	epic.StoredBase = f.base
	epic.Candidate = commitOff(t, f.repo, fix, "later", "later")
	outside := commitOff(t, f.repo, f.base, "other", "unrelated")
	peer := func(seq int64, sha string) Peer {
		return Peer{
			Task:     store.ChangeTask{Seq: seq, Status: taskDone, Title: "fixture"},
			State:    Integrated,
			Composed: sha,
		}
	}
	prompt, err := f.runner.orchestratorPrompt(t.Context(), hostexec.NewLocal(), epic, View{Task: task},
		[]Peer{peer(34, fix), peer(35, outside), peer(36, f.base)})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{epic.Candidate, task.Build.Base, "T34", fix, "after_tasks", "already composed", "change_get"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(prompt, outside) || strings.Contains(prompt, "T36 fixture") ||
		strings.Contains(prompt, "Name only tasks that Tasks lists as open or accepted") {
		t.Fatal("stale sibling or contradictory instructions")
	}
}

func TestSiblingRefreshWriter(t *testing.T) {
	t.Parallel()
	prompt := fixtureBrief()
	for _, want := range []string{`"part":"tasks"`, "needs_context", "before returning done", "sibling"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("writer missing %q", want)
		}
	}
}

func TestSiblingRefreshFailedBatchMove(t *testing.T) {
	t.Parallel()
	f := newWaitFixture(t)
	identify(t, f.repo)
	fix := commitOff(t, f.repo, f.base, waitFile, "package sibling\n")
	f.composeSibling(2, fix, store.BatchEnd{Outcome: "failed", Over: f.epic().StoredBase, Candidate: fix})
	if epic := f.epic(); epic.StoredBase == fix || epic.Candidate != fix {
		t.Fatal("expected unverified candidate")
	}
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{"decision": "rerun", "after_tasks": []int64{2}}))
	f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	if check := f.lastCheck(); check.Revision != fix || f.task().Build.Stage != StageRed {
		t.Fatalf("expected a fresh baseline before resuming: %+v", check)
	}
	f.finishCheck(f.lastCheck().ID, store.NodeCheckEnd{Exit: 1})
	f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	if build := f.task().Build; build.Base != fix || build.Stage != StageImplement || f.lastStart().Revision != fix {
		t.Fatalf("writer did not resume on candidate %s: %+v", fix, build)
	}
}
