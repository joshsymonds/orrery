package build

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

// ordinaryCommit is the commit an ordinary task's implementer returned, which its green capture runs at.
const ordinaryCommit = "c0ffee24e4bfc11691be94b7acdce4340bce6cac"

// ordinaryFail is the output of the ordinary tests' capture failing at the base.
const ordinaryFail = "=== RUN   TestGreeting\n--- FAIL: TestGreeting (0.00s)\nFAIL\n"

// ordinaryItem is the capture item the ordinary tests' task is held to.
func ordinaryItem() evidence.Item {
	return evidence.Item{
		Kind: evidence.KindTest, Capture: []string{"/usr/bin/env", "go", "test", "-run", "^TestGreeting$", "."},
		Limit: 600, Conclusion: "TestGreeting passes", Tests: []string{"greeting_test.go"},
	}
}

// ordinaryTask is task 2 of decideEpic at build, held to ordinaryItem.
func ordinaryTask(build store.TaskBuild) store.ChangeTask {
	return store.ChangeTask{Seq: 2, Title: "Greet from the CLI", Build: build, Evidence: ordinaryItem()}
}

// ordinaryView is the view of ordinaryTask at build, with check as its unit's capture.
func ordinaryView(build store.TaskBuild, check *store.NodeCheck) View {
	return View{
		Epic: decideEpic, Branch: decideBranch, Task: ordinaryTask(build), ordinaryCheck: check,
	}
}

// endedCheck is a check id at revision that ended with exit and stdout.
func endedCheck(id, revision string, exit int, stdout string) *store.NodeCheck {
	return &store.NodeCheck{
		ID: id, Revision: revision, State: store.NodeEnded, Exit: exit, Stdout: stdout,
		Argv: ordinaryItem().Capture, Ended: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC),
	}
}

// TestOrdinaryCheckID checks that the id of an ordinary capture check is 32 hex digits that differ by phase, rerun,
// revision and task scope, and that the same inputs give the same id.
func TestOrdinaryCheckID(t *testing.T) {
	t.Parallel()
	red := ordinaryTask(store.TaskBuild{Stage: StageRed, Base: decideBranch})
	green := ordinaryTask(store.TaskBuild{Stage: StageGreen, Base: decideBranch, Attempt: 1, Revision: ordinaryCommit})
	moved := green
	moved.Build.Revision = "another-commit"
	reopened := red
	reopened.Generation = 1
	ids := map[string]string{
		"red":         ordinaryCheckID(decideEpic, red, 0),
		"red rerun":   ordinaryCheckID(decideEpic, red, 1),
		"green":       ordinaryCheckID(decideEpic, green, 0),
		"green moved": ordinaryCheckID(decideEpic, moved, 0),
		"reopened":    ordinaryCheckID(decideEpic, reopened, 0),
	}
	seen := map[string]string{}
	for name, id := range ids {
		if len(id) != idLength || strings.Trim(id, "0123456789abcdef") != "" {
			t.Errorf("%s id %q is not %d lowercase hex digits", name, id, idLength)
		}
		if other, ok := seen[id]; ok {
			t.Errorf("%s and %s share id %s", name, other, id)
		}
		seen[id] = name
	}
	if again := ordinaryCheckID(decideEpic, red, 0); again != ids["red"] {
		t.Errorf("red id again = %s, want %s", again, ids["red"])
	}
}

