package integration_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// Exercise the public control path, then seed the 49 ordinary child ends
// while the daemon is down. No real provider or live session participates.
func TestWakeInterruptedRestart49(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "start")
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "investigate"), 0)
	d.run(
		t,
		fields{
			"tool":  "goal_update",
			"input": fields{"operationId": "blocked", "status": "blocked", "reason": "owner decision"},
		},
		true,
	)
	p.yieldWake(t, d, "blocked")
	wantExit(t, p.orrery(t, "session", "interrupt", d.Session), 0)
	wantExit(t, p.orrery(t, "session", "say", d.Session, "ordinary work"), 0)
	p.yieldWake(t, p.startedConversation(t, d.Session), "started other work")
	wantExit(t, daemon.stop(t), 0)
	db, err := store.Open(t.Context(), p.dbPath, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	want := make([]string, 49)
	ops := make([]store.EngineOp, 0, len(want)*3)
	for i := range want {
		id := fmt.Sprintf("research-%02d", i)
		want[i] = id
		ops = append(
			ops,
			store.StepAdd{ID: id, Caller: store.Caller{Session: d.Session}, Agent: "research", Prompt: "check"},
			store.StepReturn{ID: id, Result: `{"status":"done","result":"checked"}`},
			store.StepEnd{ID: id, End: "done", Status: "done"},
		)
	}
	if err = db.ApplyEngine(t.Context(), ops, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	daemon = p.startOrreryd(t, true)
	next := p.wakeEvent(t, d.Session, "step_end", "49 steps ended")
	_, key, ok := strings.Cut(next.Prompt, "digest:")
	if !ok {
		t.Fatal(next.Prompt)
	}
	key, _, _ = strings.Cut(key, `\`)
	packet := next.run(t, fields{"tool": "wake_inspect", "input": fields{"id": key}}, true)
	var receipt struct {
		ID    string
		Steps []string
	}
	if err = json.Unmarshal([]byte(packet), &receipt); err != nil || receipt.ID != key {
		t.Fatalf("%s %v", packet, err)
	}
	slices.Sort(receipt.Steps)
	if !slices.Equal(receipt.Steps, want) {
		t.Fatalf("restart digest %s has steps %v, want %v", key, receipt.Steps, want)
	}
	view := next.run(t, fields{"tool": "goal_get", "input": fields{}}, true)
	var g struct {
		Status        string
		Continuations int
	}
	if err = json.Unmarshal([]byte(view), &g); err != nil || g.Status != "paused" || g.Continuations != 0 {
		t.Fatal(view)
	}
	p.yieldWake(t, next, "received")
	p.assertGoalTurns(t, 3)
}

func TestWakeGoalReconsider(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.conversation(t, "check later")
	wantExit(t, p.orrery(t, "goal", "set", d.Session, "inspect"), 0)
	child := p.wakeStep(t, d)
	const id = "revisit"
	deadline := time.Now().UTC().Add(2 * time.Second)
	checkWake(
		t,
		d,
		"mcp",
		"wake_when",
		fields{
			"id":           id,
			"steps":        []string{child.Session},
			"reconsiderAt": deadline.Format(time.RFC3339Nano),
		},
		"pending",
	)
	p.yieldWake(t, d, "sleeping")
	next := p.startedConversation(t, d.Session)
	if now := time.Now().UTC(); now.Before(deadline) {
		t.Fatalf("received reconsideration at %v before deadline %v", now, deadline)
	}
	if !strings.Contains(next.Prompt, "reconsider") || !strings.Contains(next.Prompt, child.Session) ||
		!strings.Contains(next.Prompt, "running") {
		t.Fatal(next.Prompt)
	}
	checkWake(t, next, "tool", "wake_inspect", fields{"id": id}, "fired")
	// A slow peer could receive the prompt after the deadline even if the Goal woke early.
	view := next.run(t, fields{"tool": "goal_get", "input": fields{}}, true)
	var g struct {
		History []struct {
			At     time.Time
			Status string
			Reason string
		}
	}
	if err := json.Unmarshal([]byte(view), &g); err != nil {
		t.Fatal(err)
	}
	var woke time.Time
	for _, entry := range g.History {
		if entry.Status == "active" && strings.Contains(entry.Reason, "reconsider") {
			woke = entry.At
			break
		}
	}
	if woke.Before(deadline) {
		t.Fatalf("want reconsideration at or after %v, got history %+v", deadline, g.History)
	}
	next.run(
		t,
		fields{
			"tool":  "goal_update",
			"input": fields{"operationId": "done", "status": "complete", "evidence": "still running"},
		},
		true,
	)
	p.yieldWake(t, next, "checked")
	child.send(t, fields{"return": fields{"status": "done", "result": "finished later"}})
	p.wakeEvent(t, d.Session, "step_end", child.Session)
	p.assertGoalTurns(t, 4)
}
