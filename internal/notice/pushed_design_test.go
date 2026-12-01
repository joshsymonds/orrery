package notice_test

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// designTestName is the design the design tests' notices are about.
const designTestName = "synthetic-design"

// designTestKeys returns one key for each kind of design notice: about an epic, a contract, a question and a step.
// Each sets Design and exactly one of the other design fields.
func designTestKeys() []notice.Key {
	return []notice.Key{
		{Design: designTestName, DesignEpic: "synthetic-design-epic"},
		{Design: designTestName, DesignContract: "synthetic-contract"},
		{Design: designTestName, DesignQuestion: "Q1"},
		{Design: designTestName, DesignStep: "synthetic-step"},
	}
}

// designTestAt is the unix second the design tests' notices are noticed at.
const designTestAt = 1700000000

// designTestNote returns the notification a design key's push sends for build's "design: question" notification at
// designTestAt: the key's design fields, with the host and the time Notices sets.
func designTestNote(key notice.Key) push.Notification {
	return push.Notification{
		Summary: "design: question", Host: "host-a", Time: designTestAt,
		Design: key.Design, DesignEpic: key.DesignEpic, DesignContract: key.DesignContract,
		DesignQuestion: key.DesignQuestion, DesignStep: key.DesignStep,
	}
}

// designTestClear returns the clear a design key's seen sends at designTestAt: the key's design fields and the seen
// time.
func designTestClear(key notice.Key) push.Clear {
	return push.Clear{
		Host: "host-a", Design: key.Design, DesignEpic: key.DesignEpic, DesignContract: key.DesignContract,
		DesignQuestion: key.DesignQuestion, DesignStep: key.DesignStep, Seen: designTestAt,
	}
}

// designTestRow returns the row a design key's push stores at designTestAt.
func designTestRow(key notice.Key) store.PushedRow {
	return store.PushedRow{
		Design: key.Design, DesignEpic: key.DesignEpic, DesignContract: key.DesignContract,
		DesignQuestion: key.DesignQuestion, DesignStep: key.DesignStep, Time: designTestAt,
	}
}

func TestDesignPushRowNotifyStoresAndSends(t *testing.T) {
	const at = 1700000000
	ctx := context.Background()
	for _, key := range designTestKeys() {
		t.Run(key.DesignEpic+key.DesignContract+key.DesignQuestion+key.DesignStep, func(t *testing.T) {
			s := openStore(ctx, t, filepath.Join(t.TempDir(), "orrery.db"))
			clk := &clock{at: time.Unix(at, 0)}
			sender := &fakeSender{}
			n := newTestNotices(sender, clk.now, slog.New(slog.DiscardHandler))

			n.Attach(ctx, s)
			n.Notify(ctx, key, build(push.Notification{Summary: "design: question"}), nil)
			n.Wait()

			wantCalls(t, sender.snapshot(), call{kind: "publish", note: designTestNote(key)})
			wantRows(t, storedPushes(ctx, t, s), designTestRow(key))
		})
	}
}

func TestDesignPushRowSeenClearsAndDeletes(t *testing.T) {
	const at = 1700000000
	ctx := context.Background()
	for _, key := range designTestKeys() {
		t.Run(key.DesignEpic+key.DesignContract+key.DesignQuestion+key.DesignStep, func(t *testing.T) {
			s := openStore(ctx, t, filepath.Join(t.TempDir(), "orrery.db"))
			clk := &clock{at: time.Unix(at, 0)}
			sender := &fakeSender{}
			n := newTestNotices(sender, clk.now, slog.New(slog.DiscardHandler))

			n.Attach(ctx, s)
			n.Notify(ctx, key, build(push.Notification{Summary: "design: question"}), nil)
			n.Wait()

			n.Seen(ctx, key, at-1)
			n.Wait()
			wantCalls(t, sender.snapshot(), call{kind: "publish", note: designTestNote(key)})
			wantRows(t, storedPushes(ctx, t, s), designTestRow(key))

			n.Seen(ctx, key, at)
			n.Wait()
			wantCalls(t, sender.snapshot(),
				call{kind: "publish", note: designTestNote(key)},
				call{kind: "clear", clear: designTestClear(key)},
			)
			wantRows(t, storedPushes(ctx, t, s))
		})
	}
}

func TestDesignPushRowRestartClearsOnSeen(t *testing.T) {
	const at = 1700000000
	ctx := context.Background()
	for _, key := range designTestKeys() {
		t.Run(key.DesignEpic+key.DesignContract+key.DesignQuestion+key.DesignStep, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "orrery.db")
			clk := &clock{at: time.Unix(at, 0)}
			sender := &fakeSender{}

			storetest.Seed(t, path)
			before, err := store.Open(ctx, path, storetest.NoSync())
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			first := newTestNotices(sender, clk.now, slog.New(slog.DiscardHandler))
			first.Attach(ctx, before)
			first.Notify(ctx, key, build(push.Notification{Summary: "design: question"}), nil)
			first.Wait()
			if err := before.Close(); err != nil {
				t.Fatalf("Close before restart: %v", err)
			}

			after := openStore(ctx, t, path)
			restarted := newTestNotices(sender, clk.now, slog.New(slog.DiscardHandler))
			restarted.Attach(ctx, after)

			restarted.Seen(ctx, key, at-1)
			restarted.Wait()
			wantCalls(t, sender.snapshot(), call{kind: "publish", note: designTestNote(key)})
			wantRows(t, storedPushes(ctx, t, after), designTestRow(key))

			restarted.Seen(ctx, key, at)
			restarted.Wait()
			wantCalls(t, sender.snapshot(),
				call{kind: "publish", note: designTestNote(key)},
				call{kind: "clear", clear: designTestClear(key)},
			)
			wantRows(t, storedPushes(ctx, t, after))
		})
	}
}
