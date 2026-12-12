package build

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// watchFixture returns a pass fixture whose task 1 has its base at the fixture's base, as a started task does, and its
// implement worktree at that base, with the path of the worktree.
func watchFixture(t *testing.T) (*passFixture, string) {
	t.Helper()
	f := newPassFixture(t)
	build := f.task().Build
	build.Base = f.base
	f.setBuild(build)
	worktree := f.addTaskWorktree("implement")
	return f, worktree
}

// TestOrchestratorWatchShowsTheEscalatedStepInTheRequestPrompt: the prompt of a request whose implementer step ended
// escalated has a Watch section after Worktree, with the step's start, end and wall time, its commits from the base as
// a count with the newest subjects, the reason of its escalated end, and each monitor verdict stored on it with its
// trip, verdict and doing line. The judge's verdict on the step is left out.
func TestOrchestratorWatchShowsTheEscalatedStepInTheRequestPrompt(t *testing.T) {
	t.Parallel()
	f, worktree := watchFixture(t)
	for _, subject := range []string{"first", "second", "third", "fourth"} {
		writeFile(t, filepath.Join(worktree, subject+".go"), "package p\n")
		buildRun(t, worktree, "add", subject+".go")
		buildRun(t, worktree, "commit", "-q", "-m", subject)
	}
	started := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	row := store.StepRow{
		ID: "i1", Schema: ImplementerSchema, End: enginehost.EndEscalated,
		Reason:  "long commands: go test ./internal/build ran 6m10s; no commit since the first",
		Started: started, Ended: started.Add(47 * time.Minute),
		Verdicts: []store.StepVerdict{
			{Kind: "monitor", Trip: "periodic", Verdict: "progressing", Detail: "editing the parser"},
			{Kind: "judge", Trip: "", Verdict: "not met", Detail: "the judge's line"},
			{Kind: "monitor", Trip: "tool_stuck", Verdict: "long_command", Detail: "running go test ./internal/build"},
		},
	}
	got, err := f.runner.orchestratorPrompt(
		context.Background(), hostexec.NewLocal(), f.epic(), View{Task: f.task(), Returned: &row}, nil,
	)
	if err != nil {
		t.Fatalf("orchestratorPrompt: %v", err)
	}
	want := []string{
		"Started: 2026-12-04T09:00:00Z",
		"Ended: 2026-12-04T09:47:00Z",
		"Wall time: 47m0s",
		"Commits from the base: 4, newest first:",
		"- fourth",
		"- third",
		"- second",
		"Escalation: long commands: go test ./internal/build ran 6m10s; no commit since the first",
		"Monitor verdicts:",
		"- periodic trip, verdict progressing, doing: editing the parser",
		"- tool_stuck trip, verdict long_command, doing: running go test ./internal/build",
	}
	block := "\n## Watch\n" + strings.Join(want, "\n") + "\nMeasured run times: "
	if !strings.Contains(got, block) {
		t.Errorf("prompt lacks the Watch section %q:\n%s", strings.Join(want, "\n"), got)
	}
	worktreeAt, watchAt := strings.Index(got, "\n## Worktree\n"), strings.Index(got, "\n## Watch\n")
	if worktreeAt < 0 || watchAt < worktreeAt {
		t.Errorf("Watch section at %d, want it after Worktree at %d", watchAt, worktreeAt)
	}
}

// TestOrchestratorWatchShowsTheHeldEscalation: the prompt of a request whose implementer step its escalation holds has
// the hold's watch evidence as its Escalation, while the step has no end yet: its end and wall time say None., as they
// do for a step that has not ended.
func TestOrchestratorWatchShowsTheHeldEscalation(t *testing.T) {
	t.Parallel()
	f, _ := watchFixture(t)
	const evidence = "long commands: go test ./internal/build ran 6m10s; no commit since the first"
	started := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	row := store.StepRow{ID: "i1", Schema: ImplementerSchema, LoopEscalated: evidence, Started: started}
	got, err := f.runner.orchestratorPrompt(
		context.Background(), hostexec.NewLocal(), f.epic(), View{Task: f.task(), Returned: &row}, nil,
	)
	if err != nil {
		t.Fatalf("orchestratorPrompt: %v", err)
	}
	want := "\n## Watch\n" + strings.Join([]string{
		"Started: 2026-12-04T09:00:00Z",
		"Ended: None.",
		"Wall time: None.",
		"Commits from the base: 0, newest first: None.",
		"Escalation: " + evidence,
		"Monitor verdicts: None.",
	}, "\n") + "\nMeasured run times: "
	if !strings.Contains(got, want) {
		t.Errorf("prompt lacks the held step's Watch section %q:\n%s", want, got)
	}
}

