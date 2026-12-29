package delivery

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestScheduledRemoteEngineerCapture(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	var legacy atomic.Bool
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		answer, err := idleNode(ctx, root, scope, q)
		if err == nil && q.Operation == snapshotCommand && legacy.Load() {
			answer.Source.Checkout = nil
		}
		return answer, err
	}
	nodes := fleettest.StartHosts(t, fleettest.Options{RunCommand: run}, "builder")
	f.root = filepath.Join(nodes.Roots["builder"], "delivery")
	f.steps = placementSteps(nodes.Hosts)
	s := f.state(t)
	s.Reviews = nil
	s.agreement().Blueprints = []*v1.Blueprint{{Id: "marker"}}
	s.change("render").Commission.Blueprints = []string{"marker"}
	if err := f.configure(ctx, s, &v1.ProjectRecipe{Activate: hostTools}, ""); err != nil {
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
	h := &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192}
	if err := f.changeFleet(
		ctx,
		&v1.FleetRequest{OperationId: h.Name, Action: &v1.FleetRequest_Enroll{Enroll: h}},
	); err != nil {
		t.Fatal(err)
	}
	q := &v1.Capture{
		Argv: []string{"cat", "marker"}, Blueprints: []string{"marker"},
		Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512},
	}
	reject := func(id string) {
		t.Helper()
		_, err := f.capture(ctx, f.Controller, engineer, id, q)
		if err == nil || !strings.Contains(err.Error(), "remote workspace identity") {
			t.Errorf("%s: expected rejection before admission, got %v", id, err)
		}
		for _, root := range []string{f.root, nodes.StateDirs[i.Host]} {
			if packs := snapshotPacks(t, root); len(packs) != 0 {
				t.Errorf("%s: retained packs %v", id, packs)
			}
		}
	}

	dir := i.Workspace
	roleGit(t, dir+"-source", "worktree", "move", dir, dir+"-original")
	f.shell(t, "git clone -q . "+dir+"; cd "+dir+"; echo replacement >marker; git add marker; "+commit)
	reject("clone")
	if err := os.Rename(dir, dir+"-clone"); err != nil {
		t.Fatal(err)
	}
	// The common Git directory alone cannot distinguish two linked worktrees.
	roleGit(t, dir+"-source", "worktree", "add", "--detach", dir, i.Base)
	reject("linked")
	roleGit(t, dir+"-source", "worktree", "remove", dir)
	roleGit(t, dir+"-source", "worktree", "move", dir+"-original", dir)
	legacy.Store(true)
	reject("missing-reply-identity")
	legacy.Store(false)
	record := f.roleRecord(i.Host, dir)
	if err := os.Rename(record, record+"-saved"); err != nil {
		t.Fatal(err)
	}
	reject("missing-placement")
	var placed copiedRole
	if err := readPrivate(record+"-saved", &placed); err != nil {
		t.Fatal(err)
	}
	for id, other := range map[string]copiedRole{
		"unbound":      {Common: placed.Common, Admin: placed.Admin},
		"wrong-source": {Common: placed.Common, Admin: placed.Admin, Source: "another"},
		"wrong-common": {Common: "another", Admin: placed.Admin, Source: placed.Source},
	} {
		if err := persist(record, other); err != nil {
			t.Fatal(err)
		}
		reject(id)
	}
	if attempts := f.state(t).Attempts; len(attempts) != 0 {
		t.Fatal("admitted an unverified checkout", attempts)
	}

	// An explicit base comparison reads the controller repository.
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	base := &v1.Capture{Revision: f.base, Argv: []string{"true"}, Schedule: q.Schedule, Blueprints: q.Blueprints}
	if _, err := f.capture(ctx, f.Controller, engineer, "base", base); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(record+"-saved", record); err != nil {
		t.Fatal(err)
	}

	// A new commit in the placed checkout still belongs to the Engineer.
	f.shell(t, "cd "+dir+"; echo placed >marker; git add marker; "+commit)
	f.planning(t)
	if _, err := f.capture(ctx, f.Controller, engineer, "placed", q); err != nil {
		t.Fatal(err)
	}
	f.advanceUntil(t, nil, func(s *state) bool { return s.attempt("placed").Ended != 0 })
	if o := f.recorded(t, "placed"); o.GetExitCode() != 0 || strings.TrimSpace(o.Evidence.Text) != "placed" {
		t.Fatal(o)
	}
}
