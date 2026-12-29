package delivery

import (
	"context"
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
	fresh := t.TempDir()
	f.shell(t, "git clone -q . "+fresh)
	worker, stop := context.WithCancel(t.Context())
	f.Start(worker)
	t.Cleanup(func() { stop(); f.Wait() })
	ctx := t.Context()
	q := &v1.RunCommandRequest{
		OperationId: "one",
		Argv:        []string{"git", "rev-parse", "HEAD"},
		Schedule:    &v1.Schedule{Cpus: 1, MemoryMib: 512},
	}
	first, err := f.runCommand(ctx, "actor", f.host, fresh, q)
	if err != nil || first.Placement == nil {
		t.Fatalf("submission %v: %v", first, err)
	}
	q.Schedule.Cpus++
	if _, err = f.runCommand(ctx, "actor", f.host, fresh, q); err == nil {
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
	s := f.state(t)
	if err := f.configure(ctx, s, &v1.ProjectRecipe{Activate: hostTools}, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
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
	a := f.state(t).attempt("first")
	run := func(id string, reuse bool) *v1.RunCommandResponse {
		t.Helper()
		q := &v1.RunCommandRequest{
			OperationId: id,
			Argv:        []string{"true"},
			Reuse:       reuse,
			Schedule:    &v1.Schedule{Cpus: 1, MemoryMib: 512},
		}
		got, err := f.runCommand(t.Context(), "actor", f.host, f.repo, q)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := run("join", true); got.Placement.GetOutcome() != joinedRun || got.Placement.Original != a.Execution {
		t.Fatal(got)
	}
	_, _, r := physicalResult(t, f, a)
	publishPassed(t, f, a)
	if err := f.writeReceipt(f.spool(a), r); err != nil {
		t.Fatal(err)
	}
	if got := run(
		"hit",
		true,
	); got.Placement.GetOutcome() != reusedRun || got.Placement.Original != a.Execution ||
		got.Phase != passed {
		t.Fatal(got)
	}
	if got := run(
		"fresh",
		false,
	); got.Placement.GetOutcome() != ranHere || got.Placement.Original != "" ||
		got.Execution == a.Execution {
		t.Fatal(got)
	}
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
