package delivery

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestCommandWakeFirstSubmission(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	var pending []string
	var changed int
	// Reconnect on every operation, including the first await.
	run := func(q *v1.RunCommandRequest) string {
		t.Helper()
		c := New(nil, nil, root, "local", nil, nil)
		c.CommandPending = func(_ context.Context, actor, operation string) error {
			pending = append(pending, actor+"/"+operation)
			return nil
		}
		c.CommandChanged = func() { changed++ }
		got, err := c.runCommand(t.Context(), "actor", "local", dir, q)
		if err != nil {
			t.Fatal(err)
		}
		return got.Phase
	}
	q := &v1.RunCommandRequest{OperationId: "async", Argv: []string{"false"}}
	run(q)
	if !slices.Equal(pending, []string{"actor/async"}) || changed != 0 {
		t.Fatalf("before dispatch pending %v, changed %d", pending, changed)
	}
	run(q)
	if phase := run(&v1.RunCommandRequest{OperationId: "async", Await: true}); phase != failed || changed != 1 {
		t.Fatalf("await %s, changed %d", phase, changed)
	}
	run(q)
	q = &v1.RunCommandRequest{OperationId: "sync", Argv: []string{"true"}, Await: true}
	if phase := run(q); phase != passed {
		t.Fatal(phase)
	}
	q.Await = false
	run(q)
	run(&v1.RunCommandRequest{OperationId: "sync"})
	if !slices.Equal(pending, []string{"actor/async"}) {
		t.Fatalf("replay changed obligations %v", pending)
	}
}

func checkWakePhase(ctx context.Context, t *testing.T, c *Controller, actor, op, want string) {
	t.Helper()
	phase, _, err := c.WakeCommandResult(ctx, actor, op)
	if err != nil || phase != want {
		t.Errorf("%s/%s phase %q, want %q: %v", actor, op, phase, want, err)
	}
}

func TestCommandWakeRecovery(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	ctx := t.Context()
	c := New(nil, nil, root, "local", nil, nil)
	c.CommandPending = func(context.Context, string, string) error { return context.Canceled }
	q := &v1.RunCommandRequest{OperationId: "lost", Argv: []string{"true"}}
	if _, err := c.runCommand(ctx, "actor", "local", dir, q); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost registration: %v", err)
	}
	checkWakePhase(ctx, t, c, "actor", "lost", pending)
	if _, _, err := c.WakeCommandResult(ctx, "other", "lost"); err == nil {
		t.Fatal("foreign command visible")
	}
	var calls []string
	for range 2 {
		c = New(nil, nil, root, "local", nil, nil)
		c.CommandPending = func(ctx context.Context, actor, operation string) error {
			checkWakePhase(ctx, t, c, actor, operation, pending)
			calls = append(calls, actor+"/"+operation)
			return nil
		}
		c.CommandChanged = func() {
			checkWakePhase(ctx, t, c, "actor", "lost", passed)
			calls = append(calls, "changed")
		}
		c.resumeCommands(ctx)
		c.Wait()
		c.retryCommands(ctx, true)
		c.Wait()
		if !slices.Equal(calls, []string{"actor/lost", "changed"}) {
			t.Fatalf("after restart %v", calls)
		}
	}
}

func TestCommandWakeDetachedWorker(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	c := New(nil, nil, root, "local", nil, nil)
	c.CommandPending = func(context.Context, string, string) error { return nil }
	ctx := t.Context()
	q := &v1.RunCommandRequest{OperationId: "detach", Argv: []string{"true"}}
	got, err := c.runCommand(ctx, "actor", "local", dir, q)
	if err != nil {
		t.Fatal(err)
	}
	spool := c.planDir(got.Execution)
	if err = mark(spool, "accepted"); err != nil {
		t.Fatal(err)
	}
	checkWakePhase(ctx, t, c, "actor", "detach", running)
	// The worker leaves an unverifiable receipt while the controller is down.
	if err = persist(filepath.Join(spool, receiptFile), &receipt{Execution: "other"}); err != nil {
		t.Fatal(err)
	}
	c = New(nil, nil, root, "local", nil, nil)
	c.CommandPending = func(context.Context, string, string) error {
		t.Error("registered twice")
		return nil
	}
	var kicks int
	c.CommandChanged = func() { kicks++ }
	c.resumeCommands(ctx)
	c.Wait()
	checkWakePhase(ctx, t, c, "actor", "detach", uncertain)
	if kicks != 1 {
		t.Fatalf("kicks %d", kicks)
	}
}

