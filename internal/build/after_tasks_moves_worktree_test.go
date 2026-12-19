package build

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestAfterTasksMovesWorktreeAcceptsIntegratedEntries: a rerun whose after_tasks names a task a batch has integrated
// passes the return check, since its wait is already over. The entries the check refuses stay refused beside it.
func TestAfterTasksMovesWorktreeAcceptsIntegratedEntries(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{Seq: 3, Files: []string{"a.go"}, Status: taskOpen}
	peers := []Peer{
		{Task: task, State: Pending},
		openPeer(4, "x.go"),
		{Task: store.ChangeTask{Seq: 7, Status: taskDone}, State: Integrated, Composed: "c7"},
	}
	check := OrchestratorCheck(task, peers, recoveryRoles())
	cases := []struct {
		name  string
		after []int64
		want  []string
	}{
		{"an integrated task alone is accepted", []int64{7}, nil},
		{"an integrated task beside an open one is accepted", []int64{4, 7}, nil},
		{
			"an integrated task named twice is refused as named twice",
			[]int64{7, 7},
			[]string{"after_tasks[1]: T7 is named twice"},
		},
		{
			"an integrated task beside a task of another epic is accepted, and the other is refused",
			[]int64{7, 42},
			[]string{"after_tasks[1]: T42 is not a task of this epic"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ret := orchReturn(t, map[string]any{"decision": "rerun", "after_tasks": tc.after})
			if got := check(t.Context(), json.RawMessage(ret)); !slices.Equal(got, tc.want) {
				t.Errorf("check = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestAfterTasksMovesWorktreeResumesOntoStoredBase: a rerun whose after_tasks names a task already integrated is carried
// out, and the build resumes on the stored base with no new try: its worktree moves onto the base, keeping the
// uncommitted work, and its implementer starts there at the next rerun.
func TestAfterTasksMovesWorktreeResumesOntoStoredBase(t *testing.T) {
	t.Parallel()
	const file = waitFile
	f := newWaitFixture(t)
	identify(t, f.repo)
	worktree := ImplementWorktree(f.stateDir, passEpic, store.ChangeTask{Seq: 1})
	writeFile(t, filepath.Join(worktree, "thing.go"), "package thing // kept\n")
	newBase := commitOff(t, f.repo, f.base, file, "package other\n")
	f.integrateTask(2, newBase)
	attempt := f.task().Build.Attempt
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "rerun", "after_tasks": []int64{2},
	}))
	f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	if check := f.lastCheck(); check.Revision != newBase || f.task().Build.Stage != StageRed {
		t.Fatalf("expected a fresh baseline before resuming: %+v", check)
	}
	f.finishCheck(f.lastCheck().ID, store.NodeCheckEnd{Exit: 1})
	f.runner.PassTasks(f.ctx, passEpic, []int64{1})
	if d := f.epic().Decisions; len(d) == 0 || d[len(d)-1].Text != "T1 rerun after T2: the code says so" {
		t.Errorf("decisions = %+v, want the rerun behind the integrated T2 recorded", d)
	}
	build := f.task().Build
	if build.Held != "" || build.Base != newBase || build.After != "2" || build.Attempt != attempt ||
		build.Stage != StageImplement {
		t.Fatalf("build held %q base %s after %q attempt %d stage %q, want resumed at %s keeping After "+
			"on attempt %d at implement", build.Held, build.Base, build.After, build.Attempt, build.Stage, newBase,
			attempt)
	}
	if parent := buildRun(t, worktree, "rev-parse", "HEAD^1"); parent != newBase {
		t.Errorf("worktree HEAD^1 %s, want the stored base %s", parent, newBase)
	}
	if data, err := os.ReadFile(filepath.Join(worktree, "thing.go")); err != nil ||
		string(data) != "package thing // kept\n" {
		t.Errorf("uncommitted work = %q, %v, want it kept", data, err)
	}
	if start := f.lastStart(); start.ID != passStep(StageImplement, attempt, 1) || start.Revision != newBase {
		t.Errorf("start %s at %s, want the implementer at rerun 1 on %s", start.ID, start.Revision, newBase)
	}
}