func TestDecideOrdinary(t *testing.T) {
	t.Parallel()
	red := store.TaskBuild{Stage: StageRed, Base: decideBranch}
	redRerun := red
	redRerun.Rerun = 1
	implement := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1}
	reassess := implement
	reassess.Held = HeldParked
	green := store.TaskBuild{Stage: StageGreen, Base: decideBranch, Attempt: 1, Revision: ordinaryCommit}
	greenRerun := green
	greenRerun.Rerun = 1
	review := green
	review.Stage = StageReview
	redID := ordinaryCheckID(decideEpic, ordinaryTask(red), 0)
	passedAtBase := "T2 red: the capture passed at the base (exit 0, check red-check), so it does not show the " +
		"change failing there"
	stopped := ordinaryView(red, nil)
	stopped.Paused = true
	supplied := ordinaryView(red, nil)
	supplied.Task.AdditionalEvidence = []evidence.Item{{Supplied: []string{"docs/read.md"}, Conclusion: "reads"}}
	multi := ordinaryView(red, endedCheck("red-check", decideBranch, 1, ordinaryFail))
	multi.Task.AdditionalEvidence = []evidence.Item{ordinaryItem()}
	multiNext := red
	multiNext.ProofPos = 1
	afterRelease := ordinaryView(multiNext, nil)
	afterRelease.Task.AdditionalEvidence = []evidence.Item{{
		Capture: []string{"scripts/smoke"}, Conclusion: "smoke after release", AfterRelease: true,
	}}
	runDecideCases(t, Decide, []decideCase{
		{
			name: "red with no check runs the capture at the base",
			view: ordinaryView(red, nil),
			want: Action{Kind: ActOrdinaryCheck, ID: redID, Revision: decideBranch},
		},
		{
			name: "a stopped epic starts no capture",
			view: stopped,
			want: Action{Kind: ActNone},
		},
		{
			name: "a running red capture waits",
			view: ordinaryView(red, &store.NodeCheck{ID: redID, State: store.NodeRunning}),
			want: Action{Kind: ActNone},
		},
		{
			name: "red failing at the base moves to the implementer with nothing to note",
			view: ordinaryView(red, endedCheck("red-check", decideBranch, 1, ordinaryFail)),
			want: Action{Kind: ActMove, Next: implement},
		},
		{
			name: "red passing at the base asks the planner before implementation",
			view: ordinaryView(red, endedCheck("red-check", decideBranch, 0, "PASS\n")),
			want: Action{
				Kind:   ActPark,
				Next:   reassess,
				Reason: passedAtBase + ". Reassess the remaining work. retry_task continues from this receipt without repeating the capture.",
			},
		},
		{
			name: "an environment exit reruns red",
			view: ordinaryView(red, endedCheck("red-check", decideBranch, store.EnvironmentExit, "")),
			want: Action{Kind: ActMove, Next: redRerun},
		},
		{
			name: "a capture that did not run reruns red",
			view: ordinaryView(red, &store.NodeCheck{ID: "red-check", State: store.NodeEnded, NotRun: "no slot"}),
			want: Action{Kind: ActMove, Next: redRerun},
		},
		{
			name: "red at a further proof position moves to the next proof",
			view: multi,
			want: Action{Kind: ActMove, Next: multiNext},
		},
		{
			name: "an item due after release advances with no capture",
			view: afterRelease,
			want: Action{Kind: ActMove, Next: implement},
		},
		{
			name: "green with no check runs the capture at the commit",
			view: ordinaryView(green, nil),
			want: Action{
				Kind:     ActOrdinaryCheck,
				ID:       ordinaryCheckID(decideEpic, ordinaryTask(green), 0),
				Revision: ordinaryCommit,
			},
		},
		{
			name: "green passing at the commit moves to review",
			view: ordinaryView(green, endedCheck("green-check", ordinaryCommit, 0, "PASS\n")),
			want: Action{Kind: ActMove, Next: review},
		},
		{
			name: "an environment exit reruns green",
			view: ordinaryView(green, endedCheck("green-check", ordinaryCommit, store.EnvironmentExit, "")),
			want: Action{Kind: ActMove, Next: greenRerun},
		},
		{
			name: "a task with a supplied proof collects files through the evidence service",
			view: supplied,
			want: Action{
				Kind: ActStartRun, Phase: StageRed, Revision: decideBranch,
				ID: RunID(decideEpic, supplied.Task, StageRed, 0, 0),
			},
		},
	})
}

