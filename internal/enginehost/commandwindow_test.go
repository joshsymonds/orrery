package enginehost

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestAccountingWindow(t *testing.T) {
	ctx := t.Context()
	f, argv := joinFixture(t)
	at := commandStartTime()
	for _, name := range []string{"alice", "bob"} {
		r4Check(
			t,
			f.store.ApplyEngine(
				ctx,
				[]store.EngineOp{store.EngineAdd{ID: name, Dir: f.dir, Host: commandStartHost, State: "working"}},
				at,
			),
		)
	}
	first, err := f.runs.Start(ctx, "alice", argv, time.Minute, f.dir)
	r4Check(t, err)
	physical := <-f.launched
	second, err := f.runs.Start(ctx, "bob", argv, time.Minute, f.dir)
	r4Check(t, err)
	id := commandRunID(physical.ID)
	course := r4Course(t, f.store, grants.KindCommand, id, "")
	r4Check(t, course.run.signals.begin(ctx, grants.Grant{ID: "g"}, at))
	r4Check(t, f.store.RecordCommandSourceLaunch(ctx, physical.ID, "node", "g", "holder", at, "private path"))
	reader := (&MachineReads{Now: commandStartTime}).SignalAccess(f.store)
	q := &v1.RunEstimatesRequest{
		Scope:  "self",
		FromMs: proto.Int64(at.UnixMilli()),
		ToMs:   proto.Int64(at.Add(time.Hour).UnixMilli()),
	}
	read := func(caller string) *v1.CommandWindow {
		t.Helper()
		res, e := reader.Estimates(ctx, SignalScope{Session: caller, Fleet: caller == "warden"}, q)
		r4Check(t, e)
		if res.Window == nil {
			t.Fatal("missing physical window")
		}
		return res.Window
	}
	if w := read("bob"); w.Open != 1 || w.CpuUsec != nil {
		t.Fatal(w)
	}
	r4Check(t, course.run.signals.finish(ctx, r4Measured(), r4Fail, at.Add(time.Second)))
	r4Check(
		t,
		f.store.RecordCommandEnd(
			ctx,
			physical.ID,
			store.CommandEnd{State: "exited", Exit: 1, Ended: at.Add(time.Second)},
		),
	)
	assertSharedAccounting(t, &commandService{runs: f.runs}, first, second, id)
	for _, name := range []string{"alice", "bob"} {
		if w := read(
			name,
		); w.Included != 1 || w.GetCpuUsec() != 300 || w.GetWallUsec() != 200 || len(w.TopCpu) != 1 ||
			w.TopCpu[0].Outcome != r4Fail {
			t.Fatal(w)
		}
	}
	if w := read("other"); w.Included != 0 || w.CpuUsec != nil {
		t.Fatal(w)
	}
	q.Scope = "fleet"
	if _, err = reader.Estimates(
		ctx,
		SignalScope{Session: "bob"},
		q,
	); connect.CodeOf(
		err,
	) != connect.CodePermissionDenied {
		t.Fatalf("foreign fleet: %v", err)
	}
	if w := read(
		"warden",
	); w.Included != 1 || w.GetCpuUsec() != 300 || len(w.TopCpu) != 1 ||
		w.TopCpu[0].Subscriptions != 2 {
		t.Fatal(w)
	}
	q.FromMs = proto.Int64(at.UnixMilli() + 1)
	if w := read("warden"); w.Crossing != 1 || w.CpuUsec != nil {
		t.Fatal(w)
	}
	q.FromMs = proto.Int64(at.UnixMilli())
	q.ToMs = proto.Int64(at.UnixMilli() + 1)
	if w := read("warden"); w.Crossing != 1 || w.Included != 0 {
		t.Fatal(w)
	}
}

func assertSharedAccounting(t *testing.T, s *commandService, first, second, id string) {
	t.Helper()
	for sub, who := range map[string]string{first: "alice", second: "bob"} {
		r, err := s.ReadCommand(t.Context(), commandRead(sub, who, false))
		r4Check(t, err)
		a := r.Msg.Accounting
		if !a.GetSubscriber() || a.PhysicalRequest != id || a.SourceStamp != "" || len(a.Attempts) != 1 ||
			a.Attempts[0].GetCpuUsec() != 300 {
			t.Fatalf("subscriber %s: %v", who, a)
		}
	}
}

func TestAccountingCoverage(t *testing.T) {
	w := &v1.CommandWindow{ToMs: 10}
	a := store.CommandCharge{Completed: proto.Int64(3), Feedback: &fleetv1.FleetFeedback{}}
	r4Check(t, addCommandCharge(w, a))
	if w.Included != 1 || w.CpuUsec != nil || w.CpuMeasured != 0 {
		t.Fatal(w)
	}
	a.Feedback.Readings = &fleetv1.FleetReadings{CpuUsec: proto.Int64(0)}
	r4Check(t, addCommandCharge(w, a))
	if w.Included != 2 || w.CpuUsec == nil || w.CpuMeasured != 1 || w.WallUsec != nil {
		t.Fatal(w)
	}
	w.Machine = "node"
	r4Check(t, addCommandCharge(w, a))
	if w.UnknownMachine != 1 || w.Included != 2 {
		t.Fatal(w)
	}
}
