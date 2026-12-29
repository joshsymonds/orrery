package enginehost

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/wake"
)

func TestWakeStaggeredCache(t *testing.T) {
	t.Parallel()
	opt, calls := storetest.Counting()
	db, _ := openStore(t, opt)
	ctx, now := t.Context(), fixedClock()
	const actor = "caller"
	addSessions(t, db, actor)
	req := wake.Request{ID: "hundred", Mode: "all"}
	ops := make([]store.EngineOp, 0, 100)
	for i := range 100 {
		id := fmt.Sprintf("child-%03d", i)
		req.Steps = append(req.Steps, id)
		ops = append(ops, store.StepAdd{ID: id, Caller: store.Caller{Session: actor}})
	}
	if err := db.ApplyEngine(ctx, ops, now); err != nil {
		t.Fatal(err)
	}
	sent := 0
	c := Goals{DB: db, Wake: func() {}, DeliverEvent: func(ctx context.Context, r DeliverRequest) error {
		sent++
		return startWakePrompt(ctx, db, r, now)
	}}
	if _, err := c.registerWake(ctx, actor, req, now); err != nil {
		t.Fatal(err)
	}
	key := wakeKey(actor, wakeExplicit, req.ID)
	pass := func() {
		t.Helper()
		if _, err := c.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	initial := c.wakeCache[key].Results
	rebuilt := 0
	for i, id := range req.Steps {
		now = now.Add(time.Millisecond)
		if err := db.ApplyEngine(ctx, []store.EngineOp{store.StepEnd{ID: id, End: "done"}}, now); err != nil {
			t.Fatal(err)
		}
		pass()
		if i < len(req.Steps)-1 {
			if sent != 0 {
				t.Fatalf("sent after %d ends", i+1)
			}
			if &c.wakeCache[key].Results[0] != &initial[0] {
				rebuilt++
			}
		}
		if i == len(req.Steps)-2 {
			reads := calls.Reads("WakeSteps")
			for range 3 {
				pass()
			}
			if n := calls.Reads("WakeSteps") - reads; n != 0 {
				t.Errorf("%d step reads on unrelated passes", n)
			}
		}
	}
	if rebuilt != 0 {
		t.Errorf("rebuilt the pending aggregate on %d passes", rebuilt)
	}
	w, err := c.readWake(ctx, actor, wakeExplicit, req.ID)
	if err != nil || w == nil || w.Status != wakeFired || sent != 1 {
		t.Fatalf("decision %+v, sent %d, error %v", w, sent, err)
	}
	checkAggregate(t, w.wakeView, req, len(req.Steps))
}
