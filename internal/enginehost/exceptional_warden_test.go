package enginehost

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// exceptionalWaitReturn is the done return of a warden step that waits, which the tests queue for the steps they expect.
const exceptionalWaitReturn = `{"status":"done","choice":"wait","reason":"the run is still going"}`

// exceptionalWakeOf returns a wake of host box for why, which names runs as the broker names the runs an exceptional
// wake is for.
func exceptionalWakeOf(why string, runs ...grants.WokenRun) grants.WardenWake {
	wake := wardenTestWake(grants.WakeExceptional, why)
	wake.Runs = runs
	return wake
}

// TestExceptionalRunWakesHandsTaskRunToOrchestrator checks an exceptional wake for a run marked failure that names a task:
// its task's orchestrator is handed the run with the history of its command, its newest output and key lines, the load of
// the host and what the run is for, and no warden step starts, though requests with epics wait.
func TestExceptionalRunWakesHandsTaskRunToOrchestrator(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	at := wardenTestTime()
	command := []string{"gradle", "test"}
	const workspace = "/repos/epic-a/work"
	f.broker.running = []grants.BoardRun{
		{
			Grant:      "g-task",
			Epic:       "epic-a",
			Task:       "T2",
			Ref:        "cap-1",
			Project:    "/repos/epic-a",
			Repository: "/repos/epic-a",
			Workspace:  workspace,
			Kind:       grants.KindCapture,
			Command:    command,
			Since:      at.Add(-10 * time.Minute),
			Normal:     4 * time.Minute,
			NormalRuns: 12,
			Point:      8 * time.Minute,
			Disaster:   24 * time.Minute,
			Machine:    "m1",
			Mark:       grants.MarkFailure,
		},
	}
	seeded := make([]store.ProcessRun, 0, 12)
	for i := range 12 {
		seeded = append(seeded, store.ProcessRun{
			ID: int64(100 - i), Kind: store.ProcessRunCapture, RunUsec: int64(i+1) * 1000000,
		})
	}
	f.wardenStore.seed(store.CommandKey(command, workspace), seeded...)
	f.live.runs["g-task"] = LiveRun{
		Grant: "g-task", Host: "box", Newest: "compiling module 4 of 9", KeyLines: []string{"running :test"},
	}

	w.Wake(
		t.Context(),
		exceptionalWakeOf("exceptional run on box: g-task passed its failure point",
			grants.WokenRun{Grant: "g-task", For: grants.WakeForFailure}),
	)
	w.drives.Wait()

	handed := f.tasks.handed()
	if len(handed) != 1 {
		t.Fatalf("%d runs handed to tasks, want 1", len(handed))
	}
	got := handed[0]
	if got.Host != "box" || got.Run.Grant != "g-task" || got.Run.Mark != grants.MarkFailure {
		t.Errorf("run handed is on host %q as grant %q marked %q, want box, g-task, failure",
			got.Host, got.Run.Grant, got.Run.Mark)
	}
	for _, want := range []string{"kind capture", "epic epic-a", "task T2", "ref cap-1"} {
		if !strings.Contains(got.Purpose, want) {
			t.Errorf("purpose %q lacks %q", got.Purpose, want)
		}
	}
	// The history is the newest ten of the twelve seeded: the store is asked for ten.
	if !reflect.DeepEqual(got.History, seeded[:10]) || got.HistoryErr != "" {
		t.Errorf("history = %+v (err %q), want the newest ten seeded", got.History, got.HistoryErr)
	}
	if got.Newest != "compiling module 4 of 9" || !reflect.DeepEqual(got.KeyLines, []string{"running :test"}) {
		t.Errorf("newest %q and key lines %v, want the live run's", got.Newest, got.KeyLines)
	}
	if got.Load.LoadPercent != 150 || got.LoadErr != "" {
		t.Errorf("load %+v (err %q), want the host's 150%%", got.Load, got.LoadErr)
	}
	want := []ExceptionalChoice{ExceptionalLetRun, ExceptionalRerun, ExceptionalMove, ExceptionalSendBack}
	if !reflect.DeepEqual(got.Choices, want) {
		t.Errorf("choices = %v, want %v", got.Choices, want)
	}
	if started := f.steps.stepStarts(); len(started) != 0 {
		t.Errorf("%d warden steps started, want none: the only marked run has a task", len(started))
	}
}