// TestDecideOrdinaryGreenFails checks that a green capture that failed or timed out at the commit ends the try, with a
// failure that names the check, its exit and its output, so the orchestrator decides the next try.
func TestDecideOrdinaryGreenFails(t *testing.T) {
	t.Parallel()
	green := store.TaskBuild{Stage: StageGreen, Base: decideBranch, Attempt: 1, Revision: ordinaryCommit}
	timedOut := endedCheck("green-check", ordinaryCommit, 0, "")
	timedOut.TimedOut = true
	for name, check := range map[string]*store.NodeCheck{
		"exit 1":    endedCheck("green-check", ordinaryCommit, 1, ordinaryFail),
		"timed out": timedOut,
	} {
		got := Decide(ordinaryView(green, check))
		if got.Kind != ActFail || !reflect.DeepEqual(got.Move, store.RungMove{}) || got.Park != "" {
			t.Errorf("%s: decision = %+v, want a fail for the orchestrator", name, got)
			continue
		}
		for _, want := range []string{"green capture", "green-check", ordinaryCommit} {
			if !strings.Contains(got.Reason, want) {
				t.Errorf("%s: failure %q lacks %q", name, got.Reason, want)
			}
		}
	}
	failed := Decide(ordinaryView(green, endedCheck("green-check", ordinaryCommit, 1, ordinaryFail)))
	if !strings.Contains(failed.Reason, "exited 1") || !strings.Contains(failed.Reason, "--- FAIL: TestGreeting") {
		t.Errorf("failure %q does not name exit 1 and the failing test", failed.Reason)
	}
	if expired := Decide(ordinaryView(green, timedOut)); !strings.Contains(expired.Reason, "timed out") {
		t.Errorf("failure %q does not say the capture timed out", expired.Reason)
	}
}

// TestDecideOrdinaryRepeats checks that a capture that failed in its environment, or did not run, the same way as an
// earlier run of its unit at the same commit parks the task for the planner, naming the earlier check, and that a lost
// check reruns free as a restart does.
func TestDecideOrdinaryRepeats(t *testing.T) {
	t.Parallel()
	red := store.TaskBuild{Stage: StageRed, Base: decideBranch, Rerun: 1}
	envExit := endedCheck("red-check-1", decideBranch, store.EnvironmentExit, "")
	envExit.Stderr = "no slot on the gate host"
	earlierExit := *envExit
	earlierExit.ID = "red-check-0"
	notRun := &store.NodeCheck{ID: "red-check-1", Revision: decideBranch, State: store.NodeEnded, NotRun: "no grant"}
	earlierNotRun := *notRun
	earlierNotRun.ID = "red-check-0"
	for name, view := range map[string]View{
		"environment exit": func() View {
			v := ordinaryView(red, envExit)
			v.ordinaryEarlier = []store.NodeCheck{earlierExit}
			return v
		}(),
		"not run": func() View {
			v := ordinaryView(red, notRun)
			v.ordinaryEarlier = []store.NodeCheck{earlierNotRun}
			return v
		}(),
	} {
		got := Decide(view)
		if got.Kind != ActPark || got.Next.Held != HeldParked || !strings.Contains(got.Reason, "red-check-0") {
			t.Errorf("%s: decision = %+v, want a park naming red-check-0", name, got)
		}
	}
	lost := &store.NodeCheck{ID: "red-check-1", Revision: decideBranch, State: store.NodeEnded,
		NotRun: store.LostAtRestart}
	if got := Decide(ordinaryView(red, lost)); got.Kind != ActFault || got.Next.Rerun != 2 {
		t.Errorf("lost check: decision = %+v, want a free rerun", got)
	}
}

// TestOrdinaryImplementNeedsBaseline checks that an ordinary task at implement whose red receipts at its base are not
// all read goes back to red before its implementer starts, and that one whose receipts are read starts it.
func TestOrdinaryImplementNeedsBaseline(t *testing.T) {
	t.Parallel()
	implement := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1}
	missing := ordinaryView(implement, nil)
	missing.ordinaryReds = []store.NodeCheck{{}}
	toRed := implement
	toRed.Stage = StageRed
	complete := ordinaryView(implement, nil)
	complete.ordinaryReds = []store.NodeCheck{*endedCheck("red-check", decideBranch, 1, ordinaryFail)}
	runDecideCases(t, Decide, []decideCase{
		{name: "no baseline receipt goes back to red", view: missing, want: Action{Kind: ActMove, Next: toRed}},
		{name: "a baseline receipt starts the implementer", view: complete, want: Action{Kind: ActSnapshot}},
	})
}

// TestOrdinaryWaitingForCheck checks that a running ordinary capture is the wake a quiet pass names.
func TestOrdinaryWaitingForCheck(t *testing.T) {
	t.Parallel()
	view := ordinaryView(store.TaskBuild{Stage: StageRed, Base: decideBranch},
		&store.NodeCheck{ID: "red-check", State: store.NodeRunning})
	if got := waitingFor(view, Action{Kind: ActNone}); got != "check red-check" {
		t.Errorf("waitingFor = %q, want check red-check", got)
	}
}

