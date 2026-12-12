package build

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// isHex reports whether s is exactly digits lowercase hex digits.
func isHex(s string, digits int) bool {
	return len(s) == digits && strings.Trim(s, "0123456789abcdef") == ""
}

// taskView returns the view of open task 3 of epic acme/epic at build b.
func taskView(b store.TaskBuild) View {
	return View{Epic: "acme/epic", Task: store.ChangeTask{Seq: 3, Build: b}}
}

func TestStepIDIsHexAndStable(t *testing.T) {
	t.Parallel()
	got := StepID("acme/epic", 3, StageImplement, 1, 0, 0, 0)
	if !isHex(got, idLength) {
		t.Fatalf("StepID = %q, want %d lowercase hex digits", got, idLength)
	}
	if again := StepID("acme/epic", 3, StageImplement, 1, 0, 0, 0); again != got {
		t.Errorf("StepID for equal inputs = %q, then %q", got, again)
	}
}

func TestStepIDDiffersWhenAnyInputDiffers(t *testing.T) {
	t.Parallel()
	base := StepID("acme/epic", 3, StageImplement, 1, 0, 0, 0)
	variants := []struct {
		name string
		id   string
	}{
		{"epic", StepID("acme/other", 3, StageImplement, 1, 0, 0, 0)},
		{"seq", StepID("acme/epic", 4, StageImplement, 1, 0, 0, 0)},
		{"unit", StepID("acme/epic", 3, StageReview, 1, 0, 0, 0)},
		{"attempt", StepID("acme/epic", 3, StageImplement, 2, 0, 0, 0)},
		{"rerun", StepID("acme/epic", 3, StageImplement, 1, 1, 0, 0)},
		{"gate position", StepID("acme/epic", 3, StageImplement, 1, 0, 1, 0)},
		{"finding position", StepID("acme/epic", 3, StageImplement, 1, 0, 0, 1)},
	}
	for _, v := range variants {
		if v.id == base {
			t.Errorf("StepID with a different %s = base %q, want a different id", v.name, base)
		}
	}
}

// idTask returns task seq holding the evidence item whose conclusion is conclusion, as RunID reads a task.
func idTask(seq int64, conclusion string) store.ChangeTask {
	return store.ChangeTask{
		Seq: seq, Evidence: evidence.Item{Capture: []string{"scripts/check"}, Limit: 60, Conclusion: conclusion},
	}
}

func TestRunIDIsHexAndStable(t *testing.T) {
	t.Parallel()
	got := RunID("acme/epic", idTask(3, "it holds"), StageGreen, 1, 0)
	if !isHex(got, idLength) {
		t.Fatalf("RunID = %q, want %d lowercase hex digits", got, idLength)
	}
	if again := RunID("acme/epic", idTask(3, "it holds"), StageGreen, 1, 0); again != got {
		t.Errorf("RunID for equal inputs = %q, then %q", got, again)
	}
}

// TestRunIDDiffersWhenAnyInputDiffers: each input changes the id, the item a run is held to among them, so a red run
// held to a checking version's item has another id than one held to the task's own item.
func TestRunIDDiffersWhenAnyInputDiffers(t *testing.T) {
	t.Parallel()
	task := idTask(3, "it holds")
	base := RunID("acme/epic", task, StageGreen, 1, 0)
	item := idTask(3, "the new conclusion holds").Evidence
	checking := task
	checking.Versions = []store.TaskVersion{{Version: 2, State: store.VersionChecking, Evidence: &item}}
	variants := []struct {
		name string
		id   string
	}{
		{"epic", RunID("acme/other", task, StageGreen, 1, 0)},
		{"seq", RunID("acme/epic", idTask(4, "it holds"), StageGreen, 1, 0)},
		{"phase", RunID("acme/epic", task, StageRed, 1, 0)},
		{"attempt", RunID("acme/epic", task, StageGreen, 2, 0)},
		{"rerun", RunID("acme/epic", task, StageGreen, 1, 1)},
		{"item", RunID("acme/epic", idTask(3, "it still holds"), StageGreen, 1, 0)},
	}
	for _, v := range variants {
		if v.id == base {
			t.Errorf("RunID with a different %s = base %q, want a different id", v.name, base)
		}
	}
	if red, held := RunID(
		"acme/epic",
		task,
		StageRed,
		1,
		0,
	), RunID(
		"acme/epic",
		checking,
		StageRed,
		1,
		0,
	); red == held {
		t.Errorf("red RunID under a checking version = %q, the id of the task's own item, want another", held)
	}
	if green := RunID("acme/epic", checking, StageGreen, 1, 0); green != base {
		t.Errorf(
			"green RunID under a checking version = %q, want %q: green is held to the task's own item",
			green,
			base,
		)
	}
}

