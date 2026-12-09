package enginehost

import (
	"io"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// stdinProcess is a fake process whose stdin keeps what is written to it, so a test sees a prompt or an interrupt the manager
// sends its session. Its stdout has no output.
type stdinProcess struct {
	*fakeProcess
	stdinMu sync.Mutex
	stdin   []byte
}

// keptStdin is the stdin of a stdinProcess, which keeps each write.
type keptStdin struct{ process *stdinProcess }

// Write appends b to what the process's stdin holds.
func (s keptStdin) Write(b []byte) (int, error) {
	s.process.stdinMu.Lock()
	defer s.process.stdinMu.Unlock()
	s.process.stdin = append(s.process.stdin, b...)
	return len(b), nil
}

// Close does nothing, since the kept stdin has nothing to release.
func (keptStdin) Close() error { return nil }

// Stdin returns the stdin that keeps what is written to it.
func (p *stdinProcess) Stdin() io.WriteCloser { return keptStdin{process: p} }

// written returns what has been written to the process's stdin so far.
func (p *stdinProcess) written() []byte {
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	return append([]byte(nil), p.stdin...)
}

// newCallLongSession returns a session named id, a step when step is set, whose process keeps what is written to its stdin.
func newCallLongSession(t *testing.T, id string, step bool) (blockingSession, *stdinProcess) {
	t.Helper()
	process := &stdinProcess{fakeProcess: &fakeProcess{}}
	live := readoptLive(t, process)
	live.id, live.step = id, step
	return blockingSession{live: live, rec: newRecorder(id)}, process
}

// sinkOf returns the notifier of rig's manager, which newBlockingRig gives it as a fakeSink.
func sinkOf(t *testing.T, rig blockingRig) *fakeSink {
	t.Helper()
	sink, ok := rig.m.notifier.(*fakeSink)
	if !ok {
		t.Fatalf("notifier = %T, want *fakeSink", rig.m.notifier)
	}
	return sink
}

// settled returns once the writer has stored every op queued so far. A Commit returns once its own op is stored, and the writer
// stores its queue in order, so each op queued before it is stored by then.
func settled(t *testing.T, rig blockingRig, id string) {
	t.Helper()
	if err := rig.m.writer.Commit(t.Context(), id, store.EngineTextClear{ID: id}); err != nil {
		t.Fatalf("commit settle op of session %s: %v", id, err)
	}
}

// callLongNotices returns the engine_call_long ops the writer has applied, in order.
func callLongNotices(rig blockingRig) []store.EngineCallLong {
	rig.ops.mu.Lock()
	defer rig.ops.mu.Unlock()
	var notices []store.EngineCallLong
	for _, ops := range rig.ops.calls {
		for _, op := range ops {
			if notice, ok := op.(store.EngineCallLong); ok {
				notices = append(notices, notice)
			}
		}
	}
	return notices
}

// requireCallLongs fails unless the writer has applied exactly the engine_call_long ops want, in order.
func requireCallLongs(t *testing.T, rig blockingRig, want ...store.EngineCallLong) {
	t.Helper()
	got := callLongNotices(rig)
	if len(got) != len(want) {
		t.Fatalf("engine_call_long ops = %d, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].ToolUseID != want[i].ToolUseID || got[i].Tool != want[i].Tool ||
			got[i].Label != want[i].Label || !got[i].Start.Equal(want[i].Start) {
			t.Fatalf("engine_call_long %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// bashLongNotice is the engine_call_long of the invented Bash call "bash" of session id that started at start.
func bashLongNotice(id string, start time.Time) store.EngineCallLong {
	return store.EngineCallLong{ID: id, ToolUseID: "bash", Tool: "Bash", Label: "make check", Start: start}
}

func TestDirectorLongCallBashCallNoticedOnce(t *testing.T) {
	t.Parallel()
	rig := newBlockingRig(t, store.TurnBlocking{})
	sess, _ := newCallLongSession(t, "long-bash", false)
	rig.feed(t, sess, callStart("bash", "Bash"), callInput("bash", "Bash", bashInput))
	rig.clock.advance(watchToolStuck)
	settled(t, rig, sess.live.id)
	notice := bashLongNotice(sess.live.id, turnEpoch())
	requireCallLongs(t, rig, notice)
	// The call stays open for as long again, and is not noticed a second time.
	rig.clock.advance(watchToolStuck)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig, notice)
}

func TestDirectorLongCallNoticeSendsNothingElse(t *testing.T) {
	t.Parallel()
	rig := newBlockingRig(t, store.TurnBlocking{})
	sess, process := newCallLongSession(t, "long-nothing-else", false)
	rig.feed(t, sess, callStart("bash", "Bash"), callInput("bash", "Bash", bashInput))
	rig.clock.advance(watchToolStuck)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig, bashLongNotice(sess.live.id, turnEpoch()))
	if got := sinkOf(t, rig).got(); len(got) != 0 {
		t.Fatalf("notices = %+v, want none: a long call notifies no one", got)
	}
	if sent := process.written(); len(sent) != 0 {
		t.Fatalf("stdin = %q, want nothing sent: no prompt and no interrupt", sent)
	}
}

func TestDirectorLongCallCallThatReturnsFirstAppendsNone(t *testing.T) {
	t.Parallel()
	rig := newBlockingRig(t, store.TurnBlocking{})
	sess, _ := newCallLongSession(t, "long-returns", false)
	rig.feed(t, sess, callStart("bash", "Bash"), callInput("bash", "Bash", bashInput))
	rig.clock.advance(3 * time.Minute)
	rig.feed(t, sess, callResult("bash"))
	rig.clock.advance(2 * watchToolStuck)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig)
}

func TestDirectorLongCallUnansweredQuestionAppendsNone(t *testing.T) {
	t.Parallel()
	rig := newBlockingRig(t, store.TurnBlocking{})
	sess, _ := newCallLongSession(t, "long-question", false)
	rig.feed(
		t,
		sess,
		callStart("question", "AskUserQuestion"),
		callInput("question", "AskUserQuestion", questionInput),
		questionRequest("req-long", "question"),
	)
	rig.clock.advance(time.Hour)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig)
	rig.answered(sess, "req-long")
	rig.feed(t, sess, callResult("question"))
	rig.clock.advance(2 * watchToolStuck)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig)
}

func TestDirectorLongCallAnsweredQuestionResumesItsClock(t *testing.T) {
	t.Parallel()
	rig := newBlockingRig(t, store.TurnBlocking{})
	sess, _ := newCallLongSession(t, "long-question-answered", false)
	rig.feed(
		t,
		sess,
		callStart("question", "AskUserQuestion"),
		callInput("question", "AskUserQuestion", questionInput),
		questionRequest("req-long", "question"),
	)
	rig.clock.advance(time.Hour)
	rig.answered(sess, "req-long")
	// The clock runs again once the question is answered. The call has counted none of the hour its question waited, so it
	// is noticed a full watchToolStuck after the answer.
	rig.clock.advance(watchToolStuck)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig, store.EngineCallLong{
		ID:        sess.live.id,
		ToolUseID: "question",
		Tool:      "AskUserQuestion",
		Label:     questionInput,
		Start:     turnEpoch(),
	})
}

