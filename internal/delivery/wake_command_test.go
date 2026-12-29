package delivery

import (
	"path/filepath"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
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

func TestWakeCommandScope(t *testing.T) {
	f, ctx, actor, q := directorCommandFixture(t)
	if _, err := f.RunCommand(ctx, commissionedRequest(actor, q)); err != nil {
		t.Fatal(err)
	}
	c := f.restarted()
	scope, err := c.WakeCommandScope(ctx, actor, q.OperationId)
	if err != nil || !scope {
		t.Fatalf("Director scope %v, %v", scope, err)
	}
	if scope, err = c.WakeCommandScope(ctx, "other", q.OperationId); err == nil || scope {
		t.Fatalf("foreign command scope %v, %v", scope, err)
	}
}
