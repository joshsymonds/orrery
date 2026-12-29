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
	check("goal", false)
	if err := s.Prompt("ordinary", "question"); err != nil {
		t.Fatal(err)
	}
	deliverLifecycle(t, s, p.fakeProcess, "ordinary", LifecycleQueued)
	check("goal", false)
	// Once both prompts belong to this turn it is safe to interrupt.
	deliverLifecycle(t, s, p.fakeProcess, "ordinary", LifecycleStarted)
	check("goal", true)
	deliverLifecycle(t, s, p.fakeProcess, "goal", LifecycleCompleted)
	check("goal", false)
	deliverTurnEnd(t, s, p.fakeProcess, "ordinary", "goal")
	check("ordinary", false)
	writes := p.input.all()
	if len(writes) != 2 || writes[0].id != "ordinary" {
		t.Fatalf("writes %+v", writes)
	}
	requireRandomRequest(t, strings.TrimSuffix(writes[1].data, "\n"), interruptFormat)
}
