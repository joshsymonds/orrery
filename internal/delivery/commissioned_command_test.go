package delivery

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/peer"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// Give the test process a real local session peer and holder record.
func commandPeer(t *testing.T, c *Controller, actor string) context.Context {
	t.Helper()
	root := filepath.Dir(c.root)
	dir, err := holder.SessionDir(filepath.Join(root, "holders"), actor)
	if err != nil {
		t.Fatal(err)
	}
	if err = holder.PrepareDir(dir); err != nil {
		t.Fatal(err)
	}
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		t.Fatal(err)
	}
	const startField = 22 - 3
	line := string(stat)
	start := strings.Fields(line[strings.LastIndexByte(line, ')')+1:])[startField]
	pids := holder.Pids{Child: os.Getpid(), ChildStart: start}
	if err = holder.WritePids(filepath.Join(dir, holder.PidsName), pids); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(root, "peer"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	conn, err := new(net.Dialer).DialContext(t.Context(), "unix", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	return peer.ConnContext(t.Context(), conn)
}

func commissionedRequest(actor string, q *v1.RunCommandRequest) *connect.Request[v1.RunCommandRequest] {
	r := connect.NewRequest(q)
	r.Header().Set(protocol.HeaderSession, actor)
	return r
}

func commissionedEngineer(t *testing.T) (*captureFixture, context.Context, string) {
	t.Helper()
	f := newCaptureFixture(t)
	s := f.state(t)
	actor := protocol.NewDeliverySession(engineer)
	s.invocation(engineer).Id = actor
	s.Changes[0].Engineer = actor
	s.Changes[0].Commission.Blueprints = []string{"rendering"}
	s.agreement().Blueprints = []*v1.Blueprint{{Id: "rendering"}}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	return f, commandPeer(t, f.Controller, actor), actor
}

func TestCommissionedCommandEvidence(t *testing.T) {
	f, ctx, actor := commissionedEngineer(t)
	body := strings.Repeat("sample ", 40)
	q := &v1.RunCommandRequest{
		DesignId: "example", Generation: 1, OperationId: "measure",
		Argv:       []string{"sh", "-c", `printf %s "$1"; exit 7`, "sh", body, "--token", "private-example"},
		Blueprints: []string{"rendering"}, Revision: f.base,
	}
	submit := commissionedRequest(actor, q)
	start, err := f.commissionedCommand(ctx, submit)
	if err != nil {
		t.Fatal(err)
	}
	a := start.Msg.Attempt
	if a.GetActor() != actor || a.Origin != baseCapture || a.Id != q.OperationId ||
		start.Msg.Phase != running || start.Msg.ExitCode != nil || start.Msg.Observation != nil {
		t.Fatal(start.Msg)
	}
	if err = f.advance(ctx, f.state(t)); err != nil {
		t.Fatal(err)
	}
	read := commissionedRequest(actor, &v1.RunCommandRequest{
		DesignId: q.DesignId, OperationId: q.OperationId, Await: true,
	})
	end, err := f.commissionedCommand(ctx, read)
	f.Wait()
	if err != nil {
		t.Fatal(err)
	}
	got := end.Msg
	o := got.Observation
	if got.OperationId != q.OperationId || got.Execution == "" || got.Execution != a.Execution ||
		got.Host != "local" || got.Phase != failed || got.GetExitCode() != 7 || got.Output != body ||
		!got.Redacted || got.Truncated || o.GetId() != got.Attempt.GetObservation() ||
		o.GetActor() != actor || o.Evidence.Text != body || !slices.Equal(o.Evidence.Blueprints, q.Blueprints) ||
		got.Limitation != o.Evidence.Limitations || strings.Contains(got.String(), "private-example") {
		t.Fatal(got)
	}
	restarted := f.restarted()
	for _, req := range []*connect.Request[v1.RunCommandRequest]{read, submit} {
		again, failure := restarted.commissionedCommand(ctx, req)
		if failure != nil || !proto.Equal(again.Msg, got) {
			t.Fatal(again, failure)
		}
	}
	q.Argv = []string{"false"}
	if _, err = restarted.commissionedCommand(ctx, submit); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatal("changed submission", err)
	}
}

