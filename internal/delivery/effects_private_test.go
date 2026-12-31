package delivery

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/rollout"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/fleettest"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	wire "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
)

// The approved binding and prepared checkout predate the restriction.
// Count actual transfers, even if the worker subsequently refuses to run.
func TestGuardedPrivateInputs(t *testing.T) {
	ctx := t.Context()
	var transfers atomic.Int32
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.GetRequest().GetProfile().GetValues()["EXAMPLE_VALUE"] != "" {
			transfers.Add(1)
		}
		return idleNode(ctx, root, scope, q)
	}
	w, _ := remoteSite(t, "yes", fleettest.Options{RunCommand: run})
	w.edit("list", func(s *state) {
		if err := w.configure(ctx, s, &v1.ProjectRecipe{
			Activate: hostTools, BindingHosts: []string{"builder", "workstation"},
			Export: []string{"EXAMPLE_VALUE"}, Bindings: map[string]string{"EXAMPLE_VALUE": "fixture"},
		}, ""); err != nil {
			t.Fatal(err)
		}
	})
	w.propose("list", w.watched(3600))
	s := w.state("list")
	if err := w.changeFleet(ctx, &v1.FleetRequest{OperationId: "enroll", Action: &v1.FleetRequest_Enroll{
		Enroll: &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
	}}); err != nil {
		t.Fatal(err)
	}
	desk := schedulerBuilder()
	desk.ID = "workstation"
	if err := w.ledger.SetHost(ctx, desk); err != nil {
		t.Fatal(err)
	}
	restrictSite(t, w, s, "builder")
	commands := w.dispatcher(s, s.Releases[0], s.Candidates[0]).Commands
	p := w.ledgerOf("list").Transitions[0]
	read := p.Transition.Changes[0].Read.Call
	if _, result, err := commands.Run(
		ctx,
		read,
		time.Minute,
	); err != nil || result.ExitCode != 0 ||
		transfers.Load() != 1 {
		t.Fatal("expected private read on builder", result, err, transfers.Load())
	}
	dispatch := rollout.Dispatch{Execution: "prepared"}
	if err := commands.Prepare(ctx, p, dispatch.Execution); err != nil {
		t.Fatal(err)
	}
	staged := rollout.Dispatch{Execution: "staged"}
	start := rollout.Start{By: w.now().Add(time.Minute)}
	if err := commands.Prepare(ctx, p, staged.Execution); err != nil {
		t.Fatal(err)
	}
	if err := commands.Dispatch(ctx, p, staged, start); err != nil || transfers.Load() != 2 {
		t.Fatal("expected guarded stage on builder", err, transfers.Load())
	}
	restrictSite(t, w, s, "workstation")
	withheld := func(action string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "restricted private inputs") || transfers.Load() != 2 {
			t.Errorf("%s after restriction: %v, private transfers %d", action, err, transfers.Load())
		}
	}
	withheld("guarded dispatch", commands.Dispatch(ctx, p, dispatch, start))
	_, _, err := commands.Run(ctx, read, time.Minute)
	withheld("remote read", err)
	read.Binding.Host = ""
	_, _, err = commands.Run(ctx, read, time.Minute)
	withheld("local read", err)
	ended, err := commands.Await(ctx, p, staged.Execution)
	if err != nil || !ended.NotStarted {
		t.Errorf("staged before restriction: %+v, %v", ended, err)
	}
	w.writes(0)
}

func restrictSite(t *testing.T, w *site, s *state, host string) {
	t.Helper()
	project := projectOf(s.Environment)
	snap := schedulerSnapshot(t, w.Controller)
	for _, status := range snap.Hosts {
		if status.Host.ID != host {
			continue
		}
		if err := w.ledger.ApplyPolicy(t.Context(), fleet.PolicyChange{
			Project: project, Host: host, Action: "prefer", Revision: status.Owner.Revision,
			Message: "restrict-" + host, PrivateOnly: true, PriorPrivate: snap.PrivateHosts[project].Message,
		}); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("missing host", host)
}
