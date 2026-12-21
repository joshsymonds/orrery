package build

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// decideBranch is the epic branch a task's red unit runs at.
const decideBranch = "epic/acme-epic"

// decideCandidate is the red candidate of an epic whose batch failed, which a fresh task starts at.
const decideCandidate = "candidate-commit"

// refsSnapshot is the refs snapshot an implementer's step was checked against.
const refsSnapshot = "refs-snapshot"

// decideCase is one decision: the view it is made of and the action it returns.
type decideCase struct {
	name string
	view View
	want Action
}

// runDecideCases runs each case through decide and compares the action it returns with the one the case wants.
func runDecideCases(t *testing.T, decide func(View) Action, cases []decideCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := decide(tc.view)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("decision = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestDecideHeld(t *testing.T) {
	t.Parallel()
	stopped := store.TaskBuild{
		Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 2, Step: "impl-step", Held: HeldStopped,
	}
	released := stopped
	released.Held = ""
	released.Rerun = 3
	parked := store.TaskBuild{
		Stage: StageGreen, Base: decideBranch, Attempt: 1, Rerun: 1, Held: HeldParked,
		Revision: "rev", RedRun: "red-run", NoVerdicts: withSeen("", "green-run", "green-key"),
		Decided: withSeen("", "T3-request-1", "decision-key"),
	}
	unparked := parked
	unparked.Held = ""
	unparked.Rerun = 2
	unparked.NoVerdicts, unparked.Decided = "", ""
	runDecideCases(t, Decide, []decideCase{
		{
			name: "stopped and running is released with a rerun",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: stopped}},
			want: Action{Kind: ActMove, Next: released},
		},
		{
			name: "stopped and paused waits",
			view: View{Epic: decideEpic, Paused: true, Task: store.ChangeTask{Seq: 3, Build: stopped}},
			want: Action{Kind: ActNone},
		},
		{
			name: "stopped and parked waits",
			view: View{Epic: decideEpic, Parked: true, Task: store.ChangeTask{Seq: 3, Build: stopped}},
			want: Action{Kind: ActNone},
		},
		{
			name: "parked and unparked is released with a rerun, no no verdicts and no decisions carried out",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: parked}},
			want: Action{Kind: ActMove, Next: unparked},
		},
		{
			name: "parked and parked waits",
			view: View{Epic: decideEpic, Parked: true, Task: store.ChangeTask{Seq: 3, Build: parked}},
			want: Action{Kind: ActNone},
		},
	})
}

func TestDecideFresh(t *testing.T) {
	t.Parallel()
	runDecideCases(t, Decide, []decideCase{
		{
			name: "a fresh task with a branch starts at red on the branch",
			view: View{Epic: decideEpic, Branch: decideBranch, Task: store.ChangeTask{Seq: 3}},
			want: Action{Kind: ActMove, Next: store.TaskBuild{Stage: StageRed, Base: decideBranch}},
		},
		{
			name: "a fresh task with a candidate starts at red on the candidate",
			view: View{
				Epic: decideEpic, Branch: decideBranch, Candidate: decideCandidate, Task: store.ChangeTask{Seq: 3},
			},
			want: Action{Kind: ActMove, Next: store.TaskBuild{Stage: StageRed, Base: decideCandidate}},
		},
		{
			name: "a task a fail_task climbed before it started starts at red on its rung and the branch",
			view: View{
				Epic: decideEpic, Branch: decideBranch,
				Task: store.ChangeTask{Seq: 3, Build: store.ClimbedBuild(store.TaskBuild{}, 2, "lost T1")},
			},
			want: Action{Kind: ActMove, Next: store.TaskBuild{
				Stage: StageRed, Attempt: 2, Base: decideBranch, Failure: "lost T1",
			}},
		},
		{
			name: "a fresh task with no branch waits",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3}},
			want: Action{Kind: ActNone},
		},
		{
			name: "a fresh task while paused waits",
			view: View{Epic: decideEpic, Paused: true, Branch: decideBranch, Task: store.ChangeTask{Seq: 3}},
			want: Action{Kind: ActNone},
		},
		{
			name: "a fresh task while parked waits",
			view: View{Epic: decideEpic, Parked: true, Branch: decideBranch, Task: store.ChangeTask{Seq: 3}},
			want: Action{Kind: ActNone},
		},
	})
}

