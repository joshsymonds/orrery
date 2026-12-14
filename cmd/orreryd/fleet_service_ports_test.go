package main

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
)

func TestFleetR9_DeploymentPorts(t *testing.T) {
	h := newInstalledHome(t)
	state := ControllerState{
		FleetInstallation: enginehost.FleetInstallation{
			Store:      h.Store,
			Clock:      heldClock{at: h.At},
			Controller: "control",
			StateDir:   h.State,
			Getenv:     h.Getenv,
			Hosts:      hostexec.Map{},
		},
		Machines: hosts.File{Name: "control", Hosts: []hosts.Host{{Name: "lab", Address: "lab.invalid"}}},
		Relay:    &hostrelay.Relay{},
	}
	registrations := 0
	sources := ControllerSources{
		Readers: func(context.Context, ControllerState) (InstalledServices, error) { return h.services, nil },
		Register: func(_ context.Context, relay *hostrelay.Relay, peer hostrelay.FixedPeer) (FixedService, error) {
			if relay != state.Relay || peer.Binding.Worker.Name != "lab" {
				return FixedService{}, fleet.ErrStaleRuling
			}
			registrations++
			return h.services.Fixed["lab"], nil
		},
	}
	if _, err := NewControllerServices(t.Context(), state, sources); err == nil || registrations != 0 {
		t.Fatal("controller evaluator accepted")
	}
	h.services.Evaluate = nil
	out, err := NewControllerServices(t.Context(), state, sources)
	if err != nil || registrations != 1 || out.Fixed["lab"].Peer.Current == nil || out.Evaluate != nil ||
		out.Unavailable["spot"] == nil || out.Unavailable["tools/lab"] == nil || out.Spot != nil || len(out.Tools) != 0 {
		t.Fatalf("fixed registration or independent refusals lost: %v %v", out.Unavailable, err)
	}
	t.Run("independent-receipt", func(t *testing.T) {
		binding := h.jobs["original"].Binding
		req, err := (fleet.LocalBinder{Resolver: fleet.OnOrigin(hostexec.NewLocal())}).Bind(t.Context(), binding)
		if err != nil {
			t.Fatal(err)
		}
		evidence := h.buildEvidence(req)
		scope, err := fleetinstall.NewBuildScope(
			req,
			binding,
			fleetinstall.Runtime{Commit: "release", Pins: h.pins},
			evidence.Builder,
		)
		if err != nil {
			t.Fatal(err)
		}
		request := fleetinstall.BuildRequest{
			Scope: scope,
			Fence: &wire.Fence{
				RequestId: binding.RequestID,
				AttemptId: "cold",
				Machine:   evidence.Builder.Worker.Machine,
			},
		}
		receipt := fleetinstall.BuildReceipt{Production: request, Evidence: evidence}
		protected, err := receipt.Digest()
		if err != nil {
			t.Fatal(err)
		}
		if err = receipt.Verify(request, binding, protected); err != nil {
			t.Fatal(err)
		}
		changed := request
		changed.Scope.Commit = "other"
		if receipt.Verify(changed, binding, protected) == nil {
			t.Fatal("wrong release")
		}
		receipt.Evidence.ClosureSHA256 = policyHash("changed")
		if receipt.Verify(request, binding, protected) == nil {
			t.Fatal("changed closure")
		}
	})
}
