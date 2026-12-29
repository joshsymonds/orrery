package delivery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func directorCommandFixture(t *testing.T) (*captureFixture, context.Context, string, *v1.RunCommandRequest) {
	t.Helper()
	f := captureFromCheck(t, newWakeDesignFixture(t))
	s := f.state(t)
	const actor = "conversation"
	s.DirectorSession = actor
	s.Releases = []*v1.Release{{
		Candidate: "fixed", Destinations: []string{"app"},
		Attempts: []*v1.Effect{{Destination: "app", Confirmed: true}},
	}}
	ctx := commandPeer(t, f.Controller, actor)
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	return f, ctx, actor, &v1.RunCommandRequest{
		DesignId: s.id, Generation: 1, OperationId: "installed",
		Argv: []string{"app", "--version"}, Release: "fixed", Destination: "app",
	}
}

func TestDirectorCommandRefusesProjectSetup(t *testing.T) {
	f := newCaptureFixture(t)
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "builder", Cpus: 2, MemoryMib: 1024},
	)
	s := f.state(t)
	s.Reviews = []*v1.Review{{Candidate: "fixed", Generation: 1, Conclusion: v1.Conclusion_CONCLUSION_ACCEPTED}}
	const actor = "conversation"
	s.DirectorSession = actor
	ctx := commandPeer(t, f.Controller, actor)
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	q := &v1.RunCommandRequest{
		DesignId: s.id, Generation: s.Generation, OperationId: "check", Revision: "fixed",
		Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512},
		OwnerInstruction: "Use scheduling for this project.",
	}
	if _, err := f.RunCommand(ctx, commissionedRequest(actor, q)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("expected project setup refusal, got %v", err)
	}
	if exists(f.planDir(sessionCommandID(actor, q.OperationId)), "request") {
		t.Fatal("refused project setup left a Director command link")
	}
	q.OwnerInstruction = ""
	if _, err := f.RunCommand(ctx, commissionedRequest(actor, q)); err != nil {
		t.Fatalf("Director could not submit without project setup: %v", err)
	}
}