// TestViewCandidate pins that a runner's view of a fresh task carries the epic's candidate, so Decide starts the task
// at it.
func TestViewCandidate(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{ID: decideEpic, Candidate: decideCandidate}
	view, err := New(Config{}).view(context.Background(), epic, store.ChangeTask{Seq: 3}, decideBranch)
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	if view.Candidate != decideCandidate {
		t.Fatalf("view Candidate = %q, want %q", view.Candidate, decideCandidate)
	}
	want := Action{Kind: ActMove, Next: store.TaskBuild{Stage: StageRed, Base: decideCandidate}}
	if got := Decide(view); !reflect.DeepEqual(got, want) {
		t.Fatalf("Decide = %+v, want %+v", got, want)
	}
}

func TestDecideRed(t *testing.T) {
	t.Parallel()
	ended := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	red := store.TaskBuild{Stage: StageRed, Base: decideBranch, Rerun: 1}
	silentRun := func(id string, exit int) *store.EvidenceRun {
		return &store.EvidenceRun{
			ID:          id,
			Phase:       StageRed,
			Revision:    decideBranch,
			Ended:       ended,
			Exit:        exit,
			JudgeReason: "judge wrote nothing",
		}
	}
	redView := View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: red}}
	earlierKey := runNoVerdictKey(redView, silentRun("red-run-1", 1))
	noVerdictOnce := red
	noVerdictOnce.Rerun = 2
	noVerdictOnce.NoVerdicts = withSeen("", "red-run", earlierKey)
	withVerdict := red
	withVerdict.NoVerdicts = withSeen("", "red-run-1", earlierKey)
	newCapture := withVerdict
	newCapture.Rerun = 2
	newCapture.NoVerdicts = withSeen(
		withVerdict.NoVerdicts,
		"red-run",
		runNoVerdictKey(redView, silentRun("red-run", 0)),
	)
	const repeated = "T3 red: the judge gave no verdict, ending as the judge of run red-run-1 did on a capture like " +
		"its: judge wrote nothing"
	passed := store.TaskBuild{Stage: StageImplement, Base: decideBranch, Attempt: 1, RedRun: "red-run"}
	runDecideCases(t, Decide, []decideCase{
		{
			name: "no run starts red at the base",
			view: View{Epic: decideEpic, Branch: decideBranch, Task: store.ChangeTask{Seq: 3, Build: red}},
			want: Action{
				Kind: ActStartRun, Phase: StageRed, Revision: decideBranch,
				ID: RunID(decideEpic, store.ChangeTask{Seq: 3}, StageRed, 0, 1),
			},
		},
		{
			name: "no run while paused waits",
			view: View{
				Epic:   decideEpic,
				Branch: decideBranch,
				Paused: true,
				Task:   store.ChangeTask{Seq: 3, Build: red},
			},
			want: Action{Kind: ActNone},
		},
		{
			name: "run not ended waits",
			view: View{
				Epic: decideEpic, Run: &store.EvidenceRun{ID: "red-run"},
				Task: store.ChangeTask{Seq: 3, Build: red},
			},
			want: Action{Kind: ActNone},
		},
		{
			name: "run not captured is a note and red moves on",
			view: View{Epic: decideEpic, Run: &store.EvidenceRun{
				ID: "red-run", Ended: ended, NotCaptured: "no log",
			}, Task: store.ChangeTask{Seq: 3, Build: red}},
			want: Action{
				Kind: ActMove, Next: passed,
				Notes: []string{"T3 red: not captured: no log"}, Tells: []string{"T3 red: not captured: no log"},
			},
		},
		{
			name: "a first no verdict reruns red with its key",
			view: View{Epic: decideEpic, Run: silentRun("red-run", 1), Task: store.ChangeTask{Seq: 3, Build: red}},
			want: Action{Kind: ActMove, Next: noVerdictOnce},
		},
		{
			name: "a no verdict on a new capture reruns red",
			view: View{
				Epic: decideEpic,
				Run:  silentRun("red-run", 0),
				Task: store.ChangeTask{Seq: 3, Build: withVerdict},
			},
			want: Action{Kind: ActMove, Next: newCapture},
		},
		{
			name: "a no verdict on a capture like an earlier one's is a note and red moves on",
			view: View{
				Epic: decideEpic,
				Run:  silentRun("red-run", 1),
				Task: store.ChangeTask{Seq: 3, Build: withVerdict},
			},
			want: Action{
				Kind: ActMove, Next: passed, Notes: []string{repeated}, Tells: []string{repeated},
			},
		},
		{
			name: "passed red moves to implement with the red run",
			view: View{Epic: decideEpic, Run: &store.EvidenceRun{
				ID: "red-run", Ended: ended, Verdict: "fails", Passed: true,
			}, Task: store.ChangeTask{Seq: 3, Build: red}},
			want: Action{Kind: ActMove, Next: passed},
		},
		{
			name: "red its judge found undetermined is a note with what was missing, and red moves on at once",
			view: View{Epic: decideEpic, Run: &store.EvidenceRun{
				ID: "red-run", Ended: ended, Verdict: evidence.VerdictUndetermined,
				JudgeReason: "the log shows no test; missing evidence: the output of TestMarker",
			}, Task: store.ChangeTask{Seq: 3, Build: red}},
			want: Action{
				Kind: ActMove, Next: passed,
				Notes: []string{"T3 red: the judge could not tell whether the conclusion holds at the base: " +
					"the log shows no test; missing evidence: the output of TestMarker"},
				Tells: []string{"T3 red: the judge could not tell whether the conclusion holds at the base: " +
					"the log shows no test; missing evidence: the output of TestMarker"},
			},
		},
		{
			name: "red whose conclusion holds at the base is a note and red moves on",
			view: View{Epic: decideEpic, Run: &store.EvidenceRun{
				ID: "red-run", Ended: ended, Verdict: "holds",
			}, Task: store.ChangeTask{Seq: 3, Build: red}},
			want: Action{
				Kind: ActMove, Next: passed,
				Notes: []string{"T3 red: the conclusion holds at the base (exit 0)"},
				Tells: []string{"T3 red: the conclusion holds at the base (exit 0)"},
			},
		},
	})
}

