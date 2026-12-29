package delivery

import (
	"context"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestScheduledConversation(t *testing.T) {
	f := newCaptureFixture(t)
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
	)
	worker, stop := context.WithCancel(t.Context())
	f.Start(worker)
	t.Cleanup(func() { stop(); f.Wait() })
	ctx := t.Context()
	q := &v1.RunCommandRequest{
		OperationId: "one",
		Argv:        []string{"git", "rev-parse", "HEAD"},
		Schedule:    &v1.Schedule{Cpus: 1, MemoryMib: 512},
	}
	first, err := f.runCommand(ctx, "actor", f.host, f.repo, q)
	if err != nil || first.Placement == nil {
		t.Fatalf("submission %v: %v", first, err)
	}
	q.Schedule.Cpus++
	if _, err = f.runCommand(ctx, "actor", f.host, f.repo, q); err == nil {
		t.Fatal("changed reservation accepted")
	}
	read := &v1.RunCommandRequest{OperationId: "one", Await: true}
	if _, err = f.runCommand(ctx, "other", f.host, f.repo, read); err == nil {
		t.Fatal("read another session's command")
	}
	result, err := f.runCommand(ctx, "actor", "moved", "/moved", read)
	if err != nil || result.Phase != passed || result.Host != "builder" || result.Output != f.base+"\n" ||
		result.Placement.GetOutcome() != ranHere {
		t.Fatalf("await %v: %v", result, err)
	}
	replay, err := f.restarted().runCommand(ctx, "actor", "moved", "/moved", read)
	if err != nil || replay.Execution != result.Execution || replay.Output != result.Output {
		t.Fatalf("replay %v: %v", replay, err)
	}
}

func TestScheduledHostPin(t *testing.T) {
	f := newCaptureFixture(t)
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
	)
	ctx := t.Context()
	n := &v1.Schedule{Cpus: 1, MemoryMib: 512}
	if _, err := f.capture(
		ctx,
		f.Controller,
		engineer,
		"pin",
		&v1.Capture{Argv: []string{"true"}, Schedule: n, Host: "builder"},
	); err != nil {
		t.Fatal(err)
	}
	a := f.state(t).attempt("pin")
	o, err := readRecord[order](f.spool(a), orderFile)
	if err != nil || len(o.Request.Hosts) != 1 || o.Request.Hosts[0] != "builder" {
		t.Fatalf("pin %v: %v", o, err)
	}
	key := isolationOf(o.Request)
	o.Request.Hosts = nil
	if key == isolationOf(o.Request) {
		t.Fatal("pin absent from equivalence")
	}
}

func TestScheduleBeforeAdmission(t *testing.T) {
	f := newCaptureFixture(t)
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
	)
	q := &v1.RunCommandRequest{OperationId: "queued", Argv: []string{"false"}, Reuse: true}
	if _, err := f.runCommand(t.Context(), "actor", f.host, f.repo, q); err == nil {
		t.Fatal("reuse silently ignored without scheduler")
	}
	q.Schedule = &v1.Schedule{Cpus: 1, MemoryMib: 512}
	if _, err := f.runCommand(t.Context(), "actor", f.host, f.repo, q); err != nil {
		t.Fatal(err)
	}
	q = &v1.RunCommandRequest{OperationId: q.OperationId, Cancel: true}
	got, err := f.restarted().runCommand(t.Context(), "actor", f.host, f.repo, q)
	if err != nil || got.Phase != stopped {
		t.Fatalf("cancel %v: %v", got, err)
	}
}

