package grants

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func clientRequest(r *rulingRig) Request {
	req := seatRequest(r, "client")
	req.Holder = ""
	req.ClientHost = testHost
	req.Routes = []Route{{Argv: req.Command}}
	req.Fleet.Binding.Checkout = fleet.Checkout{
		Host:      testHost,
		Directory: "/repo",
		PID:       req.ClientPID,
		Start:     9,
		BootID:    "kernel",
	}
	req.Fleet.Client = &fleet.ClientAdmission{Assertion: "one", Connection: "node", Lease: fleet.ClientLease{
		Process: fleet.ClientProcess{
			Host:        testHost,
			MachineID:   testHost,
			Incarnation: "boot",
			BootID:      "kernel",
			PID:         req.ClientPID,
			Start:       9,
		},
		Directory: "/repo",
		Work:      "work",
	}}
	return req
}

func clientRules(r *rulingRig, report *ClientObservation) {
	rules := r.broker.rulings
	rules.ClientAuthority = fleet.ClientAuthority{
		Bind: func(context.Context, fleet.ClientAdmission, fleet.Binding) (fleet.Binder, error) { return r, nil },
		Inventory: func(_ context.Context, _ fleet.ClientAdmission, b fleet.Binding, _ time.Time) (fleet.InventoryVersion, error) {
			v := r.inventory
			c := v.Routes[testHost]
			c.RequestID, c.RouteID = b.RequestID, testHost
			v.Routes = map[string]fleet.Candidate{testHost: c}
			return v, nil
		},
		CheckLocal: func(_ fleet.ClientAdmission, c fleet.Candidate, active []fleet.Allocation) (fleet.Check, fleet.Allocation) {
			return (fleet.Constraints{}).Pack(c, active)
		},
		BeforeUse: func(context.Context, fleet.ClientAdmission, fleet.Binding, fleet.Use) error {
			r.starts.Add(1)
			return nil
		},
	}
	observe := func(context.Context, ClientGrant) (ClientObservation, error) { return *report, nil }
	rules.ClientCustody = ClientCustody{Stop: observe, Terminal: observe, Reconcile: observe,
		Reclaim: func(context.Context, fleet.ClientAdmission, ClientGrant) error { return nil }}
}

func TestFleetR9_ClientSettlement(t *testing.T) {
	for _, name := range []string{"exit", "stop", "disconnect", "restart", "late-result", "managed-control"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			r := newRulingRig(t)
			if err := r.broker.JoinFleet(); err != nil {
				t.Fatal(err)
			}
			var report ClientObservation
			clientRules(r, &report)
			req := clientRequest(r)
			if name == "managed-control" {
				req = r.request("client", 10)
			}
			stream, cancel := context.WithCancel(ctx)
			defer cancel()
			call := start(stream, r.broker, req)
			call.next(t)
			page := r.board(t)
			r.apply(t, page, choose(t, page, "client", testHost))
			grant := call.next(t).Grant
			if err := r.broker.ReconcileClients(ctx); err != nil {
				t.Fatal(err)
			}
			if err := grant.Fleet.BeforeStart(ctx); err != nil {
				t.Fatal(err)
			}
			use := grant.Fleet.Use
			owner := use.Attempt
			state := r.completionState(t)
			d := state.Decisions[0]
			if len(state.Grants) != 1 || d.Allocations[owner.LeaseID].RAM != 10 || r.starts.Load() != 1 {
				t.Fatal("missing reservation", d)
			}
			t.Logf(
				"starts=%d grant=%s reservation=%+v held=%d",
				r.starts.Load(),
				grant.ID,
				d.Allocations,
				len(state.Grants),
			)
			if name == "managed-control" {
				if err := r.broker.ClientTerminal(ctx, grant.ID); !errors.Is(err, fleet.ErrStaleRuling) {
					t.Fatal(err)
				}
				pair := r.sealedExit(t, owner, false)
				if err := r.broker.PublishFleet(
					ctx,
					fleettransport.Report{Fence: pair.Fence, Residue: true},
					pair,
					state.Queue[0].Version.Sequence,
				); err != nil {
					t.Fatal(err)
				}
				if len(r.completionState(t).Finishes) != 1 {
					t.Fatal("missing managed result")
				}
				t.Log("managed terminal", pair.Result.GetResult())
				return
			}
			if len(d.Managed) != 0 || d.Clients[owner.LeaseID] != req.Fleet.Client.Lease {
				t.Fatal("wrong custody", d)
			}
			report = ClientObservation{
				Grant:         ClientGrant{Use: use, Lease: req.Fleet.Client.Lease},
				State:         ClientExited,
				ExitCode:      7,
				ObservationID: "exit",
			}
			switch name {
			case "stop", "late-result":
				report.State = ClientStopped
				if err := r.broker.Hold(ctx, testHost, "seat"); err != nil {
					t.Fatal(err)
				}
				if len(call.next(t).Stop) != 1 {
					t.Fatal("stop missing")
				}
			case "disconnect", "restart":
				cancel()
				if err := call.finish(t); !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if name == "restart" {
					report.State = ClientUncertain
					if err := r.broker.Hold(ctx, testHost, "seat"); err != nil {
						t.Fatal(err)
					}
					if len(r.completionState(t).Claims) != 1 {
						t.Fatal("missing owner stop")
					}
					r.broker.Close()
					r.restart(t)
					clientRules(r, &report)
				}
				report.State = ClientUncertain
				if err := r.broker.ReconcileClients(ctx); err != nil {
					t.Fatal(err)
				}
				if len(r.board(t).Leases) != 1 || len(r.completionState(t).Finishes) != 0 {
					t.Fatal("uncertain charge released")
				}
				report.State = ClientExited
				if name == "restart" {
					checkClientRestart(t, r, req, use)
					report.State = ClientStopped
				}
				if err := r.broker.ReconcileClients(ctx); err != nil {
					t.Fatal(err)
				}
			default:
				report.Grant.Lease.Process.Start++
				if err := r.broker.ClientTerminal(ctx, grant.ID); !errors.Is(err, fleet.ErrStaleRuling) {
					t.Fatal(err)
				}
				report.Grant.Lease.Process.Start--
				if err := r.broker.ClientTerminal(ctx, grant.ID); err != nil {
					t.Fatal(err)
				}
			}
			state = r.completionState(t)
			if len(state.Finishes) != 1 || len(state.Claims) != 1 || len(state.Grants) != 0 ||
				len(r.board(t).Leases) != 0 {
				t.Fatal("settlement", state.Finishes, state.Grants)
			}
			records := state.Histories[0].Records
			result := records[len(records)-3].GetResult()
			if result.GetAttemptId() != owner.AttemptID ||
				(report.State == ClientExited && (result.GetExitStatus() != 7 || result.Outcome != fv.FleetOutcome_FLEET_OUTCOME_FAILED)) {
				t.Fatal(result)
			}
			t.Logf("held=0 terminal=%v", result)
			if err := r.broker.ClientTerminal(ctx, grant.ID); !errors.Is(err, fleet.ErrStaleRuling) {
				t.Fatal("duplicate", err)
			}
			if name == "late-result" {
				checkClientReoffer(t, r, req, report)
			}
		})
	}
}

