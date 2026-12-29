package delivery

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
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

// Identical path strings on different nodes are different checkouts.
// A mapped workspace uses the approved public environment of its source.
func TestScheduledRemoteSession(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	nodes := fleettest.StartHosts(t, fleettest.Options{RunCommand: idleNode}, "builder")
	f.root = filepath.Join(nodes.Roots["builder"], "delivery")
	f.steps = placementSteps(nodes.Hosts)
	q := &v1.RunCommandRequest{
		OperationId: "remote",
		Argv:        []string{"true"},
		Schedule:    &v1.Schedule{Cpus: 1, MemoryMib: 512},
	}
	s := f.state(t)
	if err := f.configure(ctx, s, &v1.ProjectRecipe{Activate: hostTools}, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	main := s.Environment
	linked := t.TempDir()
	f.shell(t, "git worktree add --detach "+linked+" HEAD")
	s.agreement().Repository = linked
	recipe := &v1.ProjectRecipe{Activate: hostTools}
	recipe.Export = []string{"EXAMPLE_VALUE"}
	recipe.Bindings = map[string]string{"EXAMPLE_VALUE": "private"}
	if err := f.configure(ctx, s, recipe, ""); err != nil {
		t.Fatal(err)
	}
	i := s.invocation(engineer)
	start := enginehost.StepStart{Host: "builder"}
	if err := f.placeRole(ctx, s, i, &start); err != nil {
		t.Fatal(err)
	}
	i.Host, i.Workspace = start.Host, start.Workspace
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	// The public integration journey waits for a worker. Inspect the actual
	// order here before admission, including the worktree-specific payer.
	q.Host = "builder"
	got, err := f.runCommand(ctx, "actor", "builder", f.repo, q)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := readRecord[order](f.flightDir(got.Execution), orderFile)
	if err != nil || remote.Request.Project == projectOf(main) || remote.Environment == main.Version {
		t.Fatal(remote, err)
	}
	q.OperationId = "mapped"
	got, err = f.runCommand(ctx, "actor", "builder", i.Workspace, q)
	if err != nil {
		t.Fatal(err)
	}
	o, err := readRecord[order](f.flightDir(got.Execution), orderFile)
	if err != nil || !o.Remote || o.Source.Pack == "" || o.Request.Project != projectOf(s.Environment) {
		t.Fatal(o, err)
	}
	p, err := f.approvedProfile(o.Environment)
	if err != nil || len(p.Values) != 0 || len(p.Files) != 0 || p.Source != sourceKey(s.Environment) ||
		p.Source == sourceKey(main) || policyKey(o.Request) != p.Source {
		t.Error("ordinary job needs the linked public profile and its own account", err)
	}
	before := snapshotPacks(t, f.root)
	if err := os.Rename(i.Workspace, i.Workspace+"-old"); err != nil {
		t.Fatal(err)
	}
	f.shell(t, "git clone -q . "+i.Workspace)
	q.OperationId = "replacement"
	if _, err = f.runCommand(
		ctx,
		"actor",
		"builder",
		i.Workspace,
		q,
	); err == nil ||
		!strings.Contains(err.Error(), "remote workspace identity") {
		t.Fatal("expected a stale mapping, got", err)
	}
	if after := snapshotPacks(t, f.root); len(after) != len(before) {
		t.Error("rejected snapshot retained packs", after)
	}
}

func TestScheduledGitIdentity(t *testing.T) {
	f := newCaptureFixture(t)
	root := t.TempDir()
	clone, moved, linked := filepath.Join(root, "repo"), filepath.Join(root, "moved"), filepath.Join(root, "linked")
	f.shell(t, "git clone -q . "+clone)
	project := func(dir string) *order {
		t.Helper()
		q := &v1.RunCommandRequest{
			OperationId: dir,
			Argv:        []string{"true"},
			Schedule:    &v1.Schedule{Cpus: 1, MemoryMib: 512},
		}
		got, err := f.runCommand(t.Context(), "actor", f.host, dir, q)
		if err != nil {
			t.Fatal(err)
		}
		o, err := readRecord[order](f.flightDir(got.Execution), orderFile)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	first := project(clone)
	if err := os.Rename(clone, moved); err != nil {
		t.Fatal(err)
	}
	f.shell(t, "git -C "+moved+" worktree add -q --detach "+linked+" HEAD")
	movedOrder, linkedOrder, pending := project(moved), project(linked), project(f.repo)
	if first.Request.Project == "" || first.Request.Project != movedOrder.Request.Project ||
		first.Request.Project != linkedOrder.Request.Project || first.Request.Project == pending.Request.Project ||
		first.Environment != movedOrder.Environment || first.Environment == linkedOrder.Environment {
		t.Fatal("lost project identity across move, linked checkout or clone")
	}
	s := f.state(t)
	if err := f.configure(t.Context(), s, &v1.ProjectRecipe{Activate: hostTools}, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	names, err := f.scheduledProjects()
	if err != nil || names[first.Request.Project] != moved || names[projectOf(s.Environment)] != f.repo {
		t.Fatal(names, err)
	}
	env := s.Environment
	restarted := f.restarted()
	old, err := restarted.approvedProfile(pending.Environment)
	if err != nil {
		t.Fatal(err)
	}
	if err = restarted.checkScheduledGrant("builder", old); err == nil {
		t.Error("old host tools order remained eligible for transfer after approval")
	}
	if err := os.Remove(profilePath(f.root, env.Version)); err != nil {
		t.Fatal(err)
	}
	q := &v1.RunCommandRequest{
		OperationId: "broken",
		Argv:        []string{"true"},
		Schedule:    &v1.Schedule{Cpus: 1, MemoryMib: 512},
	}
	if _, err := f.runCommand(t.Context(), "actor", f.host, f.repo, q); err == nil {
		t.Fatal("lost binding replaced with public host tools")
	}
	repo := f.repo + "-moved"
	if err := os.Rename(f.repo, repo); err != nil {
		t.Fatal(err)
	}
	if _, err := f.restarted().runCommand(t.Context(), "actor", f.host, repo, q); err == nil {
		t.Fatal("moving a damaged approval silently dropped the environment")
	}
}

func TestScheduledProjectNames(t *testing.T) {
	f := newCaptureFixture(t)
	id, err := identifyCheckout(t.Context(), f.repo)
	if err != nil {
		t.Fatal(err)
	}
	// Make the stale linked worktree sort last, independent of inode allocation.
	older, newer := "left", "right"
	if digestOf(older) < digestOf(newer) {
		older, newer = newer, older
	}
	id.AdminId = older
	old, err := f.sessionEnvironment(t.Context(), "remote", f.repo, id)
	if err != nil {
		t.Fatal(err)
	}
	id.AdminId, id.Common, id.Admin = newer, "/moved/.git", "/moved/.git"
	if _, err = f.sessionEnvironment(t.Context(), "remote", "/moved", id); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		names := f.restarted().schedulerProjects(t.Context())
		if resolved, _ := names.resolve("moved"); resolved != projectOf(old) || names.label(projectOf(old)) != "moved" {
			t.Errorf("lost latest remote project name: %v", names)
		}
	}
	check()
	if err := os.WriteFile(profilePath(f.root, "source-damaged"), []byte("{"), privateMode); err != nil {
		t.Fatal(err)
	}
	check()
}

// A repeat check for an unconfigured checkout should not reread unrelated
// private files as more versions of another source accumulate.
func TestScheduledSourceHistory(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "profiles"), dirMode); err != nil {
		t.Fatal(err)
	}
	env := &v1.ProjectEnvironment{Host: "local", Repository: "/other/.git", Worktree: "/other/.git"}
	p := &profile{
		Public: env,
		Source: sourceWithIDs(env, "other", "other"),
		Files:  map[string][]byte{"input": make([]byte, 4096)},
	}
	id := &wire.CheckoutIdentity{CommonId: "fresh", AdminId: "fresh"}
	measure := func() float64 {
		c := &Controller{root: root, host: "local"}
		return testing.AllocsPerRun(3, func() {
			if err := c.checkNewSource("new", id); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := persist(profilePath(root, "initial"), p); err != nil {
		t.Fatal(err)
	}
	first := measure()
	for i := range 20 {
		if err := persist(profilePath(root, digestOf(i)), p); err != nil {
			t.Fatal(err)
		}
	}
	if after := measure(); after > 2*first {
		t.Errorf("one checkout check grew from %.0f allocations to %.0f with unrelated versions", first, after)
	}
}

func TestRoleReplacementDuringPlacement(t *testing.T) {
	t.Run("standalone", func(t *testing.T) { checkRoleReplacement(t, "standalone") })
	t.Run("linked pair", func(t *testing.T) { checkRoleReplacement(t, "pair") })
	t.Run("new registration", func(t *testing.T) { checkRoleReplacement(t, "link") })
}

func checkRoleReplacement(t *testing.T, swap string) {
	t.Helper()
	f := newCaptureFixture(t)
	ctx := t.Context()
	var replacement string
	if swap != "link" {
		replacement = t.TempDir()
		f.shell(t, "git clone -q . "+replacement)
	}
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.Operation != wire.CommandOperation_COMMAND_OPERATION_CHECKOUT {
			return idleNode(ctx, root, scope, q)
		}
		old := q.Directory + "-old"
		source := localSource(q.Repository)
		if swap == "link" {
			if _, err := roleCommand(ctx, source, "worktree", "move", q.Directory, old); err != nil {
				return nil, err
			}
		} else if err := os.Rename(q.Directory, old); err != nil {
			return nil, err
		}
		if swap == "pair" {
			if err := os.Rename(q.Repository, q.Repository+"-old"); err != nil {
				return nil, err
			}
			if err := os.Rename(replacement, q.Repository); err != nil {
				return nil, err
			}
		}
		if swap == "standalone" {
			if err := os.Rename(replacement, q.Directory); err != nil {
				return nil, err
			}
		} else if _, err := roleCommand(ctx, source, "worktree", "add", "--detach", q.Directory, q.Comparison); err != nil {
			return nil, err
		}
		return idleNode(ctx, root, scope, q)
	}
	nodes := fleettest.StartHosts(t, fleettest.Options{RunCommand: run}, "builder")
	f.root = filepath.Join(nodes.Roots["builder"], "delivery")
	f.steps = placementSteps(nodes.Hosts)
	s := f.state(t)
	if err := f.configure(ctx, s, &v1.ProjectRecipe{Activate: hostTools}, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	i := s.invocation(engineer)
	dir := f.roleDir(s, i)
	err := f.placeRole(ctx, s, i, &enginehost.StepStart{Host: "builder"})
	id, failure := identifyCheckout(ctx, dir)
	source := dir
	if swap != "standalone" {
		source += "-source"
	}
	if failure != nil || id.Common != filepath.Join(source, ".git") {
		t.Fatal("did not substitute checkout", id, failure)
	}
	if swap != "standalone" && (err == nil || !strings.Contains(err.Error(), "identity changed during placement")) {
		t.Fatal("expected rejection of clean linked replacement", err)
	}
	if err == nil || exists(filepath.Join(f.root, "profiles"), "mapped-"+checkoutVersion("builder", id)) {
		t.Fatal("replacement acquired the controller source", err)
	}
}
