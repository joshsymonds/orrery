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
	for _, test := range []string{
		"active", "expired", "limited", "cancelled", "paused", "replaced", "applied", "native", "legacy", "counted",
	} {
		t.Run(test, func(t *testing.T) {
			t.Parallel()
			c, g := attachGoal(t)
			ctx := t.Context()
			p := limitPrompt(g)
			if test != "legacy" && test != "counted" {
				p.Sender = store.PromptSenderEvent
			}
			p.Text = g.Prompt(fixedClock())
			limitOps(t, c, store.EngineLaunch{ID: g.Session}, p,
				store.EnginePromptState{ID: g.Session, WriteID: p.WriteID, State: store.PromptQueued})
			version := g.Revision
			g.Ready = true
			var written []string
			d := &wakeQueueDriver{}
			switch test {
			case "active":
				g.QueuedWrite = p.WriteID
			case "counted":
				// Older controllers counted cron at dispatch.
				g.Ready, g.Continuations = false, 1
			case "expired":
				c.Now = func() time.Time { return g.Until }
			case "replaced":
				g.Change(goalCancelled, "cancel", fixedClock())
				if err := g.Set(g.Session, goalOwner, g.Spec, fixedClock()); err != nil {
					t.Fatal(err)
				}
			case "applied":
				g.Change("paused", test, fixedClock())
				written = append(written, p.WriteID)
			case "native":
				g.Change("paused", test, fixedClock())
				d.applied = []string{p.WriteID}
			case "legacy":
				g.Change("paused", test, fixedClock())
			default:
				g.Change(test, test, fixedClock())
			}
			if err := c.save(ctx, g, version); err != nil {
				t.Fatal(err)
			}

			live := primeConversation(t, c.Manager, g.Session, d, written...)
			var want []string
			if test == "active" || test == "counted" {
				want = []string{p.WriteID}
			}
			if !slices.Equal(d.sent, want) {
				t.Errorf("sent %v, want %v", d.sent, want)
			}
			busy := len(want) > 0 || test == "applied" || test == "native"
			state, count := "done", 0
			if busy {
				state, count = "working", 1
			}
			row, err := c.DB.EngineSession(ctx, g.Session)
			if err != nil || live.turning != busy || row.State != state {
				t.Errorf("turning %t state %q, want busy %t, %v", live.turning, row.State, busy, err)
			}
			prompts, err := c.DB.HolderPrompts(ctx, g.Session)
			if err != nil || len(prompts) != count {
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
	if err := g.Report(
		goal.Command{Status: goalWaiting, ReconsiderAt: now.Format(time.RFC3339)},
		fixedClock(),
	); err != nil {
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

func TestGoalAttachDiscardKeepsOtherWork(t *testing.T) {
	t.Parallel()
	for _, test := range []string{"owner", "applied", "replayed"} {
		t.Run(test, func(t *testing.T) {
			t.Parallel()
			c, g := attachGoal(t)
			ctx, m := t.Context(), c.Manager
			p := limitPrompt(g)
			p.Sender = store.PromptSenderEvent
			version := g.Revision
			g.Change("paused", "owner", fixedClock())
			if err := c.save(ctx, g, version); err != nil {
				t.Fatal(err)
			}
			d := &wakeQueueDriver{}
			re := &readoption{}
			var want []string
			if test == "replayed" {
				re.lines = []session.Line{{Events: []session.Event{session.Started{}}}}
			} else {
				// Even a matching owner-chosen ID is independent.
				owner := store.EnginePrompt{
					ID:       g.Session,
					Sender:   store.PromptSenderOwner,
					WriteID:  "owner",
					PromptID: p.PromptID,
				}
				limitOps(t, c, owner)
				if test == "owner" {
					want = []string{owner.WriteID}
				} else {
					re.written = []string{owner.WriteID}
					d.running = 1
				}
			}
			limitOps(t, c, p, store.EnginePromptState{ID: g.Session, WriteID: p.WriteID, State: store.PromptQueued})
			var err error
			re.row, err = c.DB.EngineSession(ctx, g.Session)
			if err != nil {
				t.Fatal(err)
			}
			live := replaySession(re.row, &session.Attached{Driver: d})
			if _, err = m.prime(ctx, live, live.rec, re); err != nil {
				t.Fatal(err)
			}
			row, err := c.DB.EngineSession(ctx, g.Session)
			if err != nil || !live.turning || row.State != "working" || !slices.Equal(d.sent, want) {
				t.Fatalf("turning %t state %q sent %v, %v", live.turning, row.State, d.sent, err)
			}
		})
	}
}
