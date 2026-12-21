package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// watchEvidenceRun returns a stepRun configured by cfg that reads the clock and makes its monitor calls on haiku.
func watchEvidenceRun(clock *watchLoopClock, haiku haikuCaller, cfg stepRunConfig) *stepRun {
	cfg.now = clock.now
	cfg.haiku = haiku
	cfg.host = hostexec.NewLocal()
	cfg.modelLimit = watchLoopModelLimit
	return newStepRun(cfg)
}

// watchEvidenceCall makes one monitor call of r for a periodic trip, asserts that the monitor gave progressing with the
// canned doing line, and returns the input the monitor was given.
func watchEvidenceCall(t *testing.T, r *stepRun, haiku *watchLoopHaiku) string {
	t.Helper()
	trip := watchTrip{Kind: watchTripPeriodic, Why: "Five minutes of turn time have passed since the last check."}
	verdict, doing, err := r.watchMonitor(t.Context(), trip)
	if err != nil {
		t.Fatalf("watchMonitor: %v", err)
	}
	if verdict != watchVerdictProgressing || doing != watchLoopDoing {
		t.Fatalf("watchMonitor = (%q, %q), want (%q, %q)", verdict, doing, watchVerdictProgressing, watchLoopDoing)
	}
	inputs := haiku.recordedInputs()
	return inputs[len(inputs)-1]
}

// watchEvidenceProgressing is a monitor that gives progressing with the canned doing line on each of its calls.
func watchEvidenceProgressing(calls int) *watchLoopHaiku {
	replies := make([]watchLoopReply, calls)
	for i := range replies {
		replies[i] = watchLoopVerdict(watchVerdictProgressing, watchLoopDoing)
	}
	return &watchLoopHaiku{replies: replies}
}

// watchEvidenceOpen opens the main-conversation tool call id, a Bash call with input, at d, as the session reports it.
func watchEvidenceOpen(w *stepWatch, d time.Duration, id, input string) {
	w.event(watchAt(d), session.ToolCallStarted{ToolUseID: id, Name: "Bash"})
	w.event(watchAt(d), session.Block{
		Kind: session.BlockToolCall, ToolUseID: id, Name: "Bash", Input: json.RawMessage(input),
	})
}

// watchEvidenceClose ends the main-conversation tool call id at d with its tool result, which is an error when isError.
func watchEvidenceClose(w *stepWatch, d time.Duration, id string, isError bool) {
	w.event(watchAt(d), session.Block{Kind: session.BlockToolResult, Role: "user", ToolUseID: id, IsError: isError})
}

// The monitor is told the step's wall time since its run started, on the run's clock.
func TestStepMonitorWatchEvidenceWallTime(t *testing.T) {
	t.Parallel()
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(1)
	r := watchEvidenceRun(clock, haiku, stepRunConfig{})
	clock.set(12*time.Minute + 3*time.Second)
	input := watchEvidenceCall(t, r, haiku)
	watchLoopWantContains(t, input, "<wall_time>\nWall time since the step started: 12m3s.\n</wall_time>")
}

// The monitor is told the commits a writing step made since the commit it started at, oldest first, and the diff stat
// from that commit to its worktree, uncommitted changes included.
func TestStepMonitorWatchEvidenceCommitsAndDiffStat(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	start := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	stepGitTestCommit(t, repo, map[string]string{"a.txt": "one\ntwo\nthree\n"})
	stepGitTestCommit(t, repo, map[string]string{"README": "base\nmore\n"})
	stepGitTestWrite(t, repo, "README", "base\nmore\nlast\n")
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(1)
	r := watchEvidenceRun(clock, haiku, stepRunConfig{writing: true, dir: repo, start: start})
	clock.set(time.Minute)
	input := watchEvidenceCall(t, r, haiku)
	watchLoopWantContains(t, input,
		"<work_since_start>\n2 commits since the step started, oldest first:\n",
		"Diff stat since the step started, uncommitted changes included:\n",
		"a.txt",
		"README",
		"2 files changed, 5 insertions(+)",
	)
}

// A git error in reading the work is the text of its part, and the monitor call still gives its verdict.
func TestStepMonitorWatchEvidenceGitErrorIsTheText(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(1)
	r := watchEvidenceRun(clock, haiku, stepRunConfig{writing: true, dir: repo, start: "nosuchrev"})
	clock.set(time.Minute)
	input := watchEvidenceCall(t, r, haiku)
	watchLoopWantContains(t, input, "<work_since_start>\nThe commits since the step started could not be read: git in ")
}