func TestDirectorLongCallStepCallAppendsNone(t *testing.T) {
	t.Parallel()
	rig := newBlockingRig(t, store.TurnBlocking{})
	sess, _ := newCallLongSession(t, "long-step", true)
	rig.feed(t, sess, callStart("bash", "Bash"), callInput("bash", "Bash", bashInput))
	rig.clock.advance(2 * watchToolStuck)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig)
}

func TestDirectorLongCallReadoptedCallNoticedForWhatRemains(t *testing.T) {
	t.Parallel()
	start := turnEpoch()
	rig := newBlockingRig(t, store.TurnBlocking{Calls: []store.TurnCall{{ToolUseID: "bash", At: start}}})
	sess, _ := newCallLongSession(t, "long-readopt", false)
	// The call's block was stored at start. The session is re-adopted three minutes into the call, so the clock has two
	// minutes left.
	rig.clock.advance(3 * time.Minute)
	lines := []session.Line{{Events: []session.Event{
		callStart("bash", "Bash"), callInput("bash", "Bash", bashInput),
	}}}
	rig.readopt(t, sess, store.EngineRow{ID: sess.live.id, State: "working"}, lines)
	rig.clock.advance(2 * time.Minute)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig, bashLongNotice(sess.live.id, start))
}

func TestDirectorLongCallReadoptedWithStoredNoticeAppendsNone(t *testing.T) {
	t.Parallel()
	start := turnEpoch()
	rig := newBlockingRig(t, store.TurnBlocking{
		Calls: []store.TurnCall{{ToolUseID: "bash", At: start}},
		Long:  []string{"bash"},
	})
	sess, _ := newCallLongSession(t, "long-readopt-stored", false)
	// The call's engine_call_long was stored before the session was re-adopted, three minutes into the call. The clock has
	// two minutes left, but the call is noticed already, so no second engine_call_long is queued.
	rig.clock.advance(3 * time.Minute)
	lines := []session.Line{{Events: []session.Event{
		callStart("bash", "Bash"), callInput("bash", "Bash", bashInput),
	}}}
	rig.readopt(t, sess, store.EngineRow{ID: sess.live.id, State: "working"}, lines)
	rig.clock.advance(2 * time.Minute)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig)
}

func TestDirectorLongCallReadoptedQuestionAnsweredAppendsNone(t *testing.T) {
	t.Parallel()
	start := turnEpoch()
	rig := newBlockingRig(t, store.TurnBlocking{
		Calls:    []store.TurnCall{{ToolUseID: "question", At: start}},
		Requests: []store.TurnRequest{{RequestID: "req-long", ToolUseID: "question", At: start}},
	})
	sess, _ := newCallLongSession(t, "long-readopt-question", false)
	// The question was asked at start and is still unanswered an hour later, when the session is re-adopted. Its wait does not
	// count, so the call is noticed no sooner than watchToolStuck after the answer. The call stays open while the clock advances
	// less than that, so the order is answer, advance, then return the call. At 5e8b1e654 the call was returned before the
	// advance, which disarmed its clock first and hid the mutant. sessionClock.advance fires any timer whose time has come, so a
	// clock armed at the answer with the hour counted fires within this advance and fails the test.
	rig.clock.advance(time.Hour)
	lines := []session.Line{{Events: []session.Event{
		callStart("question", "AskUserQuestion"), callInput("question", "AskUserQuestion", questionInput),
		questionRequest("req-long", "question"),
	}}}
	rig.readopt(t, sess, store.EngineRow{ID: sess.live.id, State: "waiting"}, lines)
	rig.answered(sess, "req-long")
	rig.clock.advance(watchToolStuck - time.Minute)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig)
	rig.feed(t, sess, callResult("question"))
	rig.clock.advance(2 * watchToolStuck)
	settled(t, rig, sess.live.id)
	requireCallLongs(t, rig)
}
