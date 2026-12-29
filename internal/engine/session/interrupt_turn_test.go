package session

import (
	"strings"
	"testing"
)

func TestInterruptTurnRequiresActiveWrites(t *testing.T) {
	t.Parallel()
	p := newReadoptProcess()
	line := lifecycleLine(t, "goal", LifecycleStarted)
	emit(t, p.fakeProcess, line)
	s, _ := readopt(t, p, ReadoptOptions{Consumed: int64(len(line) + 1), Written: []string{"goal"}, Owed: 1})
	check := func(id string, want bool) {
		t.Helper()
		sent, err := s.InterruptTurn([]string{id})
		if err != nil || sent != want {
			t.Fatalf("interrupt %q: sent=%t err=%v", id, sent, err)
		}
	}
	check("ordinary", false)
	s.ExpectPrompt("ordinary")
	check("ordinary", false)
	if err := s.Prompt("ordinary", "question"); err != nil {
		t.Fatal(err)
	}
	deliverLifecycle(t, s, p.fakeProcess, "ordinary", LifecycleQueued)
	check("ordinary", false)
	check("goal", true)
	if s.UnansweredPrompts() != 2 {
		t.Fatal("interrupt removed queued work")
	}
	// A mixed turn is also interruptible.
	deliverLifecycle(t, s, p.fakeProcess, "ordinary", LifecycleStarted)
	check("goal", true)
	deliverLifecycle(t, s, p.fakeProcess, "goal", LifecycleCompleted)
	check("goal", false)
	deliverTurnEnd(t, s, p.fakeProcess, "ordinary", "goal")
	check("ordinary", false)
	writes := p.input.all()
	if len(writes) != 3 || writes[0].id != "ordinary" {
		t.Fatalf("writes %+v", writes)
	}
	for _, w := range writes[1:] {
		requireRandomRequest(t, strings.TrimSuffix(w.data, "\n"), interruptFormat)
	}
}
