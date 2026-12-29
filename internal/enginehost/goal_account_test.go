package enginehost

import (
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestGoalAccountMixed(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const id = "mixed"
	addSessions(t, db, id)
	l, err := ledger.Open(ctx, filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c := Goals{DB: db, Manager: NewManager(Config{NativeUsage: l})}
	var g goal.State
	if err = g.Set(id, goalOwner, goal.Spec{Objective: "check", TokenBudget: 50}, now); err != nil {
		t.Fatal(err)
	}
	if err = c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	// The provider can put the other write first on a mixed answer. A
	// queued write answered separately must not join the same charge.
	if err = db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, Sender: store.PromptSenderEvent, PromptID: "step:sibling", WriteID: "sibling"},
		store.EnginePrompt{ID: id, Sender: store.PromptSenderCron, PromptID: nextGoalPrompt(&g), WriteID: "goal"},
		store.EnginePrompt{ID: id, Sender: store.PromptSenderOwner, PromptID: nextGoalPrompt(&g), WriteID: "owner"},
		store.EngineTurnEnded{ID: id, Answered: []string{"sibling", "goal"}},
		store.EngineTurnEnded{ID: id, Answered: []string{"owner"}, IsError: true},
	}, now); err != nil {
		t.Fatal(err)
	}
	for _, report := range []session.Report{
		{ID: "mixed", WriteID: "sibling", Input: new(int64(20)), Output: new(int64(5))},
		{ID: "summary", Summary: true, WriteID: "goal", Input: new(int64(20)), Output: new(int64(5))},
		{ID: "ordinary", WriteID: "owner", Input: new(int64(300)), Output: new(int64(100))},
	} {
		if err = l.RecordClaude(ctx, id, now.UnixMilli(), &report); err != nil {
			t.Fatal(err)
		}
	}
	got, err := c.goalUsage(ctx, &g)
	if err != nil || got.Tokens != 25 || got.Requests != 1 || got.Incomplete {
		t.Fatalf("mixed turn should count once, ordinary turn never: %+v, %v", got, err)
	}
}

func TestGoalAccountRestart(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const id = "conversation-with-dashes"
	addSessions(t, db, id)
	var g goal.State
	c := Goals{DB: db}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, WriteID: "prior"},
		store.EngineTurnEnded{ID: id, Answered: []string{"prior"}},
		store.EnginePrompt{ID: id, WriteID: "opening"},
	}, now); err != nil {
		t.Fatal(err)
	}
	var err error
	g.Cursor, err = db.GoalCursor(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err = g.Set(id, goalOwner, goal.Spec{Objective: "check"}, now); err != nil {
		t.Fatal(err)
	}
	if err = c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	if err = db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineTurnEnded{ID: id, Answered: []string{"opening"}},
		store.EnginePrompt{ID: id, Sender: store.PromptSenderEvent, PromptID: "step:child", WriteID: "ordinary"},
		store.EngineTurnEnded{ID: id, Answered: []string{"ordinary"}, IsError: true},
		store.EnginePrompt{ID: id, Sender: store.PromptSenderCron, PromptID: nextGoalPrompt(&g), WriteID: "second"},
		store.EnginePrompt{ID: id, Sender: store.PromptSenderOwner, WriteID: "mixed"},
		store.EngineTurnEnded{ID: id, Answered: []string{"mixed", "second"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	restarted := Goals{DB: db}
	g, err = restarted.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	events, err := db.GoalEvents(ctx, id, g.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	turns, err := restarted.goalTurns(ctx, &g)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 6 || !turns.answered(events[0].Answered) || turns.owns(events[1].WriteID) ||
		turns.answered(events[2].Answered) || !turns.owns(events[3].WriteID) ||
		turns.owns(events[4].WriteID) || !turns.answered(events[5].Answered) || len(turns.usage) != 3 {
		t.Fatalf("turn attribution %+v for events %+v", turns, events)
	}
}

type goalInterruptDriver struct {
	session.Driver
	sent int
}

func (d *goalInterruptDriver) Interrupt() error {
	d.sent++
	return nil
}

func TestGoalAccountInterrupt(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const id = "conversation"
	addSessions(t, db, id)
	d := &goalInterruptDriver{}
	m := NewManager(Config{Store: db})
	live := &liveSession{id: id, turning: true, sess: &session.Attached{Driver: d}}
	m.sessions[id] = live
	c := Goals{DB: db, Manager: m}
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "check", Duration: "1h"}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, WriteID: "independent", Sender: store.PromptSenderEvent, PromptID: "step:x"},
		store.EnginePromptState{ID: id, WriteID: "independent", State: store.PromptStarted},
		store.EnginePrompt{ID: id, WriteID: "goal", Sender: store.PromptSenderCron, PromptID: nextGoalPrompt(&g)},
		store.EnginePromptState{ID: id, WriteID: "goal", State: store.PromptQueued},
	}, now); err != nil {
		t.Fatal(err)
	}
	if !g.Expire(g.Until) {
		t.Fatal("wall deadline must still apply")
	}
	if err := c.interruptGoal(ctx, &g); err != nil || d.sent != 0 || live.interrupting {
		t.Fatalf("interrupted independent work: %d %v", d.sent, err)
	}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePromptState{ID: id, WriteID: "goal", State: store.PromptStarted},
	}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.interruptGoal(ctx, &g); err != nil || d.sent != 1 || !live.interrupting || len(m.quiet) != 0 {
		t.Fatalf("mixed turn limit: interrupts=%d quiet=%v err=%v", d.sent, m.quiet, err)
	}
}

func TestGoalAccountReportedWork(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const id = "reported"
	addSessions(t, db, id)
	c := Goals{DB: db}
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "check"}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, WriteID: "work", Sender: store.PromptSenderEvent, PromptID: "step:work"},
		store.EnginePromptState{ID: id, WriteID: "work", State: store.PromptStarted},
		store.EnginePrompt{ID: id, WriteID: "ordinary", Sender: store.PromptSenderOwner},
		store.EnginePromptState{ID: id, WriteID: "ordinary", State: store.PromptQueued},
	}, now); err != nil {
		t.Fatal(err)
	}
	var claimed []string
	for range 2 {
		var err error
		claimed, err = c.claimGoalTurn(ctx, &g, claimed)
		if err != nil || len(claimed) != 1 || claimed[0] != "work" {
			t.Fatalf("worker report recorded %v: %v", claimed, err)
		}
	}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineTurnEnded{ID: id, Answered: []string{"work"}},
		store.EngineTurnEnded{ID: id, Answered: []string{"ordinary"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	turns, err := c.goalTurns(ctx, &g, claimed...)
	if err != nil || turns.usage["work"] != "work" || len(turns.usage) != 1 || len(turns.running) != 0 {
		t.Fatalf("claimed work %+v: %v", turns, err)
	}
}
