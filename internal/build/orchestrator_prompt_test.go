package build

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestOrchestratorReadsTaskFilesByKey(t *testing.T) {
	t.Parallel()
	owner := openPeer(3, "secret.go", "secret_test.go").Task
	owner.TestChanges = []string{"secret_test.go"}
	runner := &Runner{getenv: func(string) string { return "" }}
	lines, err := runner.requestTaskLines(
		t.Context(),
		hostexec.NewLocal(),
		store.ChangeRow{ID: "repo/api", Repository: t.TempDir()},
		owner,
	)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(lines, "\n")
	if strings.Contains(text, "secret") ||
		!strings.Contains(text, `Files: 2; change_get {"id":"repo/api","part":"task","task":"T3"}`) ||
		!strings.Contains(text, "Test changes: 1") {
		t.Fatalf("expected task counts and a keyed read: %s", text)
	}
}

func TestPeerLinesListOpenPendingIntegratedSinceTheBaseAndFailedTasks(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t)
	repo := setup.epic.Repository
	earlier := commitOff(t, repo, setup.base, "earlier.go", "package earlier\n")
	later := commitOff(t, repo, earlier, "later.go", "package later\n")
	task := store.ChangeTask{Seq: 1, Status: taskOpen, Build: store.TaskBuild{Base: earlier}}
	waiter := openPeer(2, "w.go")
	waiter.Task.Title, waiter.Task.Deliverable = "Wait", "waits"
	waiter.Task.Build.Held, waiter.Task.Build.After = HeldWaiting, "3"
	pending := acceptedPeer(3, "p.go")
	pending.Task.Title = "Pending"
	old := Peer{Task: store.ChangeTask{Seq: 4, Status: taskDone, Title: "Old"}, State: Integrated, Composed: earlier}
	recent := Peer{
		Task:     store.ChangeTask{Seq: 5, Status: taskDone, Title: "Recent"},
		State:    Integrated,
		Composed: later,
	}
	failed := Peer{Task: store.ChangeTask{
		Seq: 6, Status: taskFailed, Title: "Broke", Build: store.TaskBuild{Failure: "it broke"},
	}, State: Lost}
	got := peerLines(
		context.Background(),
		hostexec.NewLocal(),
		store.ChangeRow{Repository: repo, StoredBase: later},
		task,
		[]Peer{{Task: task}, waiter, pending, old, recent, failed},
	)
	want := []string{
		"Refresh target " + later + " (candidate if present, otherwise stored base). Compare git diff " + earlier + " " + later + ".",
		"- T2 [open, implement, waiting] Wait",
		"  deliverable: waits",
		"  files: 1; change_get part task, task T2",
		"  waits for: T3",
		"- T3 [accepted, not yet integrated] Pending",
		"  deliverable: ",
		"  changed: 1; change_get part task, task T3",
		"Composed in the target since this task's base:",
		"- T5 Recent, composed as " + later,
		"Failed:",
		"- T6 Broke",
		"  failure: it broke",
	}
	if !slices.Equal(got, want) {
		t.Errorf("peerLines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestHistoryOfListsEachDecisionAndWhatCameBack: History names each earlier decision with its version or question and
// how the implementer's next run ended, or, for a rerun, grant or re_brief another orchestrator followed before any
// implementer ran, that orreryd did not carry it out; a blocked return with what it lacked, and a step with no
// decision, and says nothing of a count of decisions left.
func TestHistoryOfListsEachDecisionAndWhatCameBack(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{Seq: 1, Build: store.TaskBuild{Decisions: 2}}
	rows := []store.StepRow{
		{ID: "i0", Schema: ImplementerSchema, End: endReturned, Status: "blocked", Result: `{"summary":"first"}`},
		{ID: "o0", Schema: OrchestratorSchema, End: endDone, Result: orchReturn(t, map[string]any{
			"decision": "rerun", "version": versionWith(map[string]any{
				"changed": []string{"deliverable", "gate"}, "deliverable": "read b.go:3", "gate": "check",
			}),
		})},
		{ID: "i1", Schema: ImplementerSchema, End: endReturned, Status: "blocked", Result: `{"summary":"again"}`},
		{ID: "o1", Schema: OrchestratorSchema, End: endDone, Result: orchReturn(t, map[string]any{
			"decision": "ask", "question": askQuestion(),
		})},
		{ID: "o2", Schema: OrchestratorSchema, End: "failed"},
		{ID: "o3", Schema: OrchestratorSchema},
		{ID: "o6", Schema: OrchestratorSchema, End: endReturned, Status: statusBlocked, Result: orchReturn(t,
			map[string]any{"status": "blocked", "evidence": "which field R1 means"})},
		{ID: "o7", Schema: OrchestratorSchema, End: endDone, Result: orchReturn(t, map[string]any{
			"decision": "re_brief", "version": filesVersion("c.go"),
		})},
		{ID: "o4", Schema: OrchestratorSchema, End: endDone, Result: orchReturn(t, map[string]any{
			"decision": "grant", "version": filesVersion("b.go"),
		})},
		{ID: "o5", Schema: OrchestratorSchema, End: endDone, Result: orchReturn(t, map[string]any{
			"decision": "rerun",
		})},
	}
	want := []string{
		"- T1 rerun: the code says so", "  version: changes deliverable, gate",
		"  then: the implementer ended returned, returning blocked: again",
		"- T1 ask (contract-cannot-hold): the code says so", "  question: R1's capture exits 2 as written",
		"  then: no implementer run since",
		"- o2: no decision (failed)",
		"- o6: blocked, lacking: which field R1 means",
		"- T1 re_brief: the code says so", "  version: changes files",
		"  then: orreryd did not carry it out, and o4 decided the request again",
		"- T1 grant b.go: the code says so", "  version: changes files",
		"  then: orreryd did not carry it out, and o5 decided the request again",
		"- T1 rerun: the code says so", "  version: changes nothing",
		"  then: no implementer run since",
	}
	if got := historyOf(rows, task); !slices.Equal(got, want) {
		t.Errorf("historyOf =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The Return section gives the last round's failed checks whole and an earlier round's by name and distinct failure
// lines, so twenty rounds of 4 KiB tails do not make twenty tails.
func TestReturnLinesCarryTheWholeReturnAndEachSendBack(t *testing.T) {
	t.Parallel()
	noise := strings.Repeat("ok  \texample.test/pkg\t0.10s\n", 200)
	step := &store.StepRow{
		End: endChecksFailed, Status: "done", Result: `{"status":"done","summary":"tried"}`,
		Checks: []store.StepCheck{
			{Round: 1, Name: "gate", OK: false, Detail: "gate exited 1",
				Stdout: noise + "--- FAIL: TestThing (0.01s)\n--- FAIL: TestThing (0.01s)\nFAIL\texample.test/pkg\n"},
			{Round: 2, Name: "owned", OK: false, Detail: "changed paths outside owned: a.go; take a.go out"},
			{Round: 3, Name: "gate", OK: false, Detail: "gate exited 2", Stdout: "FAIL thing_test.go:9\n"},
		},
	}
	want := []string{
		"Step end: checks_failed", "Status: done", `Kept return: {"status":"done","summary":"tried"}`,
		"Send-backs:",
		"- round 1, check gate:", "    --- FAIL: TestThing (0.01s)", "    FAIL\texample.test/pkg",
		"- round 2, check owned:", "    changed paths outside owned: a.go", "    take a.go out",
		"- round 3, check gate: gate exited 2", "  stdout:", "    FAIL thing_test.go:9",
	}
	if got := returnLines(step); !slices.Equal(got, want) {
		t.Errorf("returnLines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestReadWorktreeOfAMissingPathSaysItCouldNotBeRead(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "gone")
	lines := readWorktree(context.Background(), hostexec.NewLocal(), path, "base", nil).lines()
	if len(lines) != 2 || lines[0] != "Path: "+path ||
		!strings.HasPrefix(lines[1], "The worktree could not be read: ") {
		t.Errorf("lines = %q, want the path and why it could not be read", lines)
	}
}

// TestReadWorktreeCountsWorkAndPointsToGit: the Worktree section gives the worktree's path, HEAD and base, how many
// commits it has since the base, how many paths changed from the base with staged, uncommitted and untracked work
// included, of them how many are outside the task's files and how many are untracked, and the git commands that read
// them there. It lists no path and no line of the diff, however many untracked files the worktree holds.
func TestReadWorktreeCountsWorkAndPointsToGit(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t)
	path := filepath.Join(t.TempDir(), "implement")
	if err := AddWorktree(
		context.Background(),
		hostexec.NewLocal(),
		setup.epic.Repository,
		path,
		setup.base,
	); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(path, "mine.go"), "package mine // committed-marker\n")
	buildRun(t, path, "add", "mine.go")
	buildRun(t, path, "commit", "-q", "-m", "mine")
	writeFile(t, filepath.Join(path, "tracked.go"), "package tracked // staged-marker\n")
	buildRun(t, path, "add", "tracked.go")
	const untracked = 300
	for i := range untracked {
		writeFile(t, filepath.Join(path, "cache", fmt.Sprintf("entry%03d", i)), "cached\n")
	}
	tree := readWorktree(context.Background(), hostexec.NewLocal(), path, setup.base, []string{"mine.go"})
	head := strings.TrimSpace(buildRun(t, path, "rev-parse", "HEAD"))
	want := []string{
		"Path: " + path,
		"HEAD: " + head,
		"Base: " + setup.base,
		"Commits since the base: 1",
		fmt.Sprintf("Paths changed from the base, uncommitted work included: %d, of which %d are outside the task's "+
			"files and %d are untracked", untracked+2, untracked+1, untracked),
		fmt.Sprintf("Read them in the worktree with git: `git -C %[1]s status --short`, `git -C %[1]s log --oneline "+
			"%[2]s..HEAD`, `git -C %[1]s diff --stat %[2]s` and `git -C %[1]s diff %[2]s`.", path, setup.base),
	}
	if got := tree.lines(); !slices.Equal(got, want) {
		t.Errorf("Worktree section =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	text := strings.Join(tree.lines(), "\n")
	for _, listed := range []string{"cache/entry", "tracked.go", "committed-marker", "staged-marker"} {
		if strings.Contains(text, listed) {
			t.Errorf("Worktree section lists %q, want counts and pointers only:\n%s", listed, text)
		}
	}
}
