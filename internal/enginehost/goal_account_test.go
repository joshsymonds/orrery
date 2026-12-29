package enginehost

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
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
	sent    int
	targets []string
}

func (d *goalInterruptDriver) Interrupt() error {
	d.sent++
	return nil
}

func (d *goalInterruptDriver) InterruptTurn(writes []string) (bool, error) {
	d.targets = slices.Clone(writes)
	return true, d.Interrupt()
}

func (d *retryGoalInterrupt) InterruptTurn(_ []string) (bool, error) {
	err := d.Interrupt()
	return err == nil, err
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
	if !slices.Equal(d.targets, []string{"goal"}) {
		t.Fatalf("mixed turn targeted writes %v, want only the Goal write", d.targets)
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

func TestGoalAccountInstruction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		before, after []store.EngineOp
	}{
		{"carried", nil, []store.EngineOp{
			store.EngineTurnEnded{ID: "session", Answered: []string{"prior"}},
			store.EngineLaunch{ID: "session", Carried: []string{"instruction"}},
		}},
		{"substitution", []store.EngineOp{
			store.EngineTurnEnded{ID: "session", Answered: []string{"prior"}},
			store.EnginePrompt{ID: "session", WriteID: "other", Sender: store.PromptSenderOwner},
			store.EnginePromptState{ID: "session", WriteID: "other", State: store.PromptQueued},
		}, nil},
		{"ordinary first", []store.EngineOp{
			store.EngineTurnEnded{ID: "session", Answered: []string{"prior"}},
			store.EnginePrompt{ID: "session", WriteID: "other", Sender: store.PromptSenderEvent},
			store.EnginePromptState{ID: "session", WriteID: "other", State: store.PromptQueued},
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const id = "session"
			db, _ := openStore(t)
			ctx, now := t.Context(), fixedClock()
			c := Goals{DB: db, Wake: func() {}}
			ops := make([]store.EngineOp, 0, 5+len(tc.before)+len(tc.after))
			ops = append(ops,
				store.EngineAdd{ID: id, ManagedGoals: true},
				store.EnginePrompt{ID: id, WriteID: "prior"},
			)
			ops = append(ops, tc.before...)
			ops = append(
				ops,
				store.EnginePrompt{
					ID:            id,
					WriteID:       "instruction",
					Sender:        store.PromptSenderOwner,
					OwnerVerified: true,
					Text:          "test the parser",
				},
				store.EnginePromptState{ID: id, WriteID: "instruction", State: store.PromptQueued},
			)
			ops = append(ops, tc.after...)
			ops = append(ops, store.EnginePromptState{ID: id, WriteID: "instruction", State: store.PromptStarted})
			if err := db.ApplyEngine(ctx, ops, now); err != nil {
				t.Fatal(err)
			}
			if _, err := c.apply(ctx, id, "goal_set", goal.Command{
				Session: id, Operation: "set", Instruction: "test the parser", Spec: goal.Spec{Objective: "parser"},
			}); err != nil {
				t.Fatal(err)
			}
			g, err := c.load(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(g.WorkWrites, []string{"instruction"}) {
				t.Fatalf("saved opening writes %v", g.WorkWrites)
			}
			turns, err := c.goalTurns(ctx, &g, g.WorkWrites...)
			if err != nil || !turns.owns("instruction") || turns.owns("other") ||
				!slices.Contains(turns.running, "instruction") {
				t.Errorf("wrong opener %+v, %v", turns, err)
			}
			if err = db.ApplyEngine(ctx, []store.EngineOp{
				store.EngineTurnEnded{ID: id, Answered: []string{"instruction"}},
				store.EngineTurnEnded{ID: id, Answered: []string{"other"}, IsError: true},
			}, now); err != nil {
				t.Fatal(err)
			}
			restarted := Goals{DB: db}
			if err = restarted.observe(ctx, &g, now); err != nil || g.Empty != 1 || g.Status != goalActive {
				t.Errorf("progress after restart empty=%d status=%s err=%v", g.Empty, g.Status, err)
			}
		})
	}
}

func TestGoalAccountDirectSet(t *testing.T) {
	t.Parallel()
	const id = "direct"
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	c := Goals{DB: db, Wake: func() {}}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: id, ManagedGoals: true},
		store.EnginePrompt{ID: id, WriteID: "ordinary"},
		store.EnginePromptState{ID: id, WriteID: "ordinary", State: store.PromptStarted},
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(ctx, "", "goal_set", goal.Command{
		Session: id, Operation: "set", Spec: goal.Spec{Objective: "parser"},
	}); err != nil {
		t.Fatal(err)
	}
	driver := &goalInterruptDriver{}
	c.Manager = NewManager(Config{Store: db})
	c.Manager.sessions[id] = &liveSession{id: id, turning: true, sess: &session.Attached{Driver: driver}}
	if _, e := c.apply(
		ctx,
		"",
		"goal_update",
		goal.Command{Session: id, Operation: "owner", Progress: "owner progress"},
	); e != nil {
		t.Fatal(e)
	}
	g, err := c.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	turns, err := c.goalTurns(ctx, &g, g.WorkWrites...)
	if err != nil || turns.owns("ordinary") || len(turns.usage) != 0 {
		t.Fatalf("direct set adopted ordinary work %+v, %v", turns, err)
	}
	if err = c.interruptGoal(ctx, &g); err != nil || driver.sent != 0 {
		t.Fatalf("direct report interrupted independent turn %d, %v", driver.sent, err)
	}
}

