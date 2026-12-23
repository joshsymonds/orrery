package enginehost

import (
	"strings"
	"testing"
	"time"
)

// callEpoch is the clock reading the call tracker tests start at. Every time in them is invented from it.
func callEpoch() time.Time { return time.Date(2026, time.December, 8, 9, 0, 0, 0, time.UTC) }

// callAt is the reading d after callEpoch.
func callAt(d time.Duration) time.Time { return callEpoch().Add(d) }

func TestCallTrackerBlockedTimeAndLongestCall(t *testing.T) {
	tracker := newCallTracker(callEpoch())
	tracker.start(callAt(0), callStart("bash", implementerBashTool))
	tracker.input(callAt(0), "bash", "", `{"command":"go test ./...","description":"run the tests"}`)
	if _, ok := tracker.finish(callAt(7*time.Minute), "bash", "", false); !ok {
		t.Fatal("the Bash call did not end")
	}
	tracker.start(callAt(7*time.Minute), callStart("read", "Read"))
	tracker.input(callAt(7*time.Minute), "read", "", `{"file_path":"/x/y.go"}`)
	if _, ok := tracker.finish(callAt(8*time.Minute), "read", "", false); !ok {
		t.Fatal("the Read call did not end")
	}
	turn, ok := tracker.endTurn(callAt(8 * time.Minute))
	if !ok {
		t.Fatal("the turn had main-conversation calls, but reported none")
	}
	if turn.blocked != 480*time.Second {
		t.Errorf("blocked = %s, want 8m0s: the 7-minute Bash call and the 1-minute Read run one after the other",
			turn.blocked)
	}
	longest := turn.longest
	if longest.id != "bash" || longest.tool != implementerBashTool {
		t.Errorf("longest call = %q (%s), want the Bash call", longest.id, longest.tool)
	}
	if longest.label != "go test ./..." {
		t.Errorf("longest label = %q, want the Bash command", longest.label)
	}
	if longest.counted != 420*time.Second {
		t.Errorf("longest counted = %s, want 7m0s", longest.counted)
	}
	if longest.end != watchToolSucceeded {
		t.Errorf("longest end = %q, want %q", longest.end, watchToolSucceeded)
	}
}

func TestCallTrackerCallsOpenTogetherCountOnce(t *testing.T) {
	tracker := newCallTracker(callEpoch())
	tracker.start(callAt(0), callStart("a", implementerBashTool))
	tracker.start(callAt(0), callStart("b", "Read"))
	tracker.finish(callAt(3*time.Minute), "a", "", false)
	tracker.finish(callAt(3*time.Minute), "b", "", false)
	turn, ok := tracker.endTurn(callAt(3 * time.Minute))
	if !ok {
		t.Fatal("the turn had main-conversation calls, but reported none")
	}
	if turn.blocked != 180*time.Second {
		t.Errorf("blocked = %s, want 3m0s: two calls open over the same 3 minutes count once", turn.blocked)
	}
}

func TestCallTrackerSubAgentCallAddsNothing(t *testing.T) {
	tracker := newCallTracker(callEpoch())
	tracker.start(callAt(0), callStart("main", "Read"))
	tracker.start(callAt(0), subCallStart("main", "sub", "Read"))
	tracker.input(callAt(0), "sub", "main", `{"file_path":"x"}`)
	if _, ok := tracker.finish(callAt(time.Minute), "main", "", false); !ok {
		t.Fatal("the main call did not end")
	}
	if _, ok := tracker.finish(callAt(3*time.Minute), "sub", "main", false); ok {
		t.Error("a sub-agent call ended as a main-conversation call")
	}
	turn, ok := tracker.endTurn(callAt(3 * time.Minute))
	if !ok {
		t.Fatal("the turn had a main-conversation call, but reported none")
	}
	if turn.blocked != time.Minute {
		t.Errorf("blocked = %s, want 1m0s: the sub-agent's 3 minutes must not count", turn.blocked)
	}
	if turn.longest.id != "main" {
		t.Errorf("longest call = %q, want the main call", turn.longest.id)
	}
}