func checkClientReoffer(t *testing.T, r *rulingRig, req Request, report ClientObservation) {
	t.Helper()
	ctx := t.Context()
	if err := r.broker.Free(ctx, testHost, "seat"); err != nil {
		t.Fatal(err)
	}
	prior := report.Grant.Use
	occurrence := *req.Fleet
	a := *occurrence.Client
	a.GrantID, a.AfterStop, a.Assertion = prior.Attempt.GrantID, true, "again"
	occurrence.Client, occurrence.Previous = &a, &prior.Attempt
	req.Fleet = &occurrence
	call := r.queue(t, req)
	page := r.board(t)
	if r.starts.Load() != 1 || !page.Waiting[0].Arrived.Equal(req.Fleet.Binding.Arrived) {
		t.Fatal("reoffer lost age or replayed")
	}
	r.apply(t, page, choose(t, page, "client", testHost))
	next := call.next(t).Grant
	if err := next.Fleet.BeforeStart(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.broker.ClientTerminal(ctx, next.ID); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatal("accepted previous observation", err)
	}
	if next.ID == prior.Attempt.GrantID || next.Fleet.Use.DecisionID == prior.DecisionID ||
		len(r.board(t).Leases) != 1 ||
		r.starts.Load() != 2 {
		t.Fatal("lost replacement")
	}
	t.Logf("late result fenced replacement=%s held=1 starts=%d", next.ID, r.starts.Load())
}

func checkClientRestart(t *testing.T, r *rulingRig, req Request, use fleet.Use) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req.GrantID = use.Attempt.GrantID
	admission := *req.Fleet.Client
	admission.Assertion, admission.Connection, admission.GrantID = "fresh", "new", req.GrantID
	occurrence := *req.Fleet
	occurrence.Client = &admission
	req.Fleet = &occurrence
	admission.Lease.Process.Start++
	if err := start(ctx, r.broker, req).finish(t); !errors.Is(err, ErrNoGrant) {
		t.Fatal("accepted reused PID", err)
	}
	admission.Lease.Process.Start--
	stream := start(ctx, r.broker, req)
	grant := stream.next(t).Grant
	if grant == nil || !grant.Fleet.Reattached || !SameFleetAttempt(grant.Fleet.Use.Attempt, use.Attempt) ||
		grant.Fleet.BeforeStart(ctx) == nil || len(stream.next(t).Stop) != 1 || r.starts.Load() != 1 {
		t.Fatal("restart did not preserve exact pending stop")
	}
	cancel()
	if err := stream.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(r.completionState(t).Grants) != 1 {
		t.Fatal("stop delivery relinquished client")
	}
	t.Log("restored stop pending, starts=1 held=1", grant.ID)
}
