package fleetinstall_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
)

type deploymentState struct {
	*fixedSite
	created bool
}

func (s *deploymentState) Save(_ context.Context, key ft.Key, rev uint64, in ft.Intent) (uint64, error) {
	if rev != 0 || s.created || key.RequestID != "one" || key.AttemptID != "attempt" {
		return 0, errors.New("not a new attempt")
	}
	s.created = true
	s.intent = in
	return 1, nil
}

func TestFleetR9_DeploymentPorts(t *testing.T) {
	site, _ := fixedJournal(t)
	controller := site.Origin.Binding.Snapshot()
	controller.Controller = true
	b := fi.FixedBinding{Worker: site.Worker.Binding, Controller: controller,
		Owner:   fi.ServiceIdentity{Principal: "owner", Protocol: fi.FixedOwner, Revision: "release"},
		Journal: fi.ServiceIdentity{Principal: "journal", Protocol: fi.FixedJournal, Revision: "release"}}
	in := site.intent
	in.Binding.RequestID = "one"
	in.Report = ft.Report{Fence: in.Plan.Fence, Residue: true, EffectUncertain: true}
	ctx := t.Context()
	scope, err := fi.NewBuildScope(
		in.Grant.Request,
		in.Binding,
		fi.Runtime{Commit: "release", Pins: site.Home.Installed.Pins},
		b,
	)
	if err != nil {
		t.Fatal(err)
	}
	request := fi.BuildRequest{Scope: scope, Fence: in.Plan.Fence, Route: in.Route}
	state := &deploymentState{fixedSite: site}
	var stages, builds, receipts, streams int
	var ports fi.DeploymentPorts
	p := fi.DeploymentPorts{
		Builder:      b,
		Restrictions: site,
		Current:      func(context.Context) (fi.FixedBinding, error) { return b, nil },
		Read: func(context.Context, fi.BuildScope) (fi.ToolReadiness, error) {
			return fi.ToolReadiness{Cold: true}, nil
		},
		Protected: func(context.Context, fi.BuildRequest) (string, error) { receipts++; return "", fleet.ErrStaleRuling },
		Authorize: func(context.Context, fi.BuildRequest) (ft.Grant, error) {
			if !state.created {
				return ft.Grant{}, fleet.ErrStaleRuling
			}
			return in.Grant, nil
		},
		Produce: func(_ context.Context, r fi.BuildRequest) (fi.BuildReceipt, error) {
			builds++
			return fi.BuildReceipt{Production: r}, nil
		},
		Exchange: func(context.Context, ft.Execution, ft.Endpoint, func(io.ReadWriter) error) error {
			streams++
			return fleet.ErrStaleRuling
		},
		Stage: func(ctx context.Context, i ft.Intent, a ft.Access) error {
			if !state.created || i.Plan.Fence != in.Plan.Fence || a.Endpoint.Worker.Name != b.Worker.Name {
				return fleet.ErrStaleRuling
			}
			stages++
			_, err := ports.Produce(ctx, request)
			return err
		},
	}
	ports, err = fi.NewDeployment(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("incomplete-authority", func(t *testing.T) {
		incomplete := p
		incomplete.Protected = nil
		if _, err := fi.NewDeployment(incomplete); err == nil {
			t.Fatal("missing protected digest accepted")
		}
		incomplete = p
		incomplete.Restrictions = (*fixedSite)(nil)
		if _, err := fi.NewDeployment(incomplete); err == nil {
			t.Fatal("missing site accepted")
		}
		if _, err := fi.NewReceiver(fi.Site{}); err == nil {
			t.Fatal("missing local approval accepted")
		}
	})
	t.Run("controller-refusal", func(t *testing.T) {
		bad := p
		bad.Builder.Worker = b.Controller
		if _, err := fi.NewDeployment(bad); err == nil {
			t.Fatal("controller selected as builder")
		}
		bad = p
		bad.Produce = nil
		if _, err := fi.NewDeployment(bad); err == nil {
			t.Fatal("implicit evaluator")
		}
	})
	t.Run("pre-grant-inactivity", func(t *testing.T) {
		readiness, err := ports.Read(ctx, scope)
		if err != nil || !readiness.Cold {
			t.Fatal("missing passive cold result", err)
		}
		if _, err = ports.Produce(ctx, request); !errors.Is(err, fleet.ErrStaleRuling) {
			t.Fatal("withheld grant", err)
		}
		denied := in
		denied.Grant.Ruling = nil
		if _, err = ft.CreateAndStage(
			ctx,
			state,
			site,
			denied,
			ports.Stage,
		); err == nil || state.created ||
			stages+builds+receipts+streams != 0 {
			t.Fatal("pre-grant effect", err)
		}
	})
	t.Run("complete-composition", func(t *testing.T) {
		rev, err := ft.CreateAndStage(ctx, state, site, in, ports.Stage)
		if err != nil || rev != 1 || stages != 1 {
			t.Fatal("granted staging", rev, stages, err)
		}
		if builds != 1 || receipts != 0 {
			t.Fatal("cold production", builds, receipts)
		}
	})
	t.Run("recovery-exclusion", func(t *testing.T) {
		before := stages
		state.created = true
		state.intent = in
		saved, _, err := state.Load(ctx, ft.Key{RequestID: "one", AttemptID: "attempt"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = ft.CreateAndStage(
			ctx,
			state,
			site,
			saved,
			ports.Stage,
		); err == nil || stages != before ||
			builds != before {
			t.Fatal("replayed recovered attempt", err)
		}
	})
}