func TestCommissionedCommandCancellation(t *testing.T) {
	f, ctx, actor := commissionedEngineer(t)
	q := &v1.RunCommandRequest{
		DesignId: "example", Generation: 1, OperationId: strings.Repeat("c", 128), Argv: []string{"true"},
	}
	submit := commissionedRequest(actor, q)
	if _, err := f.commissionedCommand(ctx, submit); err != nil {
		t.Fatal(err)
	}
	cancel := commissionedRequest(actor, &v1.RunCommandRequest{
		DesignId: q.DesignId, Generation: 1, OperationId: q.OperationId, Cancel: true,
	})
	if _, err := f.commissionedCommand(t.Context(), cancel); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("unauthenticated stop", err)
	}
	for range 2 {
		stop, err := f.commissionedCommand(ctx, cancel)
		if err != nil || stop.Msg.Attempt.GetCancel() != stopped || stop.Msg.Phase != "canceling" {
			t.Fatal(stop, err)
		}
	}
	s := f.state(t)
	if len(s.record.Operations) != 2 || len(s.Attempts) != 1 {
		t.Fatal("expected one capture and a separate, replayable stop", s.record.Operations)
	}
	if err := f.advance(ctx, s); err != nil {
		t.Fatal(err)
	}
	f.Wait()
	cancel.Msg.Await = true
	result, err := f.restarted().commissionedCommand(ctx, cancel)
	if err != nil || result.Msg.Phase != stopped || result.Msg.Attempt.Ended == 0 ||
		!strings.Contains(result.Msg.Limitation, stopped) {
		t.Fatal(result, err)
	}
}

func TestCommissionedCommandSchedule(t *testing.T) {
	f, ctx, actor := commissionedEngineer(t)
	s := f.state(t)
	f.discover(ctx, s)
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	q := &v1.RunCommandRequest{
		DesignId: "example", Generation: 1, OperationId: "placed", Argv: []string{"true"},
		Schedule: &v1.Schedule{Cpus: 2, MemoryMib: 512, Reuse: true},
	}
	start, err := f.commissionedCommand(ctx, commissionedRequest(actor, q))
	if err != nil {
		t.Fatal(err)
	}
	got := start.Msg
	if got.Phase != pending || got.Placement == nil || !proto.Equal(got.Placement, got.Attempt.Placement) ||
		!proto.Equal(got.Attempt.Schedule, q.Schedule) || !proto.Equal(got.Attempt, f.state(t).attempt(q.OperationId)) {
		t.Fatal(got)
	}
	// A withdrawal before dispatch has a reason but no execution result.
	stop := commissionedRequest(actor, &v1.RunCommandRequest{
		DesignId: q.DesignId, Generation: 1, OperationId: q.OperationId, Cancel: true,
	})
	if _, err = f.commissionedCommand(ctx, stop); err != nil {
		t.Fatal(err)
	}
	if err = f.advance(ctx, f.state(t)); err != nil {
		t.Fatal(err)
	}
	read := commissionedRequest(actor, &v1.RunCommandRequest{DesignId: q.DesignId, OperationId: q.OperationId})
	end, err := f.commissionedCommand(ctx, read)
	if err != nil || end.Msg.Phase != stopped || end.Msg.Limitation != neverDispatched ||
		end.Msg.ExitCode != nil || end.Msg.Observation != nil {
		t.Fatal(end, err)
	}
}

