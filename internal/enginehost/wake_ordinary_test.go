package enginehost

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/wake"
)

func TestWakeOrdinaryCommandGroup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, args, first string
	}{
		{"commands", `{"id":"both","mode":"all","commands":["lint","build"]}`, "command:lint"},
		{"mixed", `{"id":"both","mode":"all","steps":["step-1"],"commands":["build"]}`, callerStepEvent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, _ := openStore(t)
			ctx, now := t.Context(), fixedClock()
			const actor = "legacy"
			addSessions(t, db, actor)
			states := map[string]string{"build": "running"}
			var sent []string
			c := Goals{
				DB: db, Wake: func() {},
				Command: func(_ context.Context, session, id string) (string, time.Time, error) {
					if session != actor || states[id] == "" {
						t.Fatalf("unexpected command lookup %s/%s", session, id)
					}
					return states[id], now, nil
				},
				DeliverEvent: func(ctx context.Context, r DeliverRequest) error {
					sent = append(sent, r.PromptID)
					return startWakePrompt(ctx, db, r, now)
				},
			}
			if tc.first == callerStepEvent {
				addEndedCallerStep(t, db, store.Caller{Session: actor}, "green")
			} else {
				states["lint"] = "failed"
			}
			for id := range states {
				if err := c.CommandPending(ctx, actor, id); err != nil {
					t.Fatal(err)
				}
			}
			register := func() {
				t.Helper()
				msg := &v1.ApplyGoalRequest{Tool: "wake_when", Arguments: tc.args}
				if _, err := c.wakeRPC(ctx, actor, msg); err != nil {
					t.Fatal(err)
				}
			}
			register()
			if _, err := c.passWakes(ctx, now); err != nil || len(sent) != 0 {
				t.Fatalf("before build finished: %v, %v", sent, err)
			}
			if owed, err := db.OwedStepEnds(ctx); err != nil || len(owed) != 0 {
				t.Fatalf("uncovered ends %v, %v", owed, err)
			}
			states["build"] = "passed"
			for range 2 {
				if _, err := c.passWakes(ctx, now); err != nil {
					t.Fatal(err)
				}
			}
			register()
			if !slices.Equal(sent, []string{"wake:both"}) {
				t.Fatalf("delivered %v", sent)
			}
			for _, ref := range []string{tc.first, "command:build"} {
				if marked, err := db.CallerEventMarked(ctx, ref, actor); err != nil || !marked {
					t.Errorf("missing receipt for %s: %v", ref, err)
				}
			}
		})
	}
}

func TestWakeOrdinaryCommandAuthority(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "legacy"
	addSessions(t, db, actor, "other")
	denied := errors.New("command access withdrawn")
	c := Goals{
		DB: db, Wake: func() {},
		CommandScope: func(_ context.Context, _, id string) (bool, error) {
			return id == "private", nil
		},
		Command: func(_ context.Context, _, id string) (string, time.Time, error) {
			if id == "private" {
				return "", time.Time{}, denied
			}
			return "passed", now, nil
		},
	}
	for _, id := range []string{"build", "private"} {
		if err := c.CommandPending(ctx, actor, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.CommandPending(ctx, "other", "foreign"); err != nil {
		t.Fatal(err)
	}
	at := now.Add(time.Hour).Format(time.RFC3339)
	for _, req := range []wake.Request{
		{ID: "timer", Commands: []string{"build"}, At: at},
		{ID: "design", Commands: []string{"build"}, DesignID: "D"},
		{ID: "goal", Commands: []string{"build"}, ReconsiderAt: at},
		{ID: "sync", Commands: []string{"build", "sync"}},
		{ID: "foreign", Commands: []string{"foreign"}},
	} {
		if _, err := c.wakeAction(ctx, actor, "wake_when", req); err == nil {
			t.Errorf("accepted %+v", req)
		}
	}
	req := wake.Request{ID: "revoked", Commands: []string{"build", "private"}}
	if _, err := c.wakeAction(ctx, actor, "wake_when", req); !errors.Is(err, denied) {
		t.Errorf("expected live command denial, got %v", err)
	}
}
