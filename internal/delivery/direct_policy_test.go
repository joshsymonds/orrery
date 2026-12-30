package delivery

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/enginehost"
	"github.com/joshsymonds/vada/internal/fleettest"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	wire "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
)

func TestDirectPrivateRestriction(t *testing.T) {
	f, ctx := controlConversation(t)
	var staged atomic.Bool
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.Operation == stageCommand {
			staged.Store(true)
		}
		return NodeCommand(ctx, root, scope, q)
	}
	nodes := fleettest.StartWith(t, fleettest.Options{RunCommand: run}, "builder")
	f.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
	s := f.state(t)
	initial := &v1.ProjectRecipe{
		Activate:     hostTools,
		CommandHosts: []string{"builder"},
		BindingHosts: []string{"builder"},
		Export:       []string{"TEST_VALUE"},
		Bindings:     map[string]string{"TEST_VALUE": "fixture-only"},
	}
	if err := f.configure(ctx, s, initial, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"recovered", "queued"} {
		if _, err := f.capture(
			ctx,
			f.Controller,
			engineer,
			id,
			&v1.Capture{Async: true, Host: "builder", Argv: []string{"true"}},
		); err != nil {
			t.Fatal(err)
		}
	}
	s = f.state(t)
	if err := f.accept(ctx, s.attempt("recovered")); err != nil {
		t.Fatal(err)
	}
	desk := schedulerBuilder()
	desk.ID = "desk"
	if err := f.ledger.SetHost(ctx, desk); err != nil {
		t.Fatal(err)
	}
	change := fleet.PolicyChange{
		Project: projectOf(s.Environment), Host: desk.ID, Action: "prefer",
		Revision: schedulerSnapshot(t, f.Controller).Hosts[0].Owner.Revision,
		Message:  "private here", PrivateOnly: true,
	}
	if err := f.ledger.ApplyPolicy(ctx, change); err != nil {
		t.Fatal(err)
	}
	if err := f.ledger.ApplyPolicy(ctx, change); err != nil {
		t.Fatal("replay", err)
	}
	if err := f.advance(ctx, s); err != nil {
		t.Fatal(err)
	}
	f.Wait()
	for _, id := range []string{"recovered", "queued"} {
		got := f.recorded(t, id)
		if staged.Load() || got.GetExitCode() == 0 ||
			!strings.Contains(got.Evidence.Limitations, "restricted private inputs") {
			t.Errorf("staged %t %v", staged.Load(), got)
		}
	}
}