// TestOrdinaryBrief checks that the implementer's brief carries the engine's baseline
// receipt, the capture, and the test-first instruction, and names no gatherer or evidence judge.
func TestOrdinaryBrief(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{
		ID: decideEpic, Title: "Greeting CLI",
		Requirements: []store.ChangeRequirement{{ID: "R1", Text: "The CLI greets"}},
	}
	task := ordinaryTask(store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1})
	task.Requirements = []string{"R1"}
	task.Files = []string{"greeting.go", "greeting_test.go"}
	task.Gate = "check"
	reds := []store.NodeCheck{*endedCheck("red-check", decideBranch, 1, ordinaryFail)}
	brief := OrdinaryBrief(epic, task, gates.Gate{Name: "check", Argv: []string{"go", "test", "./..."}}, reds, "",
		PreviousAttempt{})
	for _, want := range []string{
		"Baseline receipt red-check at " + decideBranch + ": exit 1",
		"--- FAIL: TestGreeting",
		"Capture: /usr/bin/env go test -run '^TestGreeting$' .",
		"R1: The CLI greets",
		"test first",
		"Inspect the baseline receipt for the named failure before editing",
		"Reuse an applicable receipt",
		"confirm the intended failure before the fix",
		"Return your commit for the engine to measure",
		"Explain any additional runs",
		"The controller runs it after handoff.",
		"greeting.go",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
	for _, unwanted := range []string{"evidence judge", "evidence_capture", "gatherer", "then verify the fix"} {
		if strings.Contains(brief, unwanted) {
			t.Errorf("ordinary brief includes %q", unwanted)
		}
	}
}

func TestWriterVerificationGuidance(t *testing.T) {
	t.Parallel()
	gate := gates.Gate{Name: "check", Argv: []string{"verify", "--all"}}
	task := briefTask()
	task.Evidence.Capture = []string{"verify", "one"}
	for name, brief := range map[string]string{
		"ordinary": OrdinaryBrief(briefEpic(), task, gate, nil, "failed", PreviousAttempt{}),
		"other":    Brief(briefEpic(), task, gate, store.EvidenceRun{}, nil, nil, "failed"),
	} {
		for _, want := range []string{
			"verify --all", "Do not run the gate yourself", "focused tests", "targeted lint or preflight",
			"avoid duplicate broad suites", "before diagnosing", "command_result", "offset", "earlier output",
		} {
			if !strings.Contains(brief, want) {
				t.Errorf("%s brief lacks %q", name, want)
			}
		}
		if strings.Contains(brief, "scripts/in-devenv") {
			t.Errorf("%s brief prescribes a repository-specific runner", name)
		}
	}
}

func TestDecideOrdinaryRepeatedLaunchFailure(t *testing.T) {
	t.Parallel()
	launch := func(id, binary string) store.NodeCheck {
		return store.NodeCheck{
			ID:       id,
			Revision: decideBranch,
			State:    store.NodeEnded,
			NotRun:   "holder for session node-check-" + id + " ended before serving: fork/exec /node-check-worktrees/" + id + "/" + binary + ": no such file or directory",
		}
	}
	current := launch("29654050086f581fa0228c19de189c7c", "tool1")
	earlier := launch("2d9e6cb88fb190385ea642b6f7f61fac", "tool1")
	view := ordinaryView(store.TaskBuild{Stage: StageRed, Base: decideBranch, Rerun: 1}, &current)
	view.ordinaryEarlier = []store.NodeCheck{earlier}
	if got := Decide(
		view,
	); got.Kind != ActPark || !strings.Contains(got.Reason, current.NotRun) ||
		!strings.Contains(got.Reason, earlier.ID) {
		t.Errorf("same failure in a new checkout: %+v", got)
	}
	view.ordinaryEarlier[0] = launch(earlier.ID, "tool2")
	if got := Decide(view); got.Kind != ActMove {
		t.Errorf("different executable: %+v", got)
	}
	earlier.Revision = "other"
	view.ordinaryEarlier[0] = earlier
	if got := Decide(view); got.Kind != ActMove {
		t.Errorf("different commit: %+v", got)
	}
}