// TestExceptionalRunWakesWardenRulesRunWithoutTask checks an exceptional wake for a run marked failure that names no task:
// the warden's step starts, and its prompt shows the run's mark, its command's history, its newest output and its key
// lines.
func TestExceptionalRunWakesWardenRulesRunWithoutTask(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	at := wardenTestTime()
	command := []string{"go", "test", "./..."}
	f.broker.running = []grants.BoardRun{{
		Grant: "g-warden", Epic: "epic-a", Ref: "step-9", Project: "/repos/epic-a", Repository: "/repos/epic-a",
		Workspace: "/repos/epic-a", Kind: grants.KindStepGate, Command: command,
		Since: at.Add(-9*time.Minute - 12*time.Second), Normal: 4 * time.Minute, NormalRuns: 12,
		Point: 8 * time.Minute, Disaster: 24 * time.Minute, Machine: "m1", Mark: grants.MarkFailure,
	}}
	exit := 0
	f.wardenStore.seed(store.CommandKey(command, "/repos/epic-a"), store.ProcessRun{
		ID: 41, Kind: store.ProcessRunStepGate, Started: at.Add(-time.Hour), Exit: &exit,
		RunUsec: int64(4 * time.Minute / time.Microsecond), Machine: "m1",
	})
	f.live.runs["g-warden"] = LiveRun{
		Grant: "g-warden", Host: "box", Newest: "PASS in 4m", KeyLines: []string{"=== RUN TestSettle"},
	}
	f.steps.queue(wardenDoneRow(exceptionalWaitReturn))

	w.Wake(
		t.Context(),
		exceptionalWakeOf("exceptional run on box: g-warden passed its failure point",
			grants.WokenRun{Grant: "g-warden", For: grants.WakeForFailure}),
	)
	w.drives.Wait()

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d warden steps started, want 1", len(started))
	}
	prompt := started[0].Prompt
	for _, want := range []string{
		"Exceptional runs you rule on (1)",
		"- Grant g-warden, mark failure: kind step gate, epic epic-a, task none, ref step-9.",
		"  - started 2026-11-30T11:00:00Z, exit 0, ran 4m0s, machine m1",
		`  Newest output: "PASS in 4m".`,
		"  - === RUN TestSettle",
		"  Choices it may take: let_run, rerun, move.",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if handed := f.tasks.handed(); len(handed) != 0 {
		t.Errorf("%d runs handed to tasks, want none: the run has no task", len(handed))
	}
}

// TestExceptionalRunWakesStepOnControllerWithNoEpic checks an exceptional wake for a run that names no task and no epic,
// when nothing waits on the host: the step starts, in the warden's home at its HEAD, on the controller.
func TestExceptionalRunWakesStepOnControllerWithNoEpic(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	at := wardenTestTime()
	f.broker.waiting = nil
	f.broker.running = []grants.BoardRun{{
		Grant: "g-release", Ref: "release-1", Project: "/repos/release", Repository: "/repos/release",
		Workspace: "/repos/release", Kind: grants.KindStepGate, Command: []string{"make", "check"},
		Since: at.Add(-30 * time.Minute), Mark: grants.MarkDisaster,
	}}
	f.steps.queue(wardenDoneRow(exceptionalWaitReturn))

	w.Wake(
		t.Context(),
		exceptionalWakeOf("exceptional run on box: g-release passed its disaster point",
			grants.WokenRun{Grant: "g-release", For: grants.WakeForDisaster}),
	)
	w.drives.Wait()

	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d warden steps started, want 1", len(started))
	}
	start := started[0]
	if start.Workspace != wardenTestHome || start.Revision != "" || start.Host != wardenTestController ||
		start.Epic != "" {
		t.Errorf("step runs in %q at %q on host %q for epic %q; want %s at HEAD on %s, with no epic",
			start.Workspace, start.Revision, start.Host, start.Epic, wardenTestHome, wardenTestController)
	}
	if start.Task != "warden:box" || !start.ReadOnly {
		t.Errorf("step is task %q, read-only %v; want warden:box, read-only", start.Task, start.ReadOnly)
	}
	if !strings.Contains(start.Prompt, "- Grant g-release, mark disaster:") {
		t.Errorf("prompt lacks the marked run:\n%s", start.Prompt)
	}
}