// A read-only step, or one with no worktree, says the step has no worktree.
func TestStepMonitorWatchEvidenceNoWorktree(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		cfg  stepRunConfig
	}{
		{name: "read-only", cfg: stepRunConfig{writing: false, dir: "/work/readonly"}},
		{name: "writing with no worktree", cfg: stepRunConfig{writing: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := &watchLoopClock{at: watchEpoch()}
			haiku := watchEvidenceProgressing(1)
			r := watchEvidenceRun(clock, haiku, tc.cfg)
			clock.set(time.Minute)
			input := watchEvidenceCall(t, r, haiku)
			watchLoopWantContains(t, input, "<work_since_start>\nNo writing diff is available.\n</work_since_start>")
		})
	}
}

// Each earlier verdict is shown with its trip, its verdict and the doing line it carried.
func TestStepMonitorWatchEvidenceEarlierVerdictsKeepTheirDoing(t *testing.T) {
	t.Parallel()
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(1)
	r := watchEvidenceRun(clock, haiku, stepRunConfig{})
	r.watch.event(watchAt(0), session.Started{})
	trip, ok := r.watch.due(watchAt(5 * time.Minute))
	if !ok {
		t.Fatal("no trip due at 5m")
	}
	r.watch.apply(watchAt(5*time.Minute), trip, watchVerdictProgressing, "running the grep")
	clock.set(6 * time.Minute)
	input := watchEvidenceCall(t, r, haiku)
	watchLoopWantContains(t, input, "<earlier_verdicts>\n1 verdicts on this step: 1 progressing.\n"+
		"1m0s ago: a periodic trip judged progressing; it was doing \"running the grep\".\n</earlier_verdicts>")
}

// The monitor is told each main-conversation tool call that ran past two minutes, with its input, its duration and how
// it ended: a call that succeeded, failed, was interrupted by its turn's end, or is still running. A shorter call is not
// told.
func TestStepMonitorWatchEvidenceLongToolCalls(t *testing.T) {
	t.Parallel()
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(1)
	r := watchEvidenceRun(clock, haiku, stepRunConfig{})
	w := r.watch
	w.event(watchAt(0), session.Started{})
	watchEvidenceOpen(w, 0, "a", `{"command":"go test ./..."}`)
	watchEvidenceClose(w, 3*time.Minute, "a", false)
	watchEvidenceOpen(w, 3*time.Minute, "b", `{"command":"ls"}`)
	watchEvidenceClose(w, 3*time.Minute+30*time.Second, "b", false)
	watchEvidenceOpen(w, 4*time.Minute, "c", `{"command":"make"}`)
	watchEvidenceClose(w, 6*time.Minute+30*time.Second, "c", true)
	watchEvidenceOpen(w, 7*time.Minute, "d", `{"command":"sleep 900"}`)
	w.event(watchAt(12*time.Minute), session.TurnEnded{})
	w.event(watchAt(12*time.Minute), session.Started{})
	watchEvidenceOpen(w, 13*time.Minute, "e", `{"command":"make integration"}`)
	clock.set(20 * time.Minute)
	input := watchEvidenceCall(t, r, haiku)
	watchLoopWantContains(t, input, "<long_tool_calls>\n"+
		`call Bash: {"command":"go test ./..."} ran 3m0s: succeeded.`+"\n"+
		`call Bash: {"command":"make"} ran 2m30s: failed.`+"\n"+
		`call Bash: {"command":"sleep 900"} ran 5m0s: interrupted.`+"\n"+
		`call Bash: {"command":"make integration"} has run 7m0s: still running.`+"\n"+
		"</long_tool_calls>")
}

// A tool call's input is cut to watchCutBytes in the line the monitor is told.
func TestStepMonitorWatchEvidenceLongToolCallInputIsCut(t *testing.T) {
	t.Parallel()
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(1)
	r := watchEvidenceRun(clock, haiku, stepRunConfig{})
	w := r.watch
	w.event(watchAt(0), session.Started{})
	long := `{"command":"` + strings.Repeat("x", 400) + `"}`
	watchEvidenceOpen(w, 0, "a", long)
	watchEvidenceClose(w, 3*time.Minute, "a", false)
	clock.set(3 * time.Minute)
	input := watchEvidenceCall(t, r, haiku)
	watchLoopWantContains(t, input, "call Bash: "+long[:watchCutBytes]+" ran 3m0s: succeeded.")
	if strings.Contains(input, long) {
		t.Fatal("the input tells the whole of a call's input, which is cut to watchCutBytes")
	}
}