func TestConversationSharesWithEngineer(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	ctx := t.Context()
	var calls []string
	f.CommandPending = func(ctx context.Context, actor, operation string) error {
		checkWakePhase(ctx, t, f.Controller, actor, operation, pending)
		calls = append(calls, actor+"/"+operation)
		return nil
	}
	// A wake check must be able to read the terminal result as soon as it is signaled.
	expectChange := func(actor, op, phase string) {
		f.CommandChanged = func() {
			checkWakePhase(ctx, t, f.Controller, actor, op, phase)
			calls = append(calls, "changed")
		}
	}
	checkCalls := func(want ...string) {
		t.Helper()
		if !slices.Equal(calls, want) {
			t.Errorf("wake calls %v, want %v", calls, want)
		}
		calls = nil
	}
	run := func(actor, op string, reuse, await bool) *v1.RunCommandResponse {
		t.Helper()
		q := &v1.RunCommandRequest{
			OperationId: op, Argv: []string{"true"}, Reuse: reuse, Await: await,
			Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512},
		}
		got, err := f.runCommand(ctx, actor, f.host, f.repo, q)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	a := f.state(t).attempt("first")

	expectChange("left", "same", stopped)
	for _, actor := range []string{"left", "right"} {
		got := run(actor, "same", true, false)
		if got.Placement.GetOutcome() != joinedRun || got.Placement.Original != a.Execution {
			t.Fatalf("join %v", got)
		}
		checkCalls(actor + "/same")
	}
	cancel := &v1.RunCommandRequest{OperationId: "same", Cancel: true}
	if _, err := f.runCommand(ctx, "left", "moved", "/moved", cancel); err != nil {
		t.Fatal(err)
	}
	checkWakePhase(ctx, t, f.Controller, "right", "same", pending)
	checkCalls("changed")

	expectChange("right", "same", passed)
	_, _, r := physicalResult(t, f, a)
	publishPassed(t, f, a)
	if err := f.writeReceipt(f.spool(a), r); err != nil {
		t.Fatal(err)
	}
	if err := f.resumePlan(ctx, "@"+sessionCommandID("right", "same")); err != nil {
		t.Fatal(err)
	}
	checkCalls("changed")

	expectChange("right", "hit", passed)
	hit := run("right", "hit", true, false)
	if hit.Placement.GetOutcome() != reusedRun || hit.Placement.Original != a.Execution || hit.Phase != passed {
		t.Fatalf("immediate hit %v", hit)
	}
	checkCalls("right/hit", "changed")
	restarted := f.restarted()
	checkWakePhase(ctx, t, restarted, "left", "same", stopped)
	checkWakePhase(ctx, t, restarted, "right", "same", passed)
	checkWakePhase(ctx, t, restarted, "right", "hit", passed)
	run("right", "hit", true, true)
	checkCalls()

	// A synchronous consumer owes no registration, even on asynchronous replay.
	f.CommandChanged = nil
	run("right", "sync", true, true)
	run("right", "sync", true, false)
	checkCalls()

	fresh := run("right", "fresh", false, false)
	if fresh.Placement.GetOutcome() != ranHere || fresh.Placement.Original != "" || fresh.Execution == a.Execution {
		t.Fatalf("fresh run %v", fresh)
	}
	checkCalls("right/fresh")
}

// A remote session's checkout and the controller's source can have different
// paths. Only a recorded mapping connects the two, even if the paths match.
func TestScheduledRemoteSession(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
	)
	q := &v1.RunCommandRequest{
		OperationId: "remote",
		Argv:        []string{"true"},
		Schedule:    &v1.Schedule{Cpus: 1, MemoryMib: 512},
	}
	if _, err := f.runCommand(ctx, "actor", "builder", f.repo, q); err == nil {
		t.Fatal("a same-named remote checkout inherited the controller's grant")
	}
	s := f.state(t)
	i := s.invocation(engineer)
	i.Host = "builder"
	i.Workspace = t.TempDir()
	f.shell(t, "git worktree add --detach "+i.Workspace+" HEAD")
	recipe := s.Environment.Recipe
	recipe.Export = []string{"EXAMPLE_VALUE"}
	recipe.Bindings = map[string]string{"EXAMPLE_VALUE": "private"}
	if err := f.configure(ctx, s, recipe, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	got, err := f.runCommand(ctx, "actor", "builder", i.Workspace, q)
	if err != nil {
		t.Fatal(err)
	}
	o, err := readRecord[order](f.flightDir(got.Execution), orderFile)
	if err != nil || !o.Remote || o.Source.Pack == "" || o.Request.Project != projectOf(s.Environment) {
		t.Fatal(o, err)
	}
	p, err := f.approvedProfile(o.Environment)
	if err != nil || len(p.Values) != 0 || len(p.Files) != 0 {
		t.Fatal("ordinary job needs a public profile", err)
	}
}