func TestDirectorCommandWake(t *testing.T) {
	f, ctx, actor, q := directorCommandFixture(t)
	var calls []string
	f.CommandPending = func(_ context.Context, session, op string) error {
		calls = append(calls, session+"/"+op)
		return nil
	}
	for range 2 {
		if _, err := f.RunCommand(ctx, commissionedRequest(actor, q)); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(calls, []string{actor + "/" + q.OperationId}) {
		t.Errorf("pending %v", calls)
	}
	c := f.restarted()
	checkCommandResult(t, c, actor, q.OperationId, running, time.Time{})
	checkDirectorScope(t, c, actor, q.OperationId)
	id := sessionCommandID(actor, q.OperationId)
	j, err := readRecord[job](f.planDir(id), "request")
	if err != nil {
		t.Fatal(err)
	}
	if done, failure := f.checkDirectorCommand(ctx, id, j); done || failure != nil {
		t.Fatalf("settled before completion: %v, %v", done, failure)
	}
	f.CommandChanged = func() { calls = append(calls, "changed") }
	f.retryCommands(ctx, false)
	g := f.gate(q.DesignId)
	g.Lock()
	s := f.state(t)
	a := s.attempt(q.OperationId)
	r := &receipt{Execution: a.Execution, Ended: 1730000000789}
	r.Result.ExitCode = 3
	err = f.record(ctx, s, a, r)
	g.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	f.Wait()
	if !slices.Equal(calls, []string{actor + "/" + q.OperationId, "changed"}) {
		t.Fatalf("completion %v", calls)
	}
	checkCommandResult(t, f.restarted(), actor, q.OperationId, failed, time.UnixMilli(r.Ended))
	// A command_end event names only the operation. The read still goes
	// through the current Design access check.
	read := commissionedRequest(actor, &v1.RunCommandRequest{OperationId: q.OperationId, Await: true})
	out, err := f.restarted().RunCommand(ctx, read)
	if err != nil || out.Msg.Phase != failed || out.Msg.GetExitCode() != 3 {
		t.Fatalf("read by operation ID: %v, %v", out, err)
	}
}

func checkDirectorScope(t *testing.T, c *Controller, actor, op string) {
	t.Helper()
	scope, err := c.WakeCommandScope(t.Context(), actor, op)
	if err != nil || !scope {
		t.Fatalf("Director scope %v, %v", scope, err)
	}
	if scope, err = c.WakeCommandScope(t.Context(), "other", op); err == nil || scope {
		t.Fatalf("foreign command scope %v, %v", scope, err)
	}
}

func TestDirectorCommandRecovery(t *testing.T) {
	f, ctx, actor, q := directorCommandFixture(t)
	f.CommandPending = func(context.Context, string, string) error { return context.Canceled }
	if _, err := f.RunCommand(ctx, commissionedRequest(actor, q)); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost registration: %v", err)
	}
	// The Design can finish while this controller is down.
	s := f.state(t)
	a := s.attempt(q.OperationId)
	r := &receipt{Execution: a.Execution, Ended: 1730000000000}
	if err := f.record(ctx, s, a, r); err != nil {
		t.Fatal(err)
	}
	var calls []string
	for range 2 {
		c := f.restarted()
		c.CommandPending = func(ctx context.Context, session, op string) error {
			phase, at, err := c.WakeCommandResult(ctx, session, op)
			if err != nil || phase != passed || at.UnixMilli() != r.Ended {
				t.Errorf("recovered %s at %v: %v", phase, at, err)
			}
			calls = append(calls, session+"/"+op)
			return nil
		}
		c.CommandChanged = func() { calls = append(calls, "changed") }
		c.resumeCommands(ctx)
		c.Wait()
		if !slices.Equal(calls, []string{actor + "/" + q.OperationId, "changed"}) {
			t.Fatalf("recovery %v", calls)
		}
	}
	s.DirectorSession = "successor"
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	read := commissionedRequest(actor, &v1.RunCommandRequest{OperationId: q.OperationId})
	if _, err := f.RunCommand(ctx, read); err == nil {
		t.Fatal("bare read bypassed Director transfer")
	}
	for _, session := range []string{actor, s.DirectorSession} {
		if _, _, err := f.WakeCommandResult(ctx, session, q.OperationId); err == nil {
			t.Fatalf("command visible to %q after transfer", session)
		}
	}
}

func TestDirectorCommandPause(t *testing.T) {
	t.Run("finish while paused", func(t *testing.T) { checkDirectorPause(t, true) })
	t.Run("finish after resume", func(t *testing.T) { checkDirectorPause(t, false) })
}

