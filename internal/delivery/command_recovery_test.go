package delivery

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestCommittedPlanRetriesBeforeFirstAdvance(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	ctx := t.Context()
	q := &v1.RunCommandRequest{
		OperationId: "committed", Argv: []string{"true"},
		Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512, Reuse: true},
	}
	var calls []string
	f.CommandPending = func(ctx context.Context, actor, operation string) error {
		checkWakePhase(ctx, t, f.Controller, actor, operation, pending)
		calls = append(calls, actor+"/"+operation)
		return nil
	}
	f.CommandChanged = func() {
		checkWakePhase(ctx, t, f.Controller, "actor", q.OperationId, passed)
		calls = append(calls, "changed")
	}
	// Stop at the plan commit, before the submitting RPC reaches advancePlan.
	id := sessionCommandID("actor", q.OperationId)
	if _, err := f.planSession(ctx, "@"+id, "actor", f.host, f.repo, q); err != nil {
		t.Fatal(err)
	}
	a := f.state(t).attempt("first")
	_, _, r := physicalResult(t, f, a)
	publishPassed(t, f, a)
	if err := f.writeReceipt(f.spool(a), r); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.retryCommands(ctx, true)
		f.Wait()
	}
	if !slices.Equal(calls, []string{"actor/committed", "changed"}) {
		t.Fatalf("live recovery calls %v", calls)
	}
}

func TestCommandRecoveryUncertainSettlement(t *testing.T) {
	for _, phase := range []string{"registration", "live", "startup", "settlement"} {
		t.Run(phase, func(t *testing.T) { checkUncertainSettlement(t, phase) })
	}
}

func checkUncertainSettlement(t *testing.T, phase string) {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	var registrations, changes int
	controller := func() *Controller {
		c := New(nil, nil, root, "local", nil, nil)
		c.CommandPending = func(context.Context, string, string) error {
			registrations++
			return nil
		}
		c.CommandChanged = func() { changes++ }
		return c
	}
	c := controller()
	q := &v1.RunCommandRequest{OperationId: "recover", Argv: []string{"true"}}
	id := sessionCommandID("actor", q.OperationId)
	var err error
	if phase == "registration" {
		_, err = c.commandRequest("actor", "local", t.TempDir(), id, q)
	} else {
		_, err = c.runCommand(ctx, "actor", "local", t.TempDir(), q)
	}
	if err != nil {
		t.Fatal(err)
	}
	// An inaccessible spool makes Lstat fail even though no settled marker exists.
	dir := c.planDir(id)
	if phase == "settlement" {
		if err = c.writeReceipt(dir, &receipt{Execution: id, Ended: c.now().UnixMilli()}); err != nil {
			t.Fatal(err)
		}
	}
	saved := filepath.Join(filepath.Dir(dir), "saved")
	if err = os.Rename(dir, saved); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Base(dir), dir); err != nil {
		t.Fatal(err)
	}
	switch phase {
	case "registration":
		if err = c.trackCommand(ctx, id, "actor", q.OperationId, true, false); err == nil {
			t.Error("registration acknowledged during lookup failure")
		}
	case "settlement":
		if err = c.settleCommand(id, "actor"); err == nil {
			t.Error("settlement acknowledged during lookup failure")
		}
	case "startup":
		c = controller()
		c.resumeCommands(ctx)
	default:
		c.retryCommands(ctx, true)
	}
	c.Wait()
	select {
	case <-c.retryScan:
	default:
		t.Error("no recovery requested after uncertain marker read")
	}
	if err = os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(saved, dir); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		c.retryCommands(ctx, true)
		c.Wait()
	}
	checkWakePhase(ctx, t, c, "actor", q.OperationId, passed)
	if registrations != 1 || changes != 1 {
		t.Fatalf("registrations %d changes %d", registrations, changes)
	}
}