// TestOrchestratorWatchSaysNoneForWhatTheStepDidNotHave: a step that did not end escalated gives None. for its
// escalation even when its end has a reason, and a step with no commits, no start or end and no monitor verdict gives
// None. for each of those parts. A request with no step has a Watch section of the measured run times' pointer alone.
func TestOrchestratorWatchSaysNoneForWhatTheStepDidNotHave(t *testing.T) {
	t.Parallel()
	f, _ := watchFixture(t)
	row := store.StepRow{
		ID: "i1", Schema: ImplementerSchema, End: endReturned, Status: "blocked", Reason: "returned blocked",
		Result: `{"status":"blocked","summary":"the spec is short"}`,
	}
	ctx := context.Background()
	got, err := f.runner.orchestratorPrompt(
		ctx, hostexec.NewLocal(), f.epic(), View{Task: f.task(), Returned: &row}, nil,
	)
	if err != nil {
		t.Fatalf("orchestratorPrompt: %v", err)
	}
	want := "\n## Watch\n" + strings.Join([]string{
		"Started: None.",
		"Ended: None.",
		"Wall time: None.",
		"Commits from the base: 0, newest first: None.",
		"Escalation: None.",
		"Monitor verdicts: None.",
	}, "\n") + "\nMeasured run times: "
	if !strings.Contains(got, want) {
		t.Errorf("prompt lacks the Watch section %q:\n%s", want, got)
	}
	got, err = f.runner.orchestratorPrompt(ctx, hostexec.NewLocal(), f.epic(), View{Task: f.task()}, nil)
	if err != nil {
		t.Fatalf("orchestratorPrompt without a step: %v", err)
	}
	if !strings.Contains(got, "\n## Watch\nMeasured run times: ") {
		t.Errorf("prompt without a step lacks a Watch section of the measured run times' pointer alone:\n%s", got)
	}
}

// TestOrchestratorWatchRoleIsSpeedFirstAndAnswersAnEscalationByItsWatch: the role text puts the Change's speed first,
// says which steps churn, that a long command is judged against the measured run times command_metrics gives and the
// earlier rulings the Watch section gives, and that a churning step is cut and re-specified by a re_brief or a fail, and says an unchanged
// rerun answers an escalation only when the Watch section shows the step converging or waiting on a normal command,
// with its reason saying which.
func TestOrchestratorWatchRoleIsSpeedFirstAndAnswersAnEscalationByItsWatch(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"The Change's speed comes first.",
		"The Watch section gives the step's start, end and wall time, its commits from the base, the long commands and " +
			"the watch's evidence of an escalation, and each monitor verdict on the step with its trip and doing line.",
		"The Watch section names the command_metrics tool, which gives how long each of this repository's commands has " +
			"run, and when the Change has ruled on escalated requests, it gives those rulings.",
		"Churning means a long time, few or no commits, or repeated commands or tests.",
		"A long command is judged against its measured run times, which command_metrics gives, and the earlier " +
			"rulings: a command near what this repository measured for it is normal.",
		"A step that the Watch section shows churning is cut and re-specified: by a re_brief that narrows the task",
		"or by a fail that hands the task to the planner to split it.",
		"An escalation is a request whose implementer step the step watch stopped:",
		"An unchanged rerun answers an escalation only when the Watch section shows the step was converging",
		"or waiting on a command normal for this repository.",
		"Its reason then says which the Watch section shows, because the rerun's monitor reads that ruling.",
	} {
		if !strings.Contains(OrchestratorRole, want) {
			t.Errorf("orchestrator role lacks %q", want)
		}
	}
	speed := strings.Index(OrchestratorRole, "The Change's speed comes first.")
	implementer := strings.Index(OrchestratorRole, "The implementer runs under the selected writer profile")
	if speed < 0 || speed > implementer {
		t.Errorf("speed-first paragraph at %d, want it before the implementer paragraph at %d", speed, implementer)
	}
}