func TestCommissionedCommandGuards(t *testing.T) {
	f, ctx, actor := commissionedEngineer(t)
	q := &v1.RunCommandRequest{DesignId: "example", Generation: 1, OperationId: "guarded", Argv: []string{"true"}}
	deny := func(ctx context.Context, req *v1.RunCommandRequest, want connect.Code) {
		t.Helper()
		if _, err := f.commissionedCommand(ctx, commissionedRequest(actor, req)); connect.CodeOf(err) != want {
			t.Errorf("%v got %v, want %v", req, err, want)
		}
	}
	deny(t.Context(), q, connect.CodePermissionDenied)
	for _, change := range []func(*v1.RunCommandRequest){
		func(r *v1.RunCommandRequest) { r.DesignId = "" },
		func(r *v1.RunCommandRequest) { r.OperationId = "" },
		func(r *v1.RunCommandRequest) { r.Cancel = true },
		func(r *v1.RunCommandRequest) { r.Argv = []string{""} },
		func(r *v1.RunCommandRequest) { r.Directory = "elsewhere" },
		func(r *v1.RunCommandRequest) { r.Blueprints = []string{"missing"} },
		func(r *v1.RunCommandRequest) { r.Schedule = &v1.Schedule{Cpus: 1, MemoryMib: -1} },
	} {
		r := proto.CloneOf(q)
		change(r)
		deny(ctx, r, connect.CodeInvalidArgument)
	}
	q.Generation++
	deny(ctx, q, connect.CodeFailedPrecondition)
	q.Generation--
	q.Readback = true
	deny(ctx, q, connect.CodePermissionDenied)
	q.Readback = false
	q.Release, q.Destination = "fixed", "true"
	deny(ctx, q, connect.CodePermissionDenied)
	q.Release, q.Destination = "", ""
	q.Host = "unapproved"
	deny(ctx, q, connect.CodePermissionDenied)
	q.Host = ""
	if len(f.state(t).Attempts) != 0 {
		t.Fatal("refused command created an attempt")
	}
	if _, err := f.commissionedCommand(ctx, commissionedRequest(actor, q)); err != nil {
		t.Fatal(err)
	}
	read := &v1.RunCommandRequest{DesignId: q.DesignId, OperationId: q.OperationId}
	deny(t.Context(), read, connect.CodePermissionDenied)
	s := f.state(t)
	other := &v1.Change{Commission: &v1.Commission{Id: "unrelated"}, Generation: 1}
	s.Changes = append(s.Changes, other)
	s.assign(other, "commission")
	s.invocation(other.Engineer).State = running
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	otherCtx := commandPeer(t, f.Controller, other.Engineer)
	for _, cancel := range []bool{false, true} {
		req := commissionedRequest(other.Engineer, &v1.RunCommandRequest{
			DesignId: q.DesignId, Generation: 1, OperationId: q.OperationId, Cancel: cancel,
		})
		if _, err := f.commissionedCommand(otherCtx, req); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatal("unrelated Change", req, err)
		}
	}
	s = f.state(t)
	if a := s.attempt(q.OperationId); a.Cancel != "" {
		t.Fatal("unauthorized stop", a)
	}
	s.invocation(actor).State = ended
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	deny(ctx, read, connect.CodePermissionDenied)
	deny(ctx, q, connect.CodePermissionDenied)
}

func TestCommissionedCommandReview(t *testing.T) {
	f := newCaptureFixture(t)
	s := f.state(t)
	actor := protocol.NewDeliverySession(experiment)
	i := s.invocation(reviewer)
	i.Id = actor
	s.Reviews[0].Assignments = []string{actor}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	ctx := commandPeer(t, f.Controller, actor)
	q := &v1.RunCommandRequest{DesignId: "example", Generation: 1, OperationId: "probe", Argv: []string{"true"}}
	r := commissionedRequest(actor, q)
	if _, err := f.commissionedCommand(ctx, r); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("asynchronous experiment", err)
	}
	q.Await = true
	result, err := f.commissionedCommand(ctx, r)
	if err != nil || result.Msg.Phase != passed || result.Msg.ExitCode == nil ||
		result.Msg.Observation.GetId() != q.OperationId {
		t.Fatal(result, err)
	}
	// The ledger controls access even if the session still hints at an experiment.
	s = f.state(t)
	s.invocation(actor).ReviewTask.Stage = discovery
	if err = f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"probe", "another"} {
		q.OperationId = op
		if _, err = f.commissionedCommand(ctx, r); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatal("static Review", op, err)
		}
	}
}

func TestCommissionedCommandDirector(t *testing.T) {
	f := newCaptureFixture(t)
	s := f.state(t)
	s.DirectorSession = "conversation"
	s.Releases = []*v1.Release{{
		Candidate: "fixed", Destinations: []string{"app"},
		Attempts: []*v1.Effect{{Destination: "app", Confirmed: true}},
	}}
	ctx := commandPeer(t, f.Controller, s.DirectorSession)
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	q := &v1.RunCommandRequest{
		DesignId: s.id, Generation: 1, OperationId: "installed",
		Argv: []string{"app", "--version"}, Release: "fixed", Destination: "app",
	}
	start, err := f.commissionedCommand(ctx, commissionedRequest(s.DirectorSession, q))
	if err != nil || start.Msg.Attempt.GetOrigin() != installedCapture ||
		!proto.Equal(start.Msg.Attempt.Subject, subject(releaseKind, q.Release)) {
		t.Fatal(start, err)
	}
}