func TestDecideImplement(t *testing.T) {
	t.Parallel()
	implement := store.TaskBuild{
		Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 1, Step: "impl-step",
		RedRun: "red-run", NoVerdicts: withSeen("", "impl-step-0", "earlier-key"),
	}
	snapped := implement
	snapped.Refs = refsSnapshot
	secondAttempt := implement
	secondAttempt.Attempt = 2
	unverdicted := implement
	unverdicted.NoVerdicts = ""
	decidedThrice := implement
	decidedThrice.Decisions = 3
	orchestrating := implement
	orchestrating.Stage = StageOrchestrate
	orchestrating.NoVerdicts = ""
	orchestratingAgain := decidedThrice
	orchestratingAgain.Stage = StageOrchestrate
	orchestratingAgain.NoVerdicts = ""
	// implementStep is the implementer's step as ended: its end, status, kept return and reason.
	implementStep := func(end, status, result, reason string) *store.StepRow {
		return &store.StepRow{ID: "impl-step", End: end, Status: status, Result: result, Reason: reason}
	}
	stepID := StepID(decideEpic, 3, StageImplement, 1, 1, 0, 0)
	unreadable := View{
		Epic: decideEpic, Step: implementStep("done", "", "not json", ""),
		Task: store.ChangeTask{Seq: 3, Build: unverdicted},
	}
	const doneCommit = `{"status":"done","summary":"built it","commit":"abc123"}`
	const doneNoCommit = `{"status":"done","summary":"built it"}`
	const parkingMove = "T3 implementer moved refs/heads/main (old to new)"
	runDecideCases(t, Decide, []decideCase{
		{
			name: "no step while paused waits",
			view: View{Epic: decideEpic, Paused: true, Task: store.ChangeTask{Seq: 3, Build: implement}},
			want: Action{Kind: ActNone},
		},
		{
			name: "no step without refs takes the refs snapshot",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: implement}},
			want: Action{Kind: ActSnapshot},
		},
		{
			name: "no step with refs starts the implementer",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: snapped}},
			want: Action{Kind: ActStartStep, Unit: StageImplement, ID: stepID},
		},
		{
			name: "open step waits",
			view: View{
				Epic: decideEpic, Step: implementStep("", "", "", ""),
				Task: store.ChangeTask{Seq: 3, Build: snapped},
			},
			want: Action{Kind: ActNone},
		},
		{
			name: "ended with a parking move reports it and clears the refs",
			view: View{
				Epic: decideEpic, Step: implementStep("done", "", doneCommit, ""),
				RefMoves: []RefMove{{Ref: "refs/heads/main", From: "old", To: "new", Parks: true}},
				Task:     store.ChangeTask{Seq: 3, Build: snapped},
			},
			want: Action{Kind: ActRefs, Next: implement, Reason: parkingMove},
		},
		{
			name: "ended with a non-parking move tells it",
			view: View{
				Epic: decideEpic, Step: implementStep("done", "", doneCommit, ""),
				RefMoves: []RefMove{{Ref: "refs/remotes/origin/main", From: "old", To: "new"}},
				Task:     store.ChangeTask{Seq: 3, Build: snapped},
			},
			want: Action{
				Kind: ActRefs, Next: implement,
				Tells: []string{"T3 implementer moved refs/remotes/origin/main (old to new)"},
			},
		},
		{
			name: "ended with a parking and a non-parking move parks on the first and tells the other",
			view: View{
				Epic: decideEpic, Step: implementStep("done", "", doneCommit, ""),
				RefMoves: []RefMove{
					{Ref: "refs/heads/main", From: "old", To: "new", Parks: true},
					{Ref: "refs/remotes/origin/main", From: "a", To: "b"},
					{Ref: "refs/heads/other", From: "c", To: "d", Parks: true},
				},
				Task: store.ChangeTask{Seq: 3, Build: snapped},
			},
			want: Action{
				Kind: ActRefs, Next: implement, Reason: parkingMove,
				Tells: []string{"T3 implementer moved refs/remotes/origin/main (a to b)"},
			},
		},
		{
			name: "ended with no ref moves clears the refs",
			view: View{
				Epic: decideEpic, Step: implementStep("done", "", doneCommit, ""),
				Task: store.ChangeTask{Seq: 3, Build: snapped},
			},
			want: Action{Kind: ActRefs, Next: implement},
		},
		{
			name: "done with a commit guards the commit before green at the commit",
			view: View{
				Epic: decideEpic, Head: "head-sha", Step: implementStep("done", "", doneCommit, ""),
				Task: store.ChangeTask{Seq: 3, Build: implement},
			},
			want: Action{Kind: ActGuard, Next: store.TaskBuild{
				Stage: StageGreen, Base: decideBranch, Attempt: 1, RedRun: "red-run", Revision: "abc123",
			}},
		},
		{
			name: "done without a commit guards the head before green at the head",
			view: View{
				Epic: decideEpic, Head: "head-sha", Step: implementStep("done", "", doneNoCommit, ""),
				Task: store.ChangeTask{Seq: 3, Build: implement},
			},
			want: Action{Kind: ActGuard, Next: store.TaskBuild{
				Stage: StageGreen, Base: decideBranch, Attempt: 1, RedRun: "red-run", Revision: "head-sha",
			}},
		},
		{
			name: "done with no readable return gives no verdict and reruns, keeping its key",
			view: unreadable,
			want: Action{Kind: ActMove, Next: store.TaskBuild{
				Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 2, Step: "impl-step", RedRun: "red-run",
				NoVerdicts: withSeen("", "impl-step", implementerNoVerdictKey(unreadable)),
			}},
		},
		{
			name: "returned after three orchestrator decisions moves to orchestrate for a fourth",
			view: View{
				Epic: decideEpic,
				Step: implementStep(
					"returned", "needs_context", `{"status":"needs_context","summary":"the spec is short"}`, "",
				),
				Task: store.ChangeTask{Seq: 3, Build: decidedThrice},
			},
			want: Action{Kind: ActMove, Next: orchestratingAgain},
		},
		{
			name: "returned moves to orchestrate keeping the implementer's step",
			view: View{
				Epic: decideEpic,
				Step: implementStep(
					"returned", "needs_context", `{"status":"needs_context","summary":"the spec is short"}`, "",
				),
				Task: store.ChangeTask{Seq: 3, Build: implement},
			},
			want: Action{Kind: ActMove, Next: orchestrating},
		},
		{
			name: "stopped pauses with the build held stopped",
			view: View{
				Epic: decideEpic,
				Step: implementStep("stopped", "", "", ""),
				Task: store.ChangeTask{Seq: 3, Build: implement},
			},
			want: Action{Kind: ActPause, Next: store.TaskBuild{
				Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 1, Step: "impl-step",
				RedRun: "red-run", Held: HeldStopped, NoVerdicts: implement.NoVerdicts,
			}},
		},
		{
			name: "engine restart reruns the implementer",
			view: View{
				Epic: decideEpic, Step: implementStep("engine_restarted", "", "", ""),
				Task: store.ChangeTask{Seq: 3, Build: implement},
			},
			want: restartedRerun(store.TaskBuild{
				Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 2, Step: "impl-step",
				RedRun: "red-run", NoVerdicts: implement.NoVerdicts,
			}),
		},
		{
			name: "checks failed on the first attempt moves to a second",
			view: View{
				Epic: decideEpic, Step: implementStep("checks_failed", "", "", "gate: lint failed"),
				Task: store.ChangeTask{Seq: 3, Build: implement},
			},
			want: Action{Kind: ActFail, Reason: "checks_failed: gate: lint failed"},
		},
		{
			name: "checks failed on the second attempt fails",
			view: View{
				Epic: decideEpic, Step: implementStep("checks_failed", "", "", "gate: lint failed"),
				Task: store.ChangeTask{Seq: 3, Build: secondAttempt},
			},
			want: Action{Kind: ActFail, Reason: "checks_failed: gate: lint failed"},
		},
		{
			name: "overtime on the first attempt moves to a second",
			view: View{
				Epic: decideEpic, Step: implementStep("overtime", "", "", "wall time limit reached"),
				Task: store.ChangeTask{Seq: 3, Build: implement},
			},
			want: Action{Kind: ActFail, Reason: "overtime: wall time limit reached"},
		},
	})
}

