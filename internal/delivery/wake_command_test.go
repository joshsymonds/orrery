package delivery

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

func checkCommandResult(t *testing.T, c *Controller, actor, op, want string, at time.Time) {
	t.Helper()
	phase, ended, err := c.WakeCommandResult(t.Context(), actor, op)
	if err != nil || phase != want || !ended.Equal(at) {
		t.Fatalf("%s/%s got %q at %v, want %q at %v: %v", actor, op, phase, ended, want, at, err)
	}
}

func TestWakeCommandResultDirect(t *testing.T) {
	root := t.TempDir()
	c := New(nil, nil, root, "local", nil, nil)
	const actor, op = "caller", "check"
	q := &v1.RunCommandRequest{OperationId: op, Argv: []string{"false"}}
	got, err := c.runCommand(t.Context(), actor, "local", t.TempDir(), q)
	if err != nil {
		t.Fatal(err)
	}
	checkCommandResult(t, c, actor, op, pending, time.Time{})
	if scope, err := c.WakeCommandScope(t.Context(), actor, op); err != nil || scope {
		t.Fatalf("ordinary scope %v, %v", scope, err)
	}
	r := &receipt{Execution: got.Execution, Ended: 1730000000123}
	r.Result.ExitCode = 7
	if err = c.writeReceipt(c.planDir(got.Execution), r); err != nil {
		t.Fatal(err)
	}
	c = New(nil, nil, root, "local", nil, nil)
	checkCommandResult(t, c, actor, op, failed, time.UnixMilli(r.Ended))
	if _, _, err = c.WakeCommandResult(t.Context(), "other", op); err == nil {
		t.Fatal("foreign receipt visible")
	}
}

func TestWakeCommandResultScheduled(t *testing.T) {
	root := t.TempDir()
	c := New(nil, nil, root, "local", nil, nil)
	const actor, op = "caller", "cached"
	dir := c.planDir(sessionCommandID(actor, op))
	if err := holder.PrepareDir(dir); err != nil {
		t.Fatal(err)
	}
	// The physical result predates this consumer. Placement can be on hold before it reuses that result.
	a := &v1.CommandAttempt{Actor: actor, Status: status(blocked, "waiting", op, 100)}
	p := sessionPlan{Request: &v1.RunCommandRequest{OperationId: op}, Attempt: a}
	if err := persist(filepath.Join(dir, planFile), p); err != nil {
		t.Fatal(err)
	}
	checkCommandResult(t, c, actor, op, pending, time.Time{})
	if scope, err := c.WakeCommandScope(t.Context(), actor, op); err != nil || scope {
		t.Fatalf("ordinary scope %v, %v", scope, err)
	}
	a.Ended = 1730000000456
	a.Status = status(passed, "reused", op, a.Ended)
	a.Placement = &v1.ProcessPlacement{Outcome: reusedRun, OriginalEnded: a.Ended - 5000}
	if err := persist(filepath.Join(dir, planFile), p); err != nil {
		t.Fatal(err)
	}
	checkCommandResult(t, c, actor, op, passed, time.UnixMilli(a.Ended))
}

func TestWakeDirectorSchedulerReads(t *testing.T) {
	f, ctx, actor, q := directorCommandFixture(t)
	now := time.Now()
	if err := f.db.ApplyEngine(ctx, []store.EngineOp{store.EngineAdd{ID: actor, ManagedGoals: true}}, now); err != nil {
		t.Fatal(err)
	}
	var sent []string
	goals := enginehost.Goals{
		DB: f.db, StateDir: filepath.Dir(f.root), Logger: f.log, Wake: func() {},
		Command: f.WakeCommandResult, CommandScope: f.WakeCommandScope, CommandPass: f.NewWakeCommandCache(),
		DeliverEvent: func(_ context.Context, req enginehost.DeliverRequest) error {
			sent = append(sent, req.PromptID)
			return enginehost.ErrSessionBusy
		},
	}
	f.CommandPending = goals.CommandPending
	for _, id := range []string{"A", "B", "C", "D"} {
		q.OperationId = id
		if _, err := f.RunCommand(ctx, commissionedRequest(actor, q)); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"B", "C"} {
		r := connect.NewRequest(&v1.ApplyGoalRequest{Tool: "wake_when",
			Arguments: fmt.Sprintf(`{"id":"A%s","mode":"all","commands":["A","%s"]}`, id, id)})
		r.Header().Set(protocol.HeaderSession, actor)
		if _, err := goals.ApplyGoal(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	pass := func() {
		t.Helper()
		if next := goals.Pass(ctx, now); !next.IsZero() {
			t.Fatalf("unexpected retry %v", next)
		}
	}
	finish := func(id string) {
		t.Helper()
		s, err := f.load(ctx, q.DesignId)
		if err != nil {
			t.Fatal(err)
		}
		a := s.attempt(id)
		if err := f.record(ctx, s, a, &receipt{Execution: a.Execution, Ended: now.UnixMilli()}); err != nil {
			t.Fatal(err)
		}
	}
	finish("A")
	pass()
	before := f.writes.Reads("GetDelivery")
	pass()
	pass()
	if reads := f.writes.Reads("GetDelivery") - before; reads != 0 {
		t.Errorf("unchanged scheduler passes read %d Design snapshots", reads)
	}
	if len(sent) != 0 {
		t.Fatal(sent)
	}
	finish("B")
	before = f.writes.Reads("GetDelivery")
	pass()
	// One shared read of the new version, then an independent authority
	// check for each of the two results about to be disclosed.
	if reads := f.writes.Reads("GetDelivery") - before; reads != 3 {
		t.Errorf("after B ended got %d snapshots, want one evaluation and two fresh confirmations", reads)
	}
	if len(sent) != 1 || sent[0] != "wake:AB" {
		t.Fatalf("after B ended: %v", sent)
	}
	s := f.state(t)
	s.DirectorSession = "successor"
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	pass()
	if len(sent) != 1 {
		t.Fatalf("disclosed after transfer: %v", sent)
	}
}
