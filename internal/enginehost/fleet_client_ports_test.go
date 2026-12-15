package enginehost

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

func TestFleetR9_ClientPorts(t *testing.T) {
	ctx := t.Context()
	msg := &v1.AcquireRequest{ClientPid: 42, Project: "/src", Command: []string{"test"}, GrantId: "grant"}
	request, err := hostrelay.SelectClient(msg, false)
	if err != nil {
		t.Fatal(err)
	}
	peer := fleet.ClientProcess{
		Host:        "node",
		MachineID:   "m",
		Incarnation: "i",
		BootID:      "boot",
		PID:         42,
		UID:         501,
		Start:       7,
	}
	assertion := hostrelay.ClientAssertion{Connection: "session", ID: "once", Peer: peer, Request: request}
	origin := &fleetv1.FleetMachine{MachineId: "m", Incarnation: "i"}
	inputs := FleetInputs{
		Origin:   origin,
		Checkout: fleet.Checkout{Host: "node", Directory: "/src", BootID: "boot", PID: 42, Start: 7},
	}
	observe := func(context.Context, grants.ClientGrant) (grants.ClientObservation, error) {
		return grants.ClientObservation{}, ErrFleetRoute
	}
	ports := FleetClientPorts{
		Controller: "controller",
		Consume:    func(context.Context) (hostrelay.ClientAssertion, error) { return assertion, nil },
		Authorize: func(context.Context, hostrelay.ClientAssertion, *v1.AcquireRequest) (FleetInputs, error) {
			return inputs, nil
		},
		Authority: fleet.ClientAuthority{
			Bind: func(context.Context, fleet.ClientAdmission, fleet.Binding) (fleet.Binder, error) {
				return nil, ErrFleetRoute
			},
			Inventory: func(context.Context, fleet.ClientAdmission, fleet.Binding, time.Time) (fleet.InventoryVersion, error) {
				return fleet.InventoryVersion{}, ErrFleetRoute
			},
			CheckLocal: func(fleet.ClientAdmission, fleet.Candidate, []fleet.Allocation) (fleet.Check, fleet.Allocation) {
				return fleet.Check{Satisfied: true}, fleet.Allocation{CPU: 1}
			},
			BeforeUse: func(context.Context, fleet.ClientAdmission, fleet.Binding, fleet.Use) error { return ErrFleetRoute },
		},
		Custody: grants.ClientCustody{
			Reclaim:   func(context.Context, fleet.ClientAdmission, grants.ClientGrant) error { return ErrFleetRoute },
			Stop:      observe,
			Terminal:  observe,
			Reconcile: observe,
		},
	}
	admission, resolved, err := ports.Admit(ctx, "node", msg, false)
	if err != nil || resolved.Checkout != inputs.Checkout || admission.Lease.Process != peer ||
		admission.GrantID != "grant" ||
		admission.Lease.Work != request.Work {
		t.Fatalf("admission %+v: %v", admission, err)
	}
	reject := func(p FleetClientPorts, m *v1.AcquireRequest, stop bool) {
		t.Helper()
		if got, _, err := p.Admit(ctx, "node", m, stop); err == nil || got != (fleet.ClientAdmission{}) {
			t.Fatalf("accepted %+v", got)
		}
	}
	for _, remove := range []func(*FleetClientPorts){
		func(p *FleetClientPorts) { p.Consume = nil },
		func(p *FleetClientPorts) { p.Authorize = nil },
		func(p *FleetClientPorts) { p.Controller = "node" },
		func(p *FleetClientPorts) { p.Authority.Inventory = nil },
		func(p *FleetClientPorts) { p.Authority.BeforeUse = nil },
		func(p *FleetClientPorts) { p.Authority.CheckLocal = nil },
		func(p *FleetClientPorts) { p.Authority.Bind = nil },
		func(p *FleetClientPorts) { p.Custody.Terminal = nil },
		func(p *FleetClientPorts) { p.Custody.Reconcile = nil },
		func(p *FleetClientPorts) { p.Custody.Reclaim = nil },
		func(p *FleetClientPorts) { p.Custody.Stop = nil },
	} {
		partial := ports
		remove(&partial)
		reject(partial, msg, false)
	}
	changed := proto.CloneOf(msg)
	changed.Command[0] = "other"
	reject(ports, changed, false)
	changed = proto.CloneOf(msg)
	changed.GrantId = "other"
	reject(ports, changed, false)
	reject(ports, msg, true)
	assertion.Connection = ""
	reject(ports, msg, false)
	assertion.Connection = "session"
	assertion.Peer.Start++
	reject(ports, msg, false)
	assertion.Peer = peer
	assertion.Peer.MachineID = "other"
	reject(ports, msg, false)
	checkClientTerminal(t, admission.Lease, origin)
	candidate := fleet.Candidate{RequestID: "request", RouteID: "local", Origin: origin, Destination: origin}
	if check, charge := ports.Authority.Pack(admission, candidate, nil); !check.Satisfied || charge.CPU != 1 {
		t.Fatal("local check bypassed")
	}
	candidate.Destination = &fleetv1.FleetMachine{MachineId: "worker", Incarnation: "i"}
	if check, _ := ports.Authority.Pack(admission, candidate, nil); check.Satisfied {
		t.Fatal("remote client route")
	}
	candidate.Destination = origin
	candidate.DeviceIDs = []string{"gpu"}
	if check, _ := ports.Authority.Pack(admission, candidate, nil); check.Satisfied {
		t.Fatal("device assignment")
	}
}

func checkClientTerminal(t *testing.T, lease fleet.ClientLease, origin *fleetv1.FleetMachine) {
	t.Helper()
	grant := grants.ClientGrant{Lease: lease, Use: fleet.Use{
		DecisionID: "decision",
		Snapshot:   fleet.SnapshotRef{ID: "board"},
		Version:    fleet.RequestVersion{RequestID: "request"},
		Attempt: fleet.AttemptFence{
			RequestID: "request",
			AttemptID: "attempt",
			LeaseID:   "lease",
			GrantID:   "grant",
			HolderID:  "holder",
			Machine:   origin,
		},
		Placement: fleet.Placement{RouteID: "local", HolderID: "holder", Destination: origin},
	}}
	observation := grants.ClientObservation{Grant: grant, ObservationID: "event"}
	if observation.TerminalFor(grant) {
		t.Fatal("uncertain observation settled")
	}
	observation.State = grants.ClientExited
	if !observation.TerminalFor(grant) {
		t.Fatal("exact exit refused")
	}
	observation.Grant.Use.Attempt.GrantID = "another"
	if observation.TerminalFor(grant) {
		t.Fatal("substituted grant settled")
	}
	observation.Grant = grant
	observation.Grant.Lease.Process.Start++
	if observation.TerminalFor(grant) {
		t.Fatal("substituted process settled")
	}
}