func TestGoalAccountIncremental(t *testing.T) {
	t.Parallel()
	const id = "incremental"
	opt, count := storetest.Counting()
	db, _ := openStore(t, opt)
	ctx, now := t.Context(), fixedClock()
	addSessions(t, db, id)
	c := Goals{DB: db}
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "test"}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	const ordinary = 100
	ops := make([]store.EngineOp, 0, 2*ordinary+2)
	for i := range ordinary {
		write := fmt.Sprintf("ordinary-%d", i)
		ops = append(ops,
			store.EnginePrompt{ID: id, Sender: store.PromptSenderEvent, WriteID: write},
			store.EngineTurnEnded{ID: id, Answered: []string{write}},
		)
	}
	ops = append(ops,
		store.EnginePrompt{ID: id, Sender: store.PromptSenderCron, PromptID: nextGoalPrompt(&g), WriteID: "goal"},
		store.EnginePromptState{ID: id, WriteID: "goal", State: store.PromptQueued},
	)
	if err := db.ApplyEngine(ctx, ops, now); err != nil {
		t.Fatal(err)
	}
	read := func() goalTurns {
		t.Helper()
		turns, err := c.goalTurns(ctx, &g)
		if err != nil {
			t.Fatal(err)
		}
		return turns
	}
	for range 2 {
		if got := read(); !got.owns("goal") || len(got.usage) != 0 {
			t.Fatalf("queued %+v", got)
		}
	}
	// Starting an existing write doesn't append to events.
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePromptState{ID: id, WriteID: "goal", State: store.PromptStarted},
	}, now); err != nil {
		t.Fatal(err)
	}
	if got := read(); !slices.Equal(got.running, []string{"goal"}) || got.usage["goal"] != "goal" {
		t.Fatalf("lost start %+v", got)
	}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, Sender: store.PromptSenderOwner, WriteID: "mixed"},
		store.EngineTurnEnded{ID: id, Answered: []string{"mixed", "goal"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	got := read()
	if n := count.Reads("GoalTurnWrites"); n != 1 {
		t.Errorf("read attribution history %d times, want one bootstrap", n)
	}
	if len(got.answers) != 1 || len(got.running) != 0 || len(got.usage) != 2 || got.usage["goal"] != "mixed" {
		t.Fatalf("retained %d answers, running %v, usage %v", len(got.answers), got.running, got.usage)
	}
}

// The peer may issue goal_update before the writer commits its started
// lifecycle line. Its eventual usage and answer still belong to this Goal.
func TestGoalReportBeforeStartReceipt(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const id = "delayed"
	addSessions(t, db, id)
	m := NewManager(Config{Store: db})
	live := &liveSession{id: id, turning: true}
	m.sessions[id] = live
	c := Goals{DB: db, Manager: m, Wake: func() {}}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, WriteID: "work", Sender: store.PromptSenderOwner},
		store.EnginePromptState{ID: id, WriteID: "work", State: store.PromptQueued},
	}, now); err != nil {
		t.Fatal(err)
	}
	var g goal.State
	g.Ready = true
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "check", TokenBudget: 100}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	// The following prompt queues before the holder reports the first start.
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, WriteID: "ordinary", Sender: store.PromptSenderOwner},
		store.EnginePromptState{ID: id, WriteID: "ordinary", State: store.PromptQueued},
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(
		ctx,
		id,
		"goal_update",
		goal.Command{Session: id, Operation: "progress", Progress: "checked"},
	); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePromptState{ID: id, WriteID: "work", State: store.PromptStarted},
		store.EngineTurnEnded{ID: id, Answered: []string{"work"}},
		store.EnginePromptState{ID: id, WriteID: "ordinary", State: store.PromptStarted},
		store.EngineTurnEnded{ID: id, Answered: []string{"ordinary"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	restart := Goals{DB: db}
	g, err := restart.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	turns, err := restart.goalTurns(ctx, &g)
	if err != nil || len(turns.usage) != 1 || turns.usage["work"] != "work" {
		t.Fatalf("attribution %v, %v", turns.usage, err)
	}
}