func TestDecideStages(t *testing.T) {
	t.Parallel()
	runDecideCases(t, Decide, []decideCase{
		{
			name: "green with no run starts green at the revision",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: store.TaskBuild{
				Stage: StageGreen, Base: decideBranch, Attempt: 1, Revision: "rev",
			}}},
			want: Action{
				Kind:     ActStartRun,
				Phase:    StageGreen,
				Revision: "rev",
				ID:       RunID(decideEpic, store.ChangeTask{Seq: 3}, StageGreen, 1, 0),
			},
		},
		{
			name: "review with no step starts the first gate's review",
			view: View{
				Epic:        decideEpic,
				ReviewGates: []string{"lint"},
				Task: store.ChangeTask{Seq: 3, Build: store.TaskBuild{
					Stage: StageReview, Base: decideBranch, Attempt: 1, Revision: "rev",
				}},
			},
			want: Action{Kind: ActStartStep, Unit: StageReview, ID: StepID(decideEpic, 3, StageReview, 1, 0, 0, 0)},
		},
		{
			name: "verify with no step starts the first finding's verifier",
			view: View{Epic: decideEpic, Task: store.ChangeTask{
				Seq: 3,
				Build: store.TaskBuild{
					Stage: StageVerify, Base: decideBranch, Attempt: 1, Revision: "rev", GreenRun: "green-run",
				},
				Reviews: verifyReviews(1, "", ""),
			}},
			want: Action{Kind: ActStartStep, Unit: StageVerify, ID: StepID(decideEpic, 3, StageVerify, 1, 0, 0, 0)},
		},
	})
}

func TestChangePauseDoesNotPauseAgainAfterResume(t *testing.T) {
	t.Parallel()
	view := View{
		Task: store.ChangeTask{Build: store.TaskBuild{Stage: StageImplement, Attempt: 1}},
		Step: &store.StepRow{End: "stopped", Reason: "stopped by Change pause"},
	}
	got := Decide(view)
	if got.Kind != ActMove || got.Next.Held != HeldStopped {
		t.Fatalf("stop from pause replayed as another pause: %+v", got)
	}
	view.Task.Build = got.Next
	view.Paused = true
	if got = Decide(view); got.Kind != ActNone {
		t.Fatal("lost owner hold", got)
	}
	view.Paused = false
	if got = Decide(view); got.Kind != ActMove || got.Next.Rerun != 1 || got.Next.Held != "" {
		t.Fatal("lost resume", got)
	}
	view.Task.Build.Held, view.Step.Reason = "", ""
	if got = Decide(view); got.Kind != ActPause {
		t.Fatal("ignored independent stop", got)
	}
}
