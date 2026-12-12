package build

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// watchDurations returns what a repository's gate runs measured: the latest run of each command, newest first.
func watchDurations() []store.MeasuredDuration {
	return []store.MeasuredDuration{
		{Kind: "node check", Argv: []string{"make", "check"}, RunUsec: 370_500_000},
		{Kind: "capture", Argv: []string{"go", "test", "./internal/build"}, RunUsec: 90_000_000},
	}
}

// recordingStore is a fakeEscalationStore that records the project each measured durations read is for.
type recordingStore struct {
	fakeEscalationStore
	asked []string
}

func (s *recordingStore) MeasuredDurations(ctx context.Context, project string) ([]store.MeasuredDuration, error) {
	s.asked = append(s.asked, project)
	return s.fakeEscalationStore.MeasuredDurations(ctx, project)
}

// TestWatchMeasuredDurationsGivenToTheMonitor checks that an offered implementer step is told the measured durations of
// its epic's project, read for the project the epic's ProjectFunc names, one line each with its kind, argv and run time,
// and the decisions on every escalated request of the epic, oldest first, each with its task's label. A step not offered
// is told none of it, and a project that cannot be named leaves the step offered, with one line that says why the
// durations are missing.
func TestWatchMeasuredDurationsGivenToTheMonitor(t *testing.T) {
	t.Parallel()
	build := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1, Step: "impl-step"}
	decisions := []store.EpicDecision{
		{Seq: 1, ID: "T3-request-1", Text: "T3 rerun (escalated): the spec keeps the old shape", Time: escalateAt(1)},
		{Seq: 2, ID: "T3-request-2", Text: "T3 rerun: a plain request", Time: escalateAt(2)},
		{Seq: 3, ID: "T4-request-1", Text: "T4 fail (escalated): the planner splits it", Time: escalateAt(3)},
		{Seq: 4, ID: "T3-request-3", Text: "T3 re_brief (escalated): narrowed to the parser", Time: escalateAt(4)},
	}
	st := &recordingStore{fakeEscalationStore: fakeEscalationStore{
		epic: escalateEpic(decisions, escalateTask(build)), durations: watchDurations(),
	}}
	ctx := context.Background()
	watch := WatchEscalation(st, escalateProject)
	got, err := watch(ctx, decideEpic, "T3", "impl-step")
	if err != nil {
		t.Fatalf("WatchEscalation: %v", err)
	}
	want := enginehost.StepEscalation{
		Offered: true,
		Rulings: []string{
			"T3 rerun (escalated): the spec keeps the old shape",
			"T4 fail (escalated): the planner splits it",
			"T3 re_brief (escalated): narrowed to the parser",
		},
		Durations: []string{
			"node check make check ran 6m10.5s",
			"capture go test ./internal/build ran 1m30s",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("escalation = %+v, want %+v", got, want)
	}
	if !reflect.DeepEqual(st.asked, []string{"orrery"}) {
		t.Errorf("measured durations read for %v, want the project the ProjectFunc names, orrery", st.asked)
	}

	notOffered, err := watch(ctx, decideEpic, "T3", "other-step")
	if err != nil {
		t.Fatalf("WatchEscalation for a step not offered: %v", err)
	}
	if !reflect.DeepEqual(notOffered, enginehost.StepEscalation{}) {
		t.Errorf("escalation of a step not offered = %+v, want none", notOffered)
	}

	unnamed := func(context.Context, store.ChangeRow) (string, error) {
		return "", errors.New("no repository at the epic's host")
	}
	failing, err := WatchEscalation(st, unnamed)(ctx, decideEpic, "T3", "impl-step")
	if err != nil {
		t.Fatalf("WatchEscalation with an unnamed project: %v", err)
	}
	wantFailing := []string{"The measured durations could not be read: no repository at the epic's host"}
	if !failing.Offered || !reflect.DeepEqual(failing.Durations, wantFailing) {
		t.Errorf("escalation with an unnamed project = %+v, want offered with durations %q", failing, wantFailing)
	}
}