func TestCallTrackerCallOpenAtTurnEndIsInterrupted(t *testing.T) {
	tracker := newCallTracker(callEpoch())
	tracker.start(callAt(0), callStart("a", implementerBashTool))
	tracker.input(callAt(0), "a", "", `{"command":"sleep 999"}`)
	turn, ok := tracker.endTurn(callAt(4 * time.Minute))
	if !ok {
		t.Fatal("the turn had a main-conversation call, but reported none")
	}
	if turn.longest.end != watchToolInterrupted {
		t.Errorf("longest end = %q, want %q", turn.longest.end, watchToolInterrupted)
	}
	if turn.longest.counted != 240*time.Second {
		t.Errorf("longest counted = %s, want 4m0s: it ran until the turn ended", turn.longest.counted)
	}
	if len(turn.interrupted) != 1 || turn.interrupted[0].id != "a" {
		t.Errorf("interrupted = %v, want the one open call", turn.interrupted)
	}
}

func TestCallTrackerFailedResultEndsFailed(t *testing.T) {
	tracker := newCallTracker(callEpoch())
	tracker.start(callAt(0), callStart("a", implementerBashTool))
	tracker.input(callAt(0), "a", "", `{"command":"make"}`)
	run, ok := tracker.finish(callAt(90*time.Second), "a", "", true)
	if !ok {
		t.Fatal("the Bash call did not end")
	}
	if run.end != watchToolFailed {
		t.Errorf("end = %q, want %q for an IsError result", run.end, watchToolFailed)
	}
	turn, ok := tracker.endTurn(callAt(90 * time.Second))
	if !ok {
		t.Fatal("the turn had a main-conversation call, but reported none")
	}
	if turn.longest.label != "make" || turn.longest.counted != 90*time.Second {
		t.Errorf("longest = %q for %s, want %q for 1m30s", turn.longest.label, turn.longest.counted, "make")
	}
}

func TestCallTrackerPausedTimeIsNeitherBlockedNorCounted(t *testing.T) {
	tracker := newCallTracker(callEpoch())
	tracker.start(callAt(0), callStart("a", implementerBashTool))
	tracker.pause(callAt(0), "a")
	tracker.resume(callAt(10*time.Minute), "a")
	tracker.finish(callAt(12*time.Minute), "a", "", false)
	turn, ok := tracker.endTurn(callAt(12 * time.Minute))
	if !ok {
		t.Fatal("the turn had a main-conversation call, but reported none")
	}
	if turn.blocked != 120*time.Second {
		t.Errorf("blocked = %s, want 2m0s: the 10 paused minutes are not blocked", turn.blocked)
	}
	if turn.longest.counted != 120*time.Second {
		t.Errorf("counted = %s, want 2m0s: a resumed call counts on from the resume", turn.longest.counted)
	}
}

func TestCallTrackerCallPausedForItsWholeLifeCountsNothing(t *testing.T) {
	tracker := newCallTracker(callEpoch())
	tracker.start(callAt(0), callStart("a", implementerBashTool))
	tracker.pause(callAt(0), "a")
	tracker.finish(callAt(5*time.Minute), "a", "", false)
	turn, ok := tracker.endTurn(callAt(5 * time.Minute))
	if !ok {
		t.Fatal("the turn had a main-conversation call, but reported none")
	}
	if turn.blocked != 0 {
		t.Errorf("blocked = %s, want 0: no open call was unpaused", turn.blocked)
	}
	if turn.longest.counted != 0 {
		t.Errorf("counted = %s, want 0 for a call paused its whole life", turn.longest.counted)
	}
}

func TestCallTrackerReportsCountedTimeAndPause(t *testing.T) {
	tracker := newCallTracker(callEpoch())
	tracker.start(callAt(0), callStart("a", implementerBashTool))
	if counted, paused, ok := tracker.counted(callAt(time.Minute), "a"); !ok || paused || counted != time.Minute {
		t.Errorf("running at 1m: counted %s, paused %v, open %v, want 1m0s, not paused, open", counted, paused, ok)
	}
	tracker.pause(callAt(time.Minute), "a")
	if counted, paused, ok := tracker.counted(callAt(5*time.Minute), "a"); !ok || !paused || counted != time.Minute {
		t.Errorf("paused at 5m: counted %s, paused %v, open %v, want 1m0s, paused, open", counted, paused, ok)
	}
	tracker.resume(callAt(5*time.Minute), "a")
	if counted, paused, ok := tracker.counted(callAt(6*time.Minute), "a"); !ok || paused || counted != 2*time.Minute {
		t.Errorf("resumed at 6m: counted %s, paused %v, open %v, want 2m0s, not paused, open", counted, paused, ok)
	}
	if _, _, ok := tracker.counted(callAt(6*time.Minute), "missing"); ok {
		t.Error("a call that is not open reported a counted time")
	}
}

