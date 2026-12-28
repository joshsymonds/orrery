package delivery

import (
	"context"
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestRosterRecoveryOwnerOrder(t *testing.T) {
	drain := &v1.FleetRequest_Drain{Drain: "node"}
	resume := &v1.FleetRequest_Resume{Resume: "node"}
	enable := func(on bool) *v1.FleetRequest_Enable {
		return &v1.FleetRequest_Enable{Enable: &v1.FleetSwitch{Placement: proto.Bool(on), Reuse: proto.Bool(on)}}
	}
	enroll := func(cpu int64) *v1.FleetRequest_Enroll {
		return &v1.FleetRequest_Enroll{Enroll: &v1.FleetHost{Name: "node", Cpus: cpu, MemoryMib: 1}}
	}
	nodes := fleettest.StartWith(t, fleettest.Options{RunCommand: idleNode}, "node")
	for _, tc := range []struct {
		name        string
		first, last *v1.FleetRequest
	}{
		{"drain", &v1.FleetRequest{Action: drain}, &v1.FleetRequest{Action: resume}},
		{"resume", &v1.FleetRequest{Action: resume}, &v1.FleetRequest{Action: drain}},
		{"switch", &v1.FleetRequest{Action: enable(false)}, &v1.FleetRequest{Action: enable(true)}},
		{"enroll", &v1.FleetRequest{Action: enroll(2)}, &v1.FleetRequest{Action: enroll(3)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f := captureFromCheck(t, newSerialCheckFixture(t, "true", nil))
			if tc.name != "switch" {
				f.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
				if err := f.changeFleet(ctx, &v1.FleetRequest{OperationId: "node", Action: enroll(1)}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.first.Action == resume {
				if err := f.changeFleet(ctx, &v1.FleetRequest{OperationId: "initial", Action: drain}); err != nil {
					t.Fatal(err)
				}
			}
			tc.first.OperationId, tc.last.OperationId = "first", "last"
			f.ledger = fleet.New(lostInterruptReply{ledgerStorage{f.db}}, fleet.DefaultPolicy(), f.now)
			if err := f.changeFleet(ctx, tc.first); err == nil || !strings.Contains(err.Error(), "lost reply") {
				t.Fatal("expected lost reply")
			}
			c := f.restarted()
			c.steps = f.steps
			if err := c.changeFleet(ctx, tc.last); err != nil {
				t.Fatal(err)
			}
			if err := c.changeFleet(ctx, tc.first); err != nil {
				t.Fatal(err)
			}
			view, err := c.fleetView(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !view.Enabled.GetPlacement() || view.Enabled.GetReuse() != (tc.name == "switch") {
				t.Errorf("stale switches: %v", view)
			}
			conflict := proto.CloneOf(tc.last)
			conflict.OperationId = tc.first.OperationId
			if err := c.changeFleet(ctx, conflict); connect.CodeOf(err) != connect.CodeAlreadyExists {
				t.Fatalf("conflict: %v", err)
			}
			if tc.name == "switch" {
				if len(view.Hosts) != 0 {
					t.Errorf("unexpected hosts: %v", view)
				}
				return
			}
			st, err := c.hostStatus(ctx, "node")
			if err != nil || st == nil {
				t.Fatalf("missing host: %v", err)
			}
			wantCPU := int64(1)
			if tc.name == "enroll" {
				wantCPU = 3
			}
			if st.Draining != (tc.last.Action == drain) || st.Host.Capacity.MilliCPU != wantCPU*milliPerCPU ||
				len(view.Hosts) != 1 || view.Hosts[0].Cpus != wantCPU {
				t.Errorf("stale replay: %v", view)
			}
		})
	}
}

type dropEnrollmentReply struct {
	fleet.Storage
	after int
}

func (s *dropEnrollmentReply) Save(ctx context.Context, version int64, data []byte) error {
	if err := s.Storage.Save(ctx, version, data); err != nil {
		return errors.Join(err)
	}
	s.after--
	if s.after == 0 {
		return errors.New("lost enrollment reply")
	}
	return nil
}

func TestRosterRecoveryEnrollment(t *testing.T) {
	nodes := fleettest.StartWith(t, fleettest.Options{RunCommand: idleNode}, "node")
	for _, tc := range []struct {
		name    string
		replace bool
		after   int
	}{
		{"first", false, 1}, {"removed", true, 1}, {"replaced", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f := captureFromCheck(t, newSerialCheckFixture(t, "true", nil))
			f.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
			h := &v1.FleetHost{Name: "node", Cpus: 2, MemoryMib: 1}
			req := &v1.FleetRequest{OperationId: "install", Action: &v1.FleetRequest_Enroll{Enroll: h}}
			if tc.replace {
				if err := f.changeFleet(ctx, &v1.FleetRequest{OperationId: "prior", Action: req.Action}); err != nil {
					t.Fatal(err)
				}
				if err := f.changeRoster(ctx, func(r *roster) error {
					old := r.Hosts[h.Name]
					old.Target.Root = "previous"
					r.Hosts[h.Name] = old
					r.Realized[h.Name] = []string{"old"}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			lost := &dropEnrollmentReply{Storage: ledgerStorage{f.db}, after: tc.after}
			f.ledger = fleet.New(lost, fleet.DefaultPolicy(), f.now)
			if err := f.changeFleet(ctx, req); err == nil || lost.after != 0 {
				t.Fatalf("wanted lost reply, got %v", err)
			}
			c := f.restarted()
			if tc.after == 2 {
				if _, err := c.ledger.Observe(
					ctx,
					fleet.Observation{Host: h.Name, Boot: "replacement", At: c.now()},
				); err != nil {
					t.Fatal(err)
				}
			}
			view, err := c.fleetView(ctx)
			if err != nil || len(view.Hosts) != 1 || view.Hosts[0].Name != h.Name || view.Hosts[0].Cpus != h.Cpus {
				t.Fatalf("incomplete enrollment: %v, %v", view, err)
			}
			if tc.after == 2 && view.Hosts[0].Boot != "replacement" {
				t.Fatal("removed replacement twice")
			}
			r, _, err := c.roster(ctx)
			target := r.Hosts[h.Name].Target
			if err != nil || target.Root == "" || target.Root == "previous" || target.Boot == "" ||
				len(r.Realized[h.Name]) != 0 {
				t.Fatalf("unrecovered target: %+v, %v", target, err)
			}
			if err := c.changeFleet(ctx, req); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRosterRecoveryPartialSwitch(t *testing.T) {
	ctx := t.Context()
	f := newCaptureFixture(t)
	switchRequest := func(id string, placement, reuse *bool) *v1.FleetRequest {
		return &v1.FleetRequest{OperationId: id, Action: &v1.FleetRequest_Enable{
			Enable: &v1.FleetSwitch{Placement: placement, Reuse: reuse},
		}}
	}
	if err := f.changeFleet(ctx, switchRequest("sharing", nil, proto.Bool(true))); err != nil {
		t.Fatal(err)
	}
	pause := switchRequest("pause", proto.Bool(false), proto.Bool(false))
	f.ledger = fleet.New(lostInterruptReply{ledgerStorage{f.db}}, fleet.DefaultPolicy(), f.now)
	if err := f.changeFleet(ctx, pause); err == nil || !strings.Contains(err.Error(), "lost reply") {
		t.Fatalf("pause: %v", err)
	}
	c := f.restarted()
	if err := c.changeFleet(ctx, switchRequest("continue", proto.Bool(true), nil)); err != nil {
		t.Fatal(err)
	}
	if err := c.changeFleet(ctx, pause); err != nil {
		t.Fatal(err)
	}
	view, err := c.fleetView(ctx)
	if err != nil || !view.Enabled.GetPlacement() || view.Enabled.GetReuse() {
		t.Fatalf("recovered switches: %v, %v", view, err)
	}
}
