package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
)

func cronUpgradeGoal(t *testing.T, db *store.Store, status string) *Goals {
	t.Helper()
	addSessions(t, db, cronFireSession)
	c := &Goals{DB: db, Manager: NewManager(Config{})}
	var g goal.State
	if err := g.Set(cronFireSession, goalOwner, goal.Spec{Objective: "check"}, cronTestNow()); err != nil {
		t.Fatal(err)
	}
	g.Change(status, "before upgrade", cronTestNow())
	if err := c.save(t.Context(), &g, 0); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCronUpgradeHeldOneShot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openStore(t)
	due := fireTime(0, 10, 30)
	fx := newFireTest(db, newFakeFireDeliver(), due)
	fx.sched.Goals = cronUpgradeGoal(t, db, "paused")
	job := fireJob(false, cronFireDaily)
	storeFireJob(t, db, job)
	if err := fx.sched.Goals.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	fx.sched.pass(ctx)
	if calls := fx.deliver.taken(); len(calls) != 0 {
		t.Fatalf("upgrade delivered held cron: %+v", calls)
	}
}