// A step with no tool call past two minutes has one line that says so.
func TestStepMonitorWatchEvidenceNoLongToolCall(t *testing.T) {
	t.Parallel()
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(1)
	r := watchEvidenceRun(clock, haiku, stepRunConfig{})
	w := r.watch
	w.event(watchAt(0), session.Started{})
	watchEvidenceOpen(w, 0, "a", `{"command":"ls"}`)
	watchEvidenceClose(w, time.Minute, "a", false)
	clock.set(time.Minute)
	input := watchEvidenceCall(t, r, haiku)
	watchLoopWantContains(t, input,
		"<long_tool_calls>\nNo main-conversation tool call has run past 2m0s.\n</long_tool_calls>")
}

// The monitor is told the rulings the escalation hook gives for the step, one per line, and the hook is asked at each
// monitor call.
func TestStepMonitorWatchEvidenceRulingsAreAskedEachCall(t *testing.T) {
	t.Parallel()
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(2)
	asked := 0
	escalation := func(context.Context) (StepEscalation, error) {
		asked++
		return StepEscalation{Rulings: []string{"ruling one", "ruling two"}}, nil
	}
	r := watchEvidenceRun(clock, haiku, stepRunConfig{escalation: escalation})
	clock.set(time.Minute)
	input := watchEvidenceCall(t, r, haiku)
	watchLoopWantContains(t, input, "<rulings>\nruling one\nruling two\n</rulings>")
	watchEvidenceCall(t, r, haiku)
	if asked != 2 {
		t.Fatalf("escalation asked %d times over two monitor calls, want 2", asked)
	}
}

// A step whose escalation gives no rulings, or has no escalation at all, has a rulings line that says so.
func TestStepMonitorWatchEvidenceRulingsNoneGiven(t *testing.T) {
	t.Parallel()
	none := "<rulings>\nNo rulings have been given on this step's task.\n</rulings>"
	for _, tc := range []struct {
		name       string
		escalation func(context.Context) (StepEscalation, error)
	}{
		{name: "no escalation"},
		{name: "escalation with no rulings", escalation: func(context.Context) (StepEscalation, error) {
			return StepEscalation{Offered: true}, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := &watchLoopClock{at: watchEpoch()}
			haiku := watchEvidenceProgressing(1)
			r := watchEvidenceRun(clock, haiku, stepRunConfig{escalation: tc.escalation})
			clock.set(time.Minute)
			watchLoopWantContains(t, watchEvidenceCall(t, r, haiku), none)
		})
	}
}

// A failed escalation call is the text of the rulings part, and the monitor call still gives its verdict.
func TestStepMonitorWatchEvidenceRulingsErrorIsTheText(t *testing.T) {
	t.Parallel()
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(1)
	escalation := func(context.Context) (StepEscalation, error) {
		return StepEscalation{}, errors.New("rulings store unreachable")
	}
	r := watchEvidenceRun(clock, haiku, stepRunConfig{escalation: escalation})
	clock.set(time.Minute)
	watchLoopWantContains(t, watchEvidenceCall(t, r, haiku),
		"<rulings>\nThe rulings on this step's task could not be read: rulings store unreachable\n</rulings>")
}

// The rulings are asked of the Steps' Escalation with the step's epic, task label and id, in the order StepsConfig gives
// them. A Steps with no Escalation asks nothing, so its step's escalation is nil.
func TestStepMonitorWatchEvidenceRulingsAskedWithTheStep(t *testing.T) {
	t.Parallel()
	var epic, task, step string
	s := &Steps{escalation: func(_ context.Context, e, tk, id string) (StepEscalation, error) {
		epic, task, step = e, tk, id
		return StepEscalation{Rulings: []string{"ruling"}}, nil
	}}
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(1)
	r := watchEvidenceRun(clock, haiku, stepRunConfig{escalation: s.escalationOf("step-7", "epic-a", "task-b")})
	clock.set(time.Minute)
	watchLoopWantContains(t, watchEvidenceCall(t, r, haiku), "<rulings>\nruling\n</rulings>")
	if epic != "epic-a" || task != "task-b" || step != "step-7" {
		t.Fatalf("escalation asked with epic %q, task %q, step %q; want epic-a, task-b, step-7", epic, task, step)
	}
	if (&Steps{}).escalationOf("step-7", "epic-a", "task-b") != nil {
		t.Fatal("a Steps with no Escalation gives its steps an escalation, want none")
	}
}