func TestCallTrackerTurnWithNoCallReturnsNone(t *testing.T) {
	tracker := newCallTracker(callEpoch())
	turn, ok := tracker.endTurn(callAt(3 * time.Minute))
	if ok {
		t.Error("a turn with no main-conversation call reported a turn")
	}
	if turn.blocked != 0 || turn.longest.id != "" || len(turn.interrupted) != 0 {
		t.Errorf("turn = %+v, want none", turn)
	}
}

func TestCallTrackerCallOpenedAtStoredStartCountsFromIt(t *testing.T) {
	tracker := newCallTracker(callEpoch())
	tracker.startAt(callAt(2*time.Minute), callAt(0), callStart("a", implementerBashTool))
	if counted, _, ok := tracker.counted(callAt(2*time.Minute), "a"); !ok || counted != 2*time.Minute {
		t.Errorf("counted at 2m = %s, open %v, want 2m0s from the stored start", counted, ok)
	}
	tracker.finish(callAt(5*time.Minute), "a", "", false)
	turn, ok := tracker.endTurn(callAt(5 * time.Minute))
	if !ok {
		t.Fatal("the turn had a main-conversation call, but reported none")
	}
	if !turn.longest.start.Equal(callAt(0)) {
		t.Errorf("start = %s, want the stored start %s", turn.longest.start, callAt(0))
	}
	if turn.longest.counted != 5*time.Minute {
		t.Errorf("counted = %s, want 5m0s from the stored start", turn.longest.counted)
	}
}

func TestCallTrackerLabelFollowsCommandDescriptionOrInput(t *testing.T) {
	long := strings.Repeat("x", 400)
	cases := []struct {
		name  string
		tool  string
		input string
		want  string
	}{
		{"bash command beats description", implementerBashTool, `{"command":"make","description":"build"}`, "make"},
		{"bash description when no command", implementerBashTool, `{"description":"run the tests"}`, "run the tests"},
		{"bash whole input when neither", implementerBashTool, `{"timeout":5}`, `{"timeout":5}`},
		{"other tool description", "Read", `{"file_path":"a.go","description":"read a"}`, "read a"},
		{"other tool whole input", "Read", `{"file_path":"a.go"}`, `{"file_path":"a.go"}`},
		{"command cut to watchCutBytes", implementerBashTool, `{"command":"` + long + `"}`, long[:watchCutBytes]},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tracker := newCallTracker(callEpoch())
			tracker.start(callAt(0), callStart("a", tc.tool))
			tracker.input(callAt(0), "a", "", tc.input)
			tracker.finish(callAt(time.Minute), "a", "", false)
			turn, ok := tracker.endTurn(callAt(time.Minute))
			if !ok {
				t.Fatal("the turn had a main-conversation call, but reported none")
			}
			if turn.longest.label != tc.want {
				t.Errorf("label = %q, want %q", turn.longest.label, tc.want)
			}
		})
	}
}

func TestCallTrackerEndTurnResetsForTheNextTurn(t *testing.T) {
	tracker := newCallTracker(callEpoch())
	tracker.start(callAt(0), callStart("a", "Read"))
	tracker.finish(callAt(time.Minute), "a", "", false)
	if _, ok := tracker.endTurn(callAt(time.Minute)); !ok {
		t.Fatal("the first turn had a main-conversation call, but reported none")
	}
	tracker.start(callAt(2*time.Minute), callStart("b", "Read"))
	tracker.finish(callAt(3*time.Minute), "b", "", false)
	turn, ok := tracker.endTurn(callAt(3 * time.Minute))
	if !ok {
		t.Fatal("the second turn had a main-conversation call, but reported none")
	}
	if turn.blocked != time.Minute {
		t.Errorf("blocked = %s, want 1m0s: the first turn's minute must not carry over", turn.blocked)
	}
	if turn.longest.id != "b" {
		t.Errorf("longest call = %q, want the second turn's call", turn.longest.id)
	}
}

// implementerBashTool names Claude's command tool in events recorded before tool actions.
const implementerBashTool = "Bash"
