package delivery

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/stepmcp"
	"github.com/joshsymonds/orrery/internal/store"
)

// Stand in only for the authenticated transport. Exercise the role tool, the
// controller read after restart and the production store together.
type pressureClient struct{ *Controller }

func (client pressureClient) Inspect(
	ctx context.Context,
	r *connect.Request[v1.InspectRequest],
) (*connect.Response[v1.InspectResponse], error) {
	return client.inspect(ctx, engineer, r.Msg)
}

func savePressure(t *testing.T, db *store.Store, host string, at time.Time, load, memory float64) {
	t.Helper()
	h := &fleet.Health{
		Time: timestamppb.New(at), StatsUnread: "private-status", Build: "private-build",
		Readings: &fleet.HostReadings{LoadPercent: load, MemoryPercent: memory},
	}
	if load < 0 {
		h.Readings, h.ReadingsUnread = nil, "private-diagnostic"
	}
	data, err := proto.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SaveHostHealth(t.Context(), host, at, at, data); err != nil {
		t.Fatal(err)
	}
}

func TestPressureToolAfterRestart(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	s := f.state(t)
	s.change("render").Engineer = engineer
	s.Placement = &v1.DesignPlacement{Host: "moved"}
	now := time.Unix(1800000000, 0)
	start := now.Add(-time.Minute)
	end := now.Add(-10 * time.Second)
	attempt := func(id, host string, from, to int64) *v1.CommandAttempt {
		return &v1.CommandAttempt{
			Id: id, Host: host, Started: from, Ended: to, Execution: "private-" + id,
			Subject: subject(changeKind, "other"), Manifest: &v1.InputManifest{Argv: []string{"private-command"}},
		}
	}
	a := attempt("check", "builder", start.UnixMilli(), end.UnixMilli())
	a.Subject = subject(candidateKind, "fixed")
	a.Status = &v1.ExecutionStatus{Phase: failed}
	s.Attempts = []*v1.CommandAttempt{
		a,
		attempt("private-overlap", "builder", start.UnixMilli()-1, start.UnixMilli()+1),
		attempt("private-open", "builder", start.UnixMilli()+1, 0),
		attempt("private-later", "builder", end.UnixMilli(), 0),
		attempt("private-earlier", "builder", start.UnixMilli()-1, start.UnixMilli()),
		attempt("private-queued", "builder", 0, 0),
		attempt("private-elsewhere", "moved", start.UnixMilli(), 0),
	}
	s.record.Consumers = map[string]string{"joined": a.Id}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := f.db.ApplyEngine(ctx, []store.EngineOp{
		store.StepAdd{ID: engineer, Host: "builder"},
		store.StepAdd{ID: "private-step", Host: "builder", Prompt: "private-prompt"},
		store.StepAdd{ID: "private-local", Host: "local"},
	}, now); err != nil {
		t.Fatal(err)
	}
	savePressure(t, f.db, "builder", start.Add(-time.Second), 900, 99)
	savePressure(t, f.db, "builder", start.Add(time.Second), 150, 41)
	savePressure(t, f.db, "builder", start.Add(2*time.Second), -1, 0)
	savePressure(t, f.db, "builder", end.Add(-time.Second), 80, 90)
	// The store indexes reports by whole receipt second. The host's report
	// time distinguishes a sample just after the command ended.
	savePressure(t, f.db, "builder", end.Add(time.Millisecond), 903, 99)
	savePressure(t, f.db, "builder", now, 0, 20)
	savePressure(t, f.db, "local", end, 901, 99)
	savePressure(t, f.db, "moved", end, 902, 99)
	c := f.restarted()
	c.now = func() time.Time { return now }
	table, err := stepmcp.NewDeliveryTable(pressureClient{c}, stepmcp.WithDeliveryRole(engineer))
	if err != nil {
		t.Fatal(err)
	}
	result, err := table.Call(ctx, "delivery_inspect", []byte(`{"designId":"example","part":"pressure","id":"joined"}`))
	if err != nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("pressure read: %+v %v", result, err)
	}
	got := result.Content[0].Text
	for _, want := range []string{"builder", "check", "2/4", "80%–150%", "41%–90%", "load 0%", "memory 20%",
		"overlapping 2", "open now 2", "other open steps 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	for _, unwanted := range []string{"private", "900%", "901%", "902%", "903%", "moved", "local"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("unexpected %q in %s", unwanted, got)
		}
	}
	if after := f.state(t); after.version != s.version || !proto.Equal(after.Design, s.Design) {
		t.Fatal("pressure inspection changed the record")
	}
}

func TestPressureScopeAndUnavailableFacts(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	s := f.state(t)
	s.change("render").Engineer = engineer
	now := time.Unix(1800000000, 0)
	f.now = func() time.Time { return now }
	start := now.Add(-time.Minute)
	a := &v1.CommandAttempt{
		Id: "slow", Host: "builder", Subject: subject(changeKind, "render"),
		Execution: "one", Started: start.UnixMilli(), Status: &v1.ExecutionStatus{Phase: running},
	}
	s.Attempts = []*v1.CommandAttempt{a, {Id: "outside", Subject: subject(changeKind, "elsewhere")}}
	s.Invocations = append(s.Invocations, &v1.Invocation{
		Id: "former", State: running, Role: engineer, Generation: 1, Subject: a.Subject,
	})
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ actor, id string }{
		{engineer, "outside"}, {engineer, "missing"}, {reviewer, "slow"}, {"former", "slow"}, {"unknown", "slow"},
	} {
		_, err := f.inspect(ctx, tc.actor, &v1.InspectRequest{DesignId: s.id, Part: "pressure", Id: tc.id})
		if connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("%+v got %v", tc, err)
		}
	}
	wait := &v1.InspectRequest{DesignId: s.id, Part: "pressure", Id: a.Id, Await: true}
	if _, err := f.inspect(ctx, engineer, wait); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("pressure is a snapshot, got %v", err)
	}

	read := func(wants ...string) {
		t.Helper()
		r, err := f.inspect(ctx, engineer, &v1.InspectRequest{DesignId: s.id, Part: "pressure", Id: a.Id})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(r.Msg.Diff, want) {
				t.Errorf("missing %q in %s", want, r.Msg.Diff)
			}
		}
		if strings.Contains(r.Msg.Diff, "private") || strings.Contains(r.Msg.Diff, "load 0%") {
			t.Error(r.Msg.Diff)
		}
	}
	savePressure(t, f.db, "local", now, 0, 50)
	read("no retained", "open now 0", "other open steps 0")
	savePressure(t, f.db, "builder", start.Add(-time.Minute), 120, 25)
	read("stale", "load 120%", "no retained")
	savePressure(t, f.db, "builder", now, -1, 0)
	read("0/1", "readings unavailable")
	savePressure(t, f.db, "builder", now, 40, 75)
	read("1/2", "load 40%", "memory 75%", "running")
	savePressure(t, f.db, "builder", now, math.NaN(), 10)
	read("1/3", "readings unavailable")
	if err := f.db.SaveHostHealth(ctx, "builder", now, now, []byte("private-corrupt")); err != nil {
		t.Fatal(err)
	}
	read("1/4", "readings unavailable")
	savePressure(t, f.db, "builder", now.Add(time.Second), 55, 33)
	read("1/4", "future timestamp")
	a.Started = 0
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	read("Dispatch window unavailable")
	a.Host = ""
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	read("host unknown")
}
