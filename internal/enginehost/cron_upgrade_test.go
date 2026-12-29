package enginehost

import (
	"errors"
	"testing"
	"time"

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
	if err := fx.sched.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	fx.sched.pass(ctx)
	if calls := fx.deliver.taken(); len(calls) != 0 {
		t.Fatalf("upgrade delivered held cron: %+v", calls)
	}
	held, err := fx.sched.Goals.cronRecovery(ctx, job.Session)
	if err != nil || len(held) != 1 || held[0].PromptID != firePromptID(job, due) ||
		held[0].JobID != job.ID || !held[0].Due.Equal(due) || held[0].Prompt != job.Prompt {
		t.Fatalf("held cron: %+v, %v", held, err)
	}
	if jobs := storedJobs(t, db); len(jobs) != 0 {
		t.Fatalf("held one-shot still scheduled: %+v", jobs)
	}
}

func TestCronUpgradeRecurring(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openStore(t)
	job := fireJob(true, cronFireHourly)
	job.LastFire = fireTime(0, 11, 0)
	now := fireTime(0, 13, 30)
	fx := newFireTest(db, newFakeFireDeliver(), now)
	fx.sched.Goals = cronUpgradeGoal(t, db, goalBlocked)
	storeFireJob(t, db, job)
	if err := fx.sched.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	fx.sched.pass(ctx)
	if calls := fx.deliver.taken(); len(calls) != 0 {
		t.Fatalf("delivered overdue match: %+v", calls)
	}
	if delay := fx.timers.takeArmed(t).d; delay != cronFireGap {
		t.Fatalf("next match in %v, want %v", delay, cronFireGap)
	}

	// A restart after the next match must deliver it, even with the Goal still blocked.
	next := fireTime(0, 14, 0)
	restarted := newFireTest(db, newFakeFireDeliver(), next.Add(time.Minute))
	restarted.sched.Goals = &Goals{DB: db, Manager: NewManager(Config{})}
	if err := restarted.sched.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	restarted.sched.pass(ctx)
	calls := restarted.deliver.taken()
	if len(calls) != 1 || calls[0].PromptID != firePromptID(job, next) {
		t.Fatalf("fresh recurring fire: %+v", calls)
	}
	held, err := restarted.sched.Goals.cronRecovery(ctx, job.Session)
	if err != nil || len(held) != 1 || held[0].PromptID != firePromptID(job, fireTime(0, 12, 0)) {
		t.Fatalf("recovered fires: %+v, %v", held, err)
	}
}

// The previous hold included active Goals. A fire already recorded by the
// session before the scheduler lost its acknowledgement is not owed again.
func TestCronUpgradeActiveGoal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openStore(t)
	now := fireTime(0, 10, 30)
	fx := newFireTest(db, newFakeFireDeliver(), now)
	fx.sched.Goals = cronUpgradeGoal(t, db, goalActive)
	job := fireJob(false, cronFireDaily)
	storeFireJob(t, db, job)
	sent := job
	sent.ID, sent.ToolUseID = "accepted", "accepted-tool"
	storeFireJob(t, db, sent)
	if err := db.ApplyEngine(ctx, []store.EngineOp{store.EnginePrompt{
		ID: sent.Session, Sender: store.PromptSenderCron, PromptID: firePromptID(sent, now),
		WriteID: "accepted-write", Text: sent.Prompt,
	}}, now); err != nil {
		t.Fatal(err)
	}
	if err := fx.sched.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	held, err := fx.sched.Goals.cronRecovery(ctx, job.Session)
	if err != nil || len(held) != 1 || held[0].JobID != job.ID {
		t.Fatalf("unreceived fires: %+v, %v", held, err)
	}
	if jobs := storedJobs(t, db); len(jobs) != 0 {
		t.Fatalf("still due after upgrade: %+v", jobs)
	}
}

func TestCronUpgradeKeepsIndependentJobs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openStore(t)
	now := fireTime(0, 10, 30)
	fx := newFireTest(db, newFakeFireDeliver(), now)
	fx.sched.Goals = cronUpgradeGoal(t, db, "paused")
	future := fireJob(false, cronFireHourly)
	storeFireJob(t, db, future)
	independent := fireJob(false, cronFireDaily)
	independent.ID, independent.Session = "other-job", "other"
	addSessions(t, db, independent.Session)
	storeFireJob(t, db, independent)
	if err := fx.sched.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	fx.sched.pass(ctx)
	if calls := fx.deliver.taken(); len(calls) != 1 || calls[0].PromptID != firePromptID(independent, now) {
		t.Fatalf("independent job due at startup: %+v", calls)
	}
	due := fireTime(0, 11, 0)
	fx.clock.set(due)
	fx.sched.pass(ctx)
	if calls := fx.deliver.taken(); len(calls) != 1 || calls[0].PromptID != firePromptID(future, due) {
		t.Fatalf("newly due job in paused session: %+v", calls)
	}
}

func TestCronUpgradeRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openStore(t)
	now := fireTime(0, 11, 0)
	fx := newFireTest(db, newFakeFireDeliver(), now)
	fx.sched.Goals = cronUpgradeGoal(t, db, goalWaiting)
	job := fireJob(false, cronFireDaily)
	storeFireJob(t, db, job)
	recurring := fireJob(true, cronFireHourly)
	recurring.ID, recurring.ToolUseID = "repeat", "repeat-tool"
	storeFireJob(t, db, recurring)
	// Force the recovery write to conflict after both schedule changes.
	key := wakeKey(job.Session, "cron", wakeRecovery)
	if err := db.SaveSchedulingRecord(ctx, key, 1, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := fx.sched.PrepareWakes(ctx); !errors.Is(err, store.ErrSchedulingConflict) {
		t.Fatalf("upgrade conflict: %v", err)
	}
	if jobs := storedJobs(t, db); len(jobs) != 2 || !jobs[1].LastFire.IsZero() {
		t.Fatalf("partially consumed jobs: %+v", jobs)
	}
	if version, _, err := db.SchedulingRecord(ctx, "cron-wake-upgrade"); err != nil || version != 0 {
		t.Fatalf("upgrade marker after conflict: version %d, %v", version, err)
	}
}