func TestCommandWakeShared(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	ctx := t.Context()
	var calls []string
	f.CommandPending = func(ctx context.Context, actor, operation string) error {
		checkWakePhase(ctx, t, f.Controller, actor, operation, pending)
		calls = append(calls, actor+"/"+operation)
		return nil
	}
	f.CommandChanged = func() { calls = append(calls, "changed") }
	submit := func(actor, op string, await bool) *v1.RunCommandResponse {
		t.Helper()
		q := &v1.RunCommandRequest{
			OperationId: op, Argv: []string{"true"}, Reuse: true, Await: await,
			Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512},
		}
		got, err := f.runCommand(ctx, actor, f.host, f.repo, q)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	a := f.state(t).attempt("first")
	for _, actor := range []string{"left", "right"} {
		got := submit(actor, "same", false)
		if got.Placement.GetOutcome() != joinedRun || got.Placement.Original != a.Execution {
			t.Fatalf("join %v", got)
		}
	}
	cancel := &v1.RunCommandRequest{OperationId: "same", Cancel: true}
	if _, err := f.runCommand(ctx, "left", "moved", "/moved", cancel); err != nil {
		t.Fatal(err)
	}
	checkWakePhase(ctx, t, f.Controller, "left", "same", stopped)
	checkWakePhase(ctx, t, f.Controller, "right", "same", pending)
	_, _, r := physicalResult(t, f, a)
	publishPassed(t, f, a)
	if err := f.writeReceipt(f.spool(a), r); err != nil {
		t.Fatal(err)
	}
	if err := f.resumePlan(ctx, "@"+sessionCommandID("right", "same")); err != nil {
		t.Fatal(err)
	}
	checkWakePhase(ctx, t, f.Controller, "right", "same", passed)
	if got := submit("right", "hit", false); got.Placement.GetOutcome() != reusedRun || got.Phase != passed {
		t.Fatalf("immediate hit %v", got)
	}
	checkWakePhase(ctx, t, f.restarted(), "right", "hit", passed)
	submit("right", "hit", true)
	want := []string{"left/same", "right/same", "changed", "changed", "right/hit", "changed"}
	if !slices.Equal(calls, want) {
		t.Fatalf("shared consumers %v, want %v", calls, want)
	}
	submit("right", "sync", true)
	submit("right", "sync", false)
	if slices.Contains(calls, "right/sync") {
		t.Fatalf("sync consumer registered %v", calls)
	}
}

func TestCommandWakePlanRegistrationRestart(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	ctx := t.Context()
	f.CommandPending = func(context.Context, string, string) error { return context.Canceled }
	q := &v1.RunCommandRequest{
		OperationId: "missed", Argv: []string{"true"}, Reuse: true,
		Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512},
	}
	if _, err := f.runCommand(ctx, "actor", f.host, f.repo, q); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost registration: %v", err)
	}
	// The shared result became available before this consumer reconnected.
	a := f.state(t).attempt("first")
	_, _, r := physicalResult(t, f, a)
	publishPassed(t, f, a)
	if err := f.writeReceipt(f.spool(a), r); err != nil {
		t.Fatal(err)
	}
	f.closeSharing(ctx)
	f.Controller = f.restarted()
	f.openSharing(ctx)
	var calls []string
	f.CommandPending = func(_ context.Context, actor, operation string) error {
		calls = append(calls, actor+"/"+operation)
		return nil
	}
	f.CommandChanged = func() { calls = append(calls, "changed") }
	f.resumeCommands(ctx)
	f.Wait()
	checkWakePhase(ctx, t, f.Controller, "actor", "missed", passed)
	if !slices.Equal(calls, []string{"actor/missed", "changed"}) {
		t.Fatalf("recovered calls %v", calls)
	}
}

func TestCommandWakeDirectCancel(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	ctx := t.Context()
	c := New(nil, nil, root, "local", nil, nil)
	var calls []string
	c.CommandPending = func(_ context.Context, actor, op string) error {
		calls = append(calls, actor+"/"+op)
		return nil
	}
	c.CommandChanged = func() { calls = append(calls, "changed") }
	q := &v1.RunCommandRequest{OperationId: "stop", Argv: []string{"true"}}
	if _, err := c.runCommand(ctx, "actor", "local", dir, q); err != nil {
		t.Fatal(err)
	}
	cancel := &v1.RunCommandRequest{OperationId: q.OperationId, Cancel: true}
	if _, err := c.runCommand(ctx, "actor", "moved", "/moved", cancel); err != nil {
		t.Fatal(err)
	}
	checkWakePhase(ctx, t, c, "actor", "stop", running)
	c.retryCommands(ctx, false)
	c.Wait()
	checkWakePhase(ctx, t, c, "actor", "stop", stopped)
	if !slices.Equal(calls, []string{"actor/stop", "changed"}) {
		t.Fatalf("cancel calls %v", calls)
	}
}