// TestExceptionalRunWakesNoRunRuledByBoth checks an exceptional wake with two marked runs, one that names a task and one
// that names none: the task's orchestrator is handed only the first, and the warden's step rules only the second.
func TestExceptionalRunWakesNoRunRuledByBoth(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	at := wardenTestTime()
	f.broker.running = []grants.BoardRun{
		{
			Grant: "g-task", Epic: "epic-a", Task: "T2", Ref: "cap-1", Project: "/repos/epic-a",
			Repository: "/repos/epic-a", Workspace: "/repos/epic-a", Kind: grants.KindCapture,
			Command: []string{"gradle", "test"}, Since: at.Add(-30 * time.Minute), Mark: grants.MarkDisaster,
		},
		{
			Grant: "g-warden", Epic: "epic-b", Ref: "step-9", Project: "/repos/epic-b", Repository: "/repos/epic-b",
			Workspace: "/repos/epic-b", Kind: grants.KindStepGate, Command: []string{"make", "check"},
			Since: at.Add(-9 * time.Minute), Mark: grants.MarkFailure,
		},
	}
	f.live.runs["g-task"] = LiveRun{Grant: "g-task", Newest: "task run output", KeyLines: []string{"task key line"}}
	f.live.runs["g-warden"] = LiveRun{
		Grant:    "g-warden",
		Newest:   "warden run output",
		KeyLines: []string{"warden key line"},
	}
	f.steps.queue(wardenDoneRow(exceptionalWaitReturn))

	w.Wake(t.Context(), exceptionalWakeOf("exceptional run on box: two runs passed a point",
		grants.WokenRun{Grant: "g-task", For: grants.WakeForDisaster},
		grants.WokenRun{Grant: "g-warden", For: grants.WakeForFailure},
	))
	w.drives.Wait()

	handed := f.tasks.handed()
	if len(handed) != 1 || handed[0].Run.Grant != "g-task" {
		t.Fatalf("%d runs handed to tasks, want only the run g-task", len(handed))
	}
	started := f.steps.stepStarts()
	if len(started) != 1 {
		t.Fatalf("%d warden steps started, want 1", len(started))
	}
	prompt := started[0].Prompt
	for _, want := range []string{
		"- Grant g-warden, mark failure:",
		`Newest output: "warden run output".`,
		"  - warden key line",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	for _, unwanted := range []string{"- Grant g-task, mark", "task run output", "task key line"} {
		if strings.Contains(prompt, unwanted) {
			t.Errorf("prompt holds %q, the run a task rules on:\n%s", unwanted, prompt)
		}
	}
}

// TestExceptionalRunHistoryReadsTheProject checks that the history of a task's run is read under its project, the
// repository its process runs are recorded under, and not under its task worktree. Until 2026-12-11 it was read under the
// worktree, which no process run names, so 1,476 of 1,489 rulings saw no history.
func TestExceptionalRunHistoryReadsTheProject(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	at := wardenTestTime()
	command := []string{"just", "check-changed"}
	const worktree = "/state/task-worktrees/abc/implement"
	f.broker.running = []grants.BoardRun{{
		Grant: "g-task", Epic: "epic-a", Task: "T5", Ref: "step-1", Project: "/repos/epic-a", Repository: worktree,
		Workspace: worktree, Kind: grants.KindStepGate, Command: command, Since: at.Add(-16 * time.Minute),
		Normal: 7 * time.Minute, NormalRuns: 10, Point: 15 * time.Minute, Disaster: 32 * time.Minute, Machine: "m1",
		Mark: grants.MarkFailure,
	}}
	w.Wake(
		t.Context(),
		exceptionalWakeOf("exceptional run on box: g-task passed its failure point",
			grants.WokenRun{Grant: "g-task", For: grants.WakeForFailure}),
	)
	w.drives.Wait()

	f.wardenStore.mu.Lock()
	asked := slices.Clone(f.wardenStore.commands)
	f.wardenStore.mu.Unlock()
	want := []wardenCommandRuns{{
		repository: "/repos/epic-a", commandKey: store.CommandKey(command, worktree), limit: exceptionalHistoryRuns,
	}}
	if !reflect.DeepEqual(asked, want) {
		t.Errorf("history asked for %+v, want %+v", asked, want)
	}
}