func TestTaskDirIsHexNameUnderTaskWorktrees(t *testing.T) {
	t.Parallel()
	dir := TaskDir("/state", "acme/epic", 3)
	if got, want := filepath.Dir(dir), filepath.Join("/state", "task-worktrees"); got != want {
		t.Errorf("TaskDir parent = %q, want %q", got, want)
	}
	if name := filepath.Base(dir); !isHex(name, taskDirLength) {
		t.Errorf("TaskDir name = %q, want %d lowercase hex digits", name, taskDirLength)
	}
	if again := TaskDir("/state", "acme/epic", 3); again != dir {
		t.Errorf("TaskDir for equal inputs = %q, then %q", dir, again)
	}
	if other := TaskDir("/state", "acme/epic", 4); other == dir {
		t.Errorf("TaskDir for seq 4 = TaskDir for seq 3 = %q", dir)
	}
	if other := TaskDir("/state", "acme/other", 3); other == dir {
		t.Errorf("TaskDir for epic acme/other = TaskDir for acme/epic = %q", dir)
	}
}

func TestSpendFirstAttemptMovesToSecond(t *testing.T) {
	t.Parallel()
	v := taskView(store.TaskBuild{
		Stage: StageGreen, Base: "base", Attempt: 1, Rerun: 2, Step: "step", RedRun: "red-run",
		GreenRun: "green-run", Revision: "rev", Refs: "refs", Failure: "old",
	})
	got := spend(v, "the judge found a defect")
	want := Action{Kind: ActFail, Reason: "the judge found a defect"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("spend on attempt 1 = %+v, want %+v", got, want)
	}
}

func TestSpendSecondAttemptFails(t *testing.T) {
	t.Parallel()
	v := taskView(store.TaskBuild{Stage: StageGreen, Base: "base", Attempt: 2, RedRun: "red-run", Failure: "old"})
	got := spend(v, "the judge found a defect")
	want := Action{Kind: ActFail, Reason: "the judge found a defect"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("spend on attempt 2 = %+v, want %+v", got, want)
	}
}

// TestNoVerdictRerunRerunsANewNoVerdict: a no verdict whose key is none of the unit's earlier no verdicts' reruns the
// unit, with its step and key added to the build's no verdicts.
func TestNoVerdictRerunRerunsANewNoVerdict(t *testing.T) {
	t.Parallel()
	earlier := withSeen("", "step-a", "key-a")
	v := taskView(store.TaskBuild{Stage: StageGreen, Base: "base", Attempt: 1, Rerun: 1, Revision: "rev",
		NoVerdicts: earlier})
	got, _, again := noVerdictRerun(v, "step-b", "key-b")
	want := Action{Kind: ActMove, Next: store.TaskBuild{
		Stage: StageGreen, Base: "base", Attempt: 1, Rerun: 2, Revision: "rev",
		NoVerdicts: withSeen(earlier, "step-b", "key-b"),
	}}
	if !again || !reflect.DeepEqual(got, want) {
		t.Errorf("noVerdictRerun of a new key = %+v, %t, want %+v, true", got, again, want)
	}
}

// TestNoVerdictRerunHandsOnARepeatOfAnyEarlierNoVerdict: a no verdict whose key is an earlier no verdict's of the unit
// is not rerun, whichever earlier one it repeats, so no verdicts that alternate between two ends settle too. The unit
// decides what it means, with the name of the one it repeated, so nothing parks.
func TestNoVerdictRerunHandsOnARepeatOfAnyEarlierNoVerdict(t *testing.T) {
	t.Parallel()
	v := taskView(store.TaskBuild{Stage: StageGreen, Base: "base", Attempt: 1, Rerun: 2,
		NoVerdicts: withSeen(withSeen("", "step-a", "key-a"), "step-b", "key-b")})
	got, earlier, again := noVerdictRerun(v, "step-c", "key-a")
	if again || earlier != "step-a" || !reflect.DeepEqual(got, Action{}) {
		t.Errorf("noVerdictRerun of step-a's key = %+v, %q, %t, want the zero action, step-a and false", got,
			earlier, again)
	}
}

func TestNewFillsDefaults(t *testing.T) {
	t.Parallel()
	runner := New(Config{})
	// The default clock is time.Now when its reading falls between two readings of time.Now taken around it.
	before := time.Now()
	got := runner.now()
	after := time.Now()
	if got.Before(before) || got.After(after) {
		t.Errorf("default clock read %v, outside the time.Now readings %v and %v around it", got, before, after)
	}
	if got := runner.getenv("PATH"); got == "" || got != os.Getenv("PATH") {
		t.Errorf("default getenv(PATH) = %q, want os.Getenv's %q", got, os.Getenv("PATH"))
	}
	if runner.logger.Enabled(context.Background(), slog.LevelError) {
		t.Error("default logger is enabled at error level, want a discarding logger")
	}
	fixed := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	if got := New(Config{Now: func() time.Time { return fixed }}).now(); !got.Equal(fixed) {
		t.Errorf("configured clock = %v, want %v", got, fixed)
	}
	logger := slog.New(slog.DiscardHandler)
	if got := New(Config{Logger: logger}).logger; got != logger {
		t.Errorf("configured logger = %p, want %p", got, logger)
	}
	getenv := func(string) string { return "configured" }
	if got := New(Config{Getenv: getenv}).getenv("ANY"); got != "configured" {
		t.Errorf("configured getenv = %q, want %q", got, "configured")
	}
}
