package enginehost

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
)

func attachGoal(t *testing.T) (*Goals, *goal.State) {
	t.Helper()
	c, g, _ := limitFixture(t)
	m := c.Manager
	delete(m.sessions, limitSession)
	m.writer = NewWriter(WriterConfig{Applier: c.DB})
	startRun(t, m.writer)
	m.goals = c
	c.Now = fixedClock
	return c, g
}

func primeConversation(t *testing.T, m *Manager, id string, d session.Driver, written ...string) *liveSession {
	t.Helper()
	row, err := m.store.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	live := replaySession(row, &session.Attached{Driver: d})
	if _, err = m.prime(t.Context(), live, live.rec, &readoption{row: row, written: written}); err != nil {
		t.Fatal(err)
	}
	m.sessions[id] = live
	return live
}

// A controller can die after recording the working row and before transmitting
// the continuation. Only the holder can say whether the write was applied.
func TestGoalAttachContinuation(t *testing.T) {
	t.Parallel()
	for _, test := range []string{"active", "expired", "limited", "cancelled", "paused", "replaced", "applied", "legacy"} {
		t.Run(test, func(t *testing.T) {
			c, g := attachGoal(t)
			ctx := t.Context()
			p := limitPrompt(g)
			if test != "legacy" {
				p.Sender = store.PromptSenderEvent
			}
			p.Text = g.Prompt(fixedClock())
			limitOps(t, c, store.EngineLaunch{ID: g.Session}, p,
				store.EnginePromptState{ID: g.Session, WriteID: p.WriteID, State: store.PromptQueued})
			version := g.Revision
			g.Ready = true
			var written []string
			switch test {
			case "active":
				g.QueuedWrite = p.WriteID
			case "expired":
				c.Now = func() time.Time { return g.Until }
			case "replaced":
				g.Change(goalCancelled, "cancel", fixedClock())
				if err := g.Set(g.Session, goalOwner, g.Spec, fixedClock()); err != nil {
					t.Fatal(err)
				}
			case "applied", "legacy":
				g.Change("paused", test, fixedClock())
				if test == "applied" {
					written = append(written, p.WriteID)
				}
			default:
				g.Change(test, test, fixedClock())
			}
			if err := c.save(ctx, g, version); err != nil {
				t.Fatal(err)
			}

			d := &wakeQueueDriver{}
			live := primeConversation(t, c.Manager, g.Session, d, written...)
			var want []string
			if test == "active" {
				want = []string{p.WriteID}
			}
			if !slices.Equal(d.sent, want) {
				t.Errorf("sent %v, want %v", d.sent, want)
			}
			busy := test == "active" || test == "applied"
			row, err := c.DB.EngineSession(ctx, g.Session)
			if err != nil || live.turning != busy || (row.State == "working") != busy {
				t.Errorf("turning %t state %q, want busy %t, %v", live.turning, row.State, busy, err)
			}
			prompts, err := c.DB.HolderPrompts(ctx, g.Session)
			if err != nil || (len(prompts) == 1) != busy {
				t.Errorf("holder prompts %v, %v", prompts, err)
			}
		})
	}
}

func TestGoalAttachReconsider(t *testing.T) {
	t.Parallel()
	c, g := attachGoal(t)
	ctx, m := t.Context(), c.Manager
	now := g.Until.Add(-30 * time.Second)
	c.Now = func() time.Time { return now }
	version := g.Revision
	if err := g.Report(goal.Command{Status: goalWaiting, ReconsiderAt: now.Format(time.RFC3339)}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, g, version); err != nil {
		t.Fatal(err)
	}
	limitOps(t, c, store.EngineSet{ID: g.Session, Changes: store.EngineChanges{State: new("done")}})
	ado := &adoption{id: g.Session, left: make(chan struct{})}
	m.attachWaits[g.Session] = ado
	if due, err := c.reconcile(ctx, g.Session, now); err != nil || !due.Equal(g.Until) {
		t.Fatalf("during attach next due %v, %v", due, err)
	}
	now = now.Add(5 * time.Second)
	d := &wakeQueueDriver{}
	primeConversation(t, m, g.Session, d)
	synctest.Test(t, func(t *testing.T) {
		var woke bool
		m.cronWake = func(id string) { woke = id == g.Session && !m.waitingAttach(id) }
		m.leaveAttachWait(ado)
		synctest.Wait()
		if !woke {
			t.Fatal("no scheduler wake after the holder answered")
		}
	})
	for range 2 {
		if _, err := c.reconcile(ctx, g.Session, now); err != nil {
			t.Fatal(err)
		}
	}
	if len(d.sent) != 1 {
		t.Fatalf("reconsideration sends %v", d.sent)
	}
}
