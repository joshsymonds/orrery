package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/wake"
)

func TestWakeHeldRecovery(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "prior"
	addSessions(t, db, actor)
	c := Goals{DB: db, Wake: func() {}, DeliverEvent: func(context.Context, DeliverRequest) error { return ErrSessionBusy }}
	ops := []store.EngineOp{}
	for _, id := range []string{"done", "held", "limited", "checks"} {
		ops = append(ops, store.StepAdd{ID: id, Caller: store.Caller{Session: actor}})
		if id == "done" {
			ops = append(ops, store.StepEnd{ID: id, End: "done"})
		} else {
			ops = append(ops, store.StepLoop{ID: id, Stage: id, Held: id == "held", Limited: id == "limited"})
		}
	}
	if err := db.ApplyEngine(ctx, ops, now); err != nil {
		t.Fatal(err)
	}
	req := wake.Request{ID: "test", Steps: []string{"done", "held", "limited", "checks"}, Mode: "all", Commands: []string{}}
	for _, id := range []string{"test", "test", "overlap"} {
		req.ID = id
		w, e := c.registerWake(ctx, actor, req, now)
		if e != nil {
			t.Error(e)
			continue
		}
		for _, r := range w.Results {
			if r.Ref != "step:"+r.Phase || r.Blocked {
				t.Errorf("wrong phase %+v", r)
			}
		}
	}
	for i, id := range []string{"test", "overlap"} {
		if _, e := c.cancelWake(ctx, actor, id, now); e != nil {
			t.Fatal(e)
		}
		if rows, e := db.OwedStepEnds(ctx); e != nil || len(rows) != i {
			t.Errorf("after %s: %v, %v", id, rows, e)
		}
	}
	if err := db.ApplyEngine(ctx, []store.EngineOp{store.StepEnd{ID: "checks", End: "failed"}}, now); err != nil {
		t.Fatal(err)
	}
	rows, e := db.OwedStepEnds(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.routeSteps(ctx, rows); e != nil {
		t.Fatal(e)
	}
	ws, e := c.openWakes(ctx)
	if e != nil || len(ws) != 1 {
		t.Fatalf("digest %v %v", ws, e)
	}
	if _, e = c.wakeAction(ctx, actor, "wake_inspect", wake.Request{ID: ws[0].ID}); e != nil {
		t.Errorf("read own digest: %v", e)
	}
}

func TestWakeDesignTransfer(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	addSessions(t, db, "director")
	allowed := true
	c := Goals{DB: db, Wake: func() {}, Design: func(context.Context, string, string) (string, bool, bool, error) { return "same", allowed, false, nil }, DeliverEvent: func(context.Context, DeliverRequest) error { return ErrSessionBusy }}
	if err := db.ApplyEngine(ctx, []store.EngineOp{store.StepAdd{ID: "s", Caller: store.Caller{Session: "director"}}, store.StepEnd{ID: "s", End: "done"}}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := c.registerWake(ctx, "director", wake.Request{ID: "test", Steps: []string{"s"}, DesignID: "D"}, now); err != nil {
		t.Fatal(err)
	}
	for _, allowed = range []bool{true, false} {
		if _, err := c.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
		if rows, err := db.OwedStepEnds(ctx); err != nil || (len(rows) == 0) != allowed {
			t.Fatalf("allowed %v owed %v err %v", allowed, rows, err)
		}
	}
}

func TestWakeGoalSnapshot(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const id = "director"
	addSessions(t, db, id)
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "work"}, now); err != nil {
		t.Fatal(err)
	}
	phase := "running"
	fingerprint := "1"
	c := Goals{DB: db, Wake: func() {}, Design: func(context.Context, string, string) (string, bool, bool, error) { return fingerprint, true, true, nil },
		Command: func(context.Context, string, string) (string, error) {
			if phase == "" {
				return "", errors.New("transient")
			}
			return phase, nil
		}}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	due := now.Add(time.Hour)
	if _, err := c.registerWake(ctx, id, wake.Request{ID: "trigger", Commands: []string{"build"}, DesignID: "D", ReconsiderAt: due.Format(time.RFC3339)}, now); err != nil {
		t.Fatal(err)
	}
	g, err := c.load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint = "2"
	if _, err = c.passWakes(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err = c.receive(ctx, &g, now); err != nil || g.Ready {
		t.Fatalf("extra Goal prompt on mandatory notice: %v %v", g.Reason, err)
	}
	phase = ""
	if _, err = c.passWakes(ctx, due); err == nil {
		t.Fatal("wanted transient failure")
	}
	if err = c.receive(ctx, &g, due); g.Ready {
		t.Fatalf("premature %s %v", g.Reason, err)
	}
	phase = "passed"
	if _, err = c.passWakes(ctx, due); err != nil {
		t.Fatal(err)
	}
	if err = c.receive(ctx, &g, due); err != nil || !g.Ready || !strings.Contains(g.Reason, "passed") {
		t.Fatalf("reason %s %v", g.Reason, err)
	}
}

func TestWakeCommandOrder(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	addSessions(t, db, actor)
	seen := map[string]int{}
	c := Goals{DB: db, Wake: func() {}, DeliverEvent: func(context.Context, DeliverRequest) error { return ErrSessionBusy },
		Command: func(_ context.Context, _, id string) (string, error) {
			seen[id]++
			if id == "pending" {
				return "running", nil
			}
			return "passed", nil
		}}
	for _, r := range []wake.Request{
		{ID: "first", Commands: []string{"later", "earlier"}, Outcome: "success"},
		{ID: "all", Commands: []string{"done", "pending"}, Mode: "all"},
	} {
		if _, err := c.registerWake(ctx, actor, r, now); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := c.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	w, err := c.readWake(ctx, actor, wakeExplicit, "first")
	if err != nil || !strings.Contains(w.Reason, "earlier") {
		t.Errorf("wrong winner %+v %v", w, err)
	}
	if seen["done"] != 1 {
		t.Errorf("read finished command %d times", seen["done"])
	}
}

func TestWakeNestedRepair(t *testing.T) {
	t.Parallel()
	db, path := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "parent"
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: actor, Kind: store.KindStep},
		store.StepAdd{ID: actor},
		store.StepAdd{ID: "child", Caller: store.Caller{Session: actor}},
		store.StepEnd{ID: "child", End: "failed"},
	}, now); err != nil {
		t.Fatal(err)
	}
	c := Goals{DB: db}
	w, err := c.digest(ctx, actor, []string{"child"})
	if err != nil {
		t.Fatal(err)
	}
	w.Kind = wakeExplicit
	if err = c.saveWake(ctx, w, now, true); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, openStoreDB(t, path), "DELETE FROM caller_events WHERE session=$1 AND event='step:child'", actor)
	if err = c.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	if owed, e := db.OwedStepEnds(ctx); e != nil || len(owed) != 0 {
		t.Fatalf("replayed %v %v", owed, e)
	}
}