// TestWatchPointsToMeasuredRunTimesInTheOrchestratorPrompt checks that the Watch section of an orchestrator's prompt
// points to the measured run times of the repository's project, the command_metrics tool with the project the gate runs
// of the repository are recorded under, and lists none of them, and gives the epic's rulings on escalated requests,
// oldest first, each as a `- ` line under its label.
func TestWatchPointsToMeasuredRunTimesInTheOrchestratorPrompt(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	ctx := context.Background()
	host := hostexec.NewLocal()
	project, _, err := pools.Load(ctx, host, f.repo, f.getenv)
	if err != nil {
		t.Fatalf("pools.Load: %v", err)
	}
	ended := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	killed := false
	if _, err = f.store.RecordProcessRun(ctx, store.ProcessRun{
		Repository: project, Kind: "capture", Argv: []string{"go", "test", "./internal/build"},
		Cost: &store.GateCost{}, RunUsec: 90_000_000, Killed: &killed, Ended: ended,
	}); err != nil {
		t.Fatalf("RecordProcessRun: %v", err)
	}
	epic := f.epic()
	epic.Decisions = []store.EpicDecision{
		{Seq: 1, ID: "T1-request-1", Text: "T1 rerun (escalated): the spec keeps the old shape", Time: ended},
		{Seq: 2, ID: "T1-request-2", Text: "T1 rerun: a plain request", Time: ended},
	}
	got, err := f.runner.orchestratorPrompt(ctx, host, epic, View{Task: f.task()}, nil)
	if err != nil {
		t.Fatalf("orchestratorPrompt: %v", err)
	}
	want := "\n## Watch\n" + strings.Join([]string{
		measuredPointer(project),
		"Earlier rulings on escalated requests, oldest first:",
		"- T1 rerun (escalated): the spec keeps the old shape",
	}, "\n") + "\n\n## Tasks\n"
	if !strings.Contains(got, want) {
		t.Errorf("prompt lacks the Watch section %q:\n%s", want, got)
	}
	if strings.Contains(got, "go test ./internal/build ran") {
		t.Errorf("prompt lists a measured run time, want only the pointer to command_metrics:\n%s", got)
	}
}

// TestWatchMeasuredDurationsFitTheirBudget checks that the measured-duration lines cut each command to
// durationCommandLimit bytes on one line, give the newest commands that fit in durationsBudget, and end with one line
// that says how many older commands are not shown.
func TestWatchMeasuredDurationsFitTheirBudget(t *testing.T) {
	t.Parallel()
	script := "set -e\n" + strings.Repeat("x", 2*durationCommandLimit)
	durations := make([]store.MeasuredDuration, 0, 400)
	for range 400 {
		durations = append(durations, store.MeasuredDuration{
			Kind: "capture", Argv: []string{"sh", "-c", script}, RunUsec: 1_000_000,
		})
	}
	lines := durationLines(durations)
	if len(lines) < 2 {
		t.Fatalf("durationLines of 400 long commands = %d lines, want the ones that fit and a closing line", len(lines))
	}
	shown := lines[:len(lines)-1]
	want := "capture " + cutBytes("sh -c set -e "+strings.Repeat("x", 2*durationCommandLimit), durationCommandLimit) +
		" ran 1s"
	size := 0
	for i, line := range shown {
		if line != want {
			t.Fatalf("line %d = %q, want the command cut to %d bytes on one line, %q",
				i, line, durationCommandLimit, want)
		}
		size += len(line)
	}
	if size > durationsBudget || size+len(want) <= durationsBudget {
		t.Errorf("shown lines total %d bytes, want the most that fit in %d", size, durationsBudget)
	}
	wantLast := strconv.Itoa(len(durations)-len(shown)) + " older measured commands are not shown."
	if last := lines[len(lines)-1]; last != wantLast {
		t.Errorf("closing line = %q, want %q", last, wantLast)
	}
	if got := durationLines(durations[:3]); len(got) != 3 {
		t.Errorf("durationLines of 3 commands = %q, want all 3 and no closing line", got)
	}
}