func checkDirectorPause(t *testing.T, finishPaused bool) {
	t.Helper()
	f, ctx, actor, q := directorCommandFixture(t)
	s := f.state(t)
	s.agreement().AuthorizeWork = true
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	registered := 0
	f.CommandPending = func(context.Context, string, string) error {
		registered++
		return nil
	}
	if _, err := f.RunCommand(ctx, commissionedRequest(actor, q)); err != nil {
		t.Fatal(err)
	}
	s = f.state(t)
	save := func(intent v1.ExecutionIntent) {
		t.Helper()
		if err := s.execution(intent); err != nil {
			t.Fatal(err)
		}
		if err := f.save(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	hidden := func(want connect.Code) {
		t.Helper()
		phase, at, err := f.restarted().WakeCommandResult(ctx, actor, q.OperationId)
		if connect.CodeOf(err) != want || phase != "" || !at.IsZero() {
			t.Errorf("got %q at %v, %v, want no result and %v", phase, at, err, want)
		}
	}
	var kicks int
	f.DesignChanged = func() { kicks++ }
	save(paused)
	hidden(connect.CodeFailedPrecondition)
	if bound, err := f.restarted().WakeCommandScope(ctx, actor, q.OperationId); err != nil || !bound {
		t.Fatalf("lost Director binding during pause: %v", err)
	}
	resume := func() {
		t.Helper()
		kicks = 0
		save(active)
		if kicks != 1 {
			t.Fatalf("resume scheduled %d rechecks", kicks)
		}
	}
	if !finishPaused {
		resume()
		checkCommandResult(t, f.restarted(), actor, q.OperationId, running, time.Time{})
	}
	a := s.attempt(q.OperationId)
	r := &receipt{Execution: a.Execution, Ended: 1730000000012}
	if err := f.record(ctx, s, a, r); err != nil {
		t.Fatal(err)
	}
	changed := 0
	f.CommandChanged = func() { changed++ }
	f.resumeCommands(ctx)
	f.Wait()
	if finishPaused {
		hidden(connect.CodeFailedPrecondition)
		resume()
	}
	if changed != 1 || registered != 1 {
		t.Fatalf("completion kicks %d, registrations %d", changed, registered)
	}
	checkCommandResult(t, f.restarted(), actor, q.OperationId, passed, time.UnixMilli(r.Ended))

	save(paused)
	kicks = 0
	if finishPaused {
		save(withdrawn)
	} else {
		s.DirectorSession = "successor"
		save(paused)
	}
	hidden(connect.CodePermissionDenied)
	if kicks != 1 {
		t.Fatalf("retiring a paused command scheduled %d rechecks", kicks)
	}
}

func TestDirectorCommandIdentity(t *testing.T) {
	f, ctx, actor, q := directorCommandFixture(t)
	f.CommandPending = func(context.Context, string, string) error {
		t.Fatal("registered a rejected command")
		return nil
	}
	q.Release = "unpublished"
	if _, err := f.RunCommand(ctx, commissionedRequest(actor, q)); err == nil {
		t.Fatal("unpublished Release accepted")
	}
	if _, _, err := f.WakeCommandResult(ctx, actor, q.OperationId); err == nil {
		t.Fatal("rejected command visible")
	}
	var registrations []string
	f.CommandPending = func(_ context.Context, session, op string) error {
		registrations = append(registrations, session+"/"+op)
		return nil
	}
	ordinary := &v1.RunCommandRequest{OperationId: q.OperationId, Argv: []string{"true"}}
	out, err := f.runCommand(ctx, actor, f.host, t.TempDir(), ordinary)
	if err != nil {
		t.Fatal(err)
	}
	q.Release = "fixed"
	reject := func() {
		t.Helper()
		if _, failure := f.RunCommand(ctx, commissionedRequest(actor, q)); failure == nil {
			t.Fatal("Design submission overwrote session command")
		}
		s, failure := f.snapshot(ctx, q.DesignId)
		if failure != nil {
			t.Fatal(failure)
		}
		if s.attempt(q.OperationId) != nil {
			t.Fatal("collision dispatched a second command")
		}
		if !slices.Equal(registrations, []string{actor + "/" + ordinary.OperationId}) {
			t.Fatalf("ordinary registrations %v", registrations)
		}
	}
	reject()
	r := &receipt{Execution: out.Execution, Ended: 1730000000000}
	if err = f.writeReceipt(f.planDir(out.Execution), r); err != nil {
		t.Fatal(err)
	}
	if err = f.settleCommand(out.Execution, actor); err != nil {
		t.Fatal(err)
	}
	reject()
	checkCommandResult(t, f.Controller, actor, ordinary.OperationId, passed, time.UnixMilli(r.Ended))
}

func TestDirectorCommandAwaitAndReplay(t *testing.T) {
	f, ctx, actor, q := directorCommandFixture(t)
	f.CommandPending = func(context.Context, string, string) error {
		t.Error("synchronous submission registered")
		return nil
	}
	q.Await = true
	g := f.gate(q.DesignId)
	changed := g.changed
	done := make(chan error, 1)
	go func() {
		out, err := f.RunCommand(ctx, commissionedRequest(actor, q))
		if err == nil && out.Msg.Phase != stopped {
			err = fmt.Errorf("await phase %q", out.Msg.Phase)
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("await returned before command ended: %v", err)
	case <-changed:
	}
	g.Lock()
	s := f.state(t)
	a := s.attempt(q.OperationId)
	cancelAttempt(a, stopped)
	err := f.withdrawn(ctx, s, a, "withdrawn before dispatch")
	g.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	q.Await = false
	if _, err = f.RunCommand(ctx, commissionedRequest(actor, q)); err != nil {
		t.Fatal(err)
	}
	checkCommandResult(t, f.restarted(), actor, q.OperationId, stopped, time.UnixMilli(a.Ended))
}
