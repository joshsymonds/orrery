package enginehost

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

// monitorDownCaller is the engine session that starts the monitor-down tests' steps, and so their caller.
const monitorDownCaller = "caller-step"

// stepCallerRecorder records the prompts a step caller is sent through DeliverStep.
type stepCallerRecorder struct {
	mu   sync.Mutex
	sent []DeliverRequest
}

// deliverStep records req as sent to the step it names. It sends nothing else.
func (r *stepCallerRecorder) deliverStep(_ context.Context, req DeliverRequest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, req)
	return nil
}

// take returns the prompts recorded since the last take, and clears them.
func (r *stepCallerRecorder) take() []DeliverRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	sent := r.sent
	r.sent = nil
	return sent
}

// runStepWakes runs the step wakes pass over f's store, sending through a step caller that rec records, and returns the
// prompts the pass delivered. The sender's clock is f's fake clock.
func runStepWakes(t *testing.T, f *watchLoopFixture, rec *stepCallerRecorder) []DeliverRequest {
	t.Helper()
	sender := NewCallerSender(CallerSenderConfig{DeliverStep: rec.deliverStep, Store: f.store, Now: f.clock.now})
	if err := NewStepWakes(StepWakesConfig{Store: f.store, Sender: sender}).Pass(t.Context()); err != nil {
		t.Fatalf("step wakes pass: %v", err)
	}
	return rec.take()
}

// TestStepFaultsReachTheCallerMonitorDownNoEpic starts a step with no epic under a step caller. Its overtime trip's
// monitor call fails, so the caller is sent one prompt, naming the step, its model time and the monitor's error.
func TestStepFaultsReachTheCallerMonitorDownNoEpic(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{watchLoopFailure()}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixtureCalled(t, haiku, sessions, 4*time.Minute, "", monitorDownCaller)
	f.event(0, session.Started{})

	f.tick(t, 4*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripOvertime, "", "", true, "retry")

	sent := runStepWakes(t, f, &stepCallerRecorder{})
	if len(sent) != 1 {
		t.Fatalf("caller prompts = %+v, want one for the overtime trip", sent)
	}
	if sent[0].ID != monitorDownCaller || sent[0].PromptID != "monitor-down:"+stepLoopID+":240" {
		t.Fatalf("prompt goes to %q as event %q, want the caller and the trip's wake id", sent[0].ID, sent[0].PromptID)
	}
	watchLoopWantContains(t, sent[0].Text, "step "+stepLoopID+" has used 4m0s of model time and its monitor "+
		"could not judge it at its overtime check: ", "monitor call: haiku: claude run failed")
}

// TestStepFaultsReachTheCallerMonitorDownOncePerTrip retries one overtime trip's failed monitor call four times, and
// the caller is sent one prompt for the trip. The next call passes with a progressing verdict, which moves the next
// overtime trip one limit of model time on. That trip's failed call sends the caller a second prompt, and the pass
// sends nothing more.
func TestStepFaultsReachTheCallerMonitorDownOncePerTrip(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopFailure(), watchLoopFailure(), watchLoopFailure(), watchLoopFailure(),
		watchLoopVerdict(watchVerdictProgressing, "still going"),
		watchLoopFailure(),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixtureCalled(t, haiku, sessions, 4*time.Minute, "", monitorDownCaller)
	f.event(0, session.Started{})
	rec := &stepCallerRecorder{}

	f.tick(t, 4*time.Minute)
	f.waitVerdicts(t, 1)
	// The retries of the first trip wait 30 seconds, then a minute, then two, and each one fails.
	at, wait := 4*time.Minute, watchRetryFirst
	for retry := 2; retry <= 4; retry++ {
		at += wait
		f.event(at-time.Second, session.Block{Kind: session.BlockText, Role: "assistant", Text: "still working"})
		f.tick(t, at)
		f.waitVerdicts(t, retry)
		wait *= watchRetryGrowth
	}
	// The call after the last failed retry passes, at 11m30s of model time, so the next trip is due at 15m30s.
	at += wait
	f.event(at-time.Second, session.Block{Kind: session.BlockText, Role: "assistant", Text: "still working"})
	f.tick(t, at)
	f.waitVerdicts(t, 5)
	if sent := runStepWakes(t, f, rec); len(sent) != 1 || sent[0].PromptID != "monitor-down:"+stepLoopID+":240" {
		t.Fatalf("prompts after the first trip's retries = %+v, want one for the first trip", sent)
	}

	f.event(15*time.Minute, session.Block{Kind: session.BlockText, Role: "assistant", Text: "still working"})
	f.tick(t, 15*time.Minute+30*time.Second)
	f.waitVerdicts(t, 6)
	sent := runStepWakes(t, f, rec)
	if len(sent) != 1 || sent[0].ID != monitorDownCaller || sent[0].PromptID != "monitor-down:"+stepLoopID+":930" {
		t.Fatalf("prompts after the later trip = %+v, want one for the trip due at 930s", sent)
	}
	if again := runStepWakes(t, f, rec); len(again) != 0 {
		t.Fatalf("prompts on a pass with nothing new = %+v, want none", again)
	}
}

// TestStepFaultsReachTheCallerMonitorDownEpicStepUnchanged starts a step with an epic under a step caller. Its overtime
// trip's monitor call fails, so the epic gets the trigger, and the caller is sent nothing.
func TestStepFaultsReachTheCallerMonitorDownEpicStepUnchanged(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{watchLoopFailure()}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixtureCalled(t, haiku, sessions, 4*time.Minute, "acme-epic", monitorDownCaller)
	f.event(0, session.Started{})

	f.tick(t, 4*time.Minute)
	f.waitVerdicts(t, 1)

	triggers, err := f.store.TurnTriggers(t.Context(), "acme-epic", 0)
	if err != nil {
		t.Fatalf("TurnTriggers: %v", err)
	}
	if len(triggers) != 1 || triggers[0].ID != "monitor-down:"+stepLoopID+":240" {
		t.Fatalf("triggers = %+v, want one monitor-down trigger for the trip", triggers)
	}
	if sent := runStepWakes(t, f, &stepCallerRecorder{}); len(sent) != 0 {
		t.Fatalf("caller prompts = %+v, want none for a step with an epic", sent)
	}
}
