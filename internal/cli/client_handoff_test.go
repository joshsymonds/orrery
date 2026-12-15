package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

type handoffFixture struct {
	enginev1connect.UnimplementedPoolsHandler
	t                                   *testing.T
	mode                                string
	started                             chan string
	input                               *os.File
	calls, arms, acks, observed, starts atomic.Int32
}

func (f *handoffFixture) Write(p []byte) (int, error) {
	f.starts.Add(1)
	f.started <- string(p)
	return len(p), nil
}

func (f *handoffFixture) Acquire(
	ctx context.Context,
	req *connect.Request[v1.AcquireRequest],
	s *connect.ServerStream[v1.AcquireResponse],
) error {
	n := f.calls.Add(1)
	s.ResponseHeader().Set("Orrery-Client-Terminal", "1")
	s.ResponseHeader().Set("Orrery-Client-Local", "node")
	id := "first"
	if n > 1 && (req.Msg.GetGrantId() != id || n != 2) {
		f.t.Errorf("unexpected reclaim %d: %v", n, req.Msg)
		return connect.NewError(connect.CodeFailedPrecondition, fleet.ErrStaleRuling)
	}
	if n == 2 {
		if f.mode == "stop" {
			if req.Header().Get("Orrery-After-Stop") != "1" || f.acks.Load() != 1 {
				f.t.Error("reoffer without settlement")
			}
			id = "second"
		} else if f.mode != "reconnect" || req.Header().Get("Orrery-After-Stop") != "" {
			f.t.Error("unexpected reoffer")
		}
	}
	event := grantedWith(id, poolMembers("tests", "one"))
	if f.mode == "fast-exit" {
		event = grantedWith(id)
	}
	event.GetGranted().RequestId = "request"
	if err := s.Send(event); err != nil {
		return err
	}
	if n == 1 && (f.mode == "reconnect" || f.mode == "stop" || f.mode == "lost-ack") {
		return f.interrupt(ctx, s)
	}
	if n == 2 && f.mode == "reconnect" {
		if _, err := f.input.WriteString("finish\n"); err != nil {
			f.t.Error(err)
		}
	}
	<-ctx.Done()
	return nil
}

func (f *handoffFixture) interrupt(ctx context.Context, s *connect.ServerStream[v1.AcquireResponse]) error {
	select {
	case line := <-f.started:
		if line != "first\n" {
			f.t.Errorf("start %q", line)
		}
	case <-ctx.Done():
		return nil
	}
	if f.mode == "reconnect" {
		return nil
	}
	if err := s.Send(
		&v1.AcquireResponse{Event: &v1.AcquireResponse_Stop{Stop: &v1.AcquireStop{Members: []string{"one"}}}},
	); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

func (f *handoffFixture) Status(
	_ context.Context,
	req *connect.Request[v1.PoolsStatusRequest],
) (*connect.Response[v1.PoolsStatusResponse], error) {
	id := req.Header().Get("Orrery-Client-Terminal")
	if id == "" || req.Header().Get("Orrery-Client-Exit") != "" || req.Header().Get("Orrery-Client-Stopped") != "" ||
		f.observed.Load() != f.acks.Add(1) {
		f.t.Error("terminal notification missing observation or sent hints")
	}
	if f.mode == "lost-ack" {
		return nil, connect.NewError(connect.CodeUnavailable, fleet.ErrRulingsUnavailable)
	}
	reply := connect.NewResponse(&v1.PoolsStatusResponse{})
	reply.Header().Set("Orrery-Client-Settled", id)
	return reply, nil
}

func (f *handoffFixture) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	var in struct {
		Arm        *hostrelay.ClientHandoff
		BeforeReap *hostrelay.ClientRecord
	}
	if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
		f.t.Error(err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if in.Arm != nil {
		f.arm(w, in.Arm)
		return
	}
	r := *in.BeforeReap
	if r.State != hostrelay.ClientLive || r.EventID != "" || r.ExitCode != 0 {
		f.t.Error("client supplied evidence")
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", r.Child.PID))
	fields := strings.Fields(string(data[bytes.LastIndexByte(data, ')')+1:]))
	if err != nil || len(fields) < 50 || fields[0] != "Z" {
		f.t.Error("child not held for observation", err)
		w.WriteHeader(http.StatusConflict)
		return
	}
	status, err := strconv.Atoi(fields[52-3])
	r.State = hostrelay.ClientExited
	want := 17 << 8
	if (f.mode == "stop" || f.mode == "lost-ack") && r.Attempt.Use.Attempt.GrantID == "first" {
		want = int(syscall.SIGTERM)
		r.State = hostrelay.ClientStopped
	}
	if err != nil || status != want {
		f.t.Errorf("kernel status %d, want %d: %v", status, want, err)
	}
	r.ExitCode = status
	r.EventID = r.Attempt.Use.Attempt.GrantID
	f.observed.Add(1)
	f.reply(w, r)
}

func (f *handoffFixture) arm(w http.ResponseWriter, h *hostrelay.ClientHandoff) {
	f.arms.Add(1)
	if !h.Valid() || h.RequestID != "request" || h.Child.PID != h.Child.Group {
		f.t.Error("invalid binding")
	}
	cmd, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", h.Child.PID))
	if err != nil || string(cmd) != strings.Join(h.Request.GetCommand(), "\x00")+"\x00" {
		f.t.Error("wrong exec image", err)
	}
	members := []fleet.Member{{Host: "pool-host", Pool: "tests", Name: "one"}}
	if f.mode == "fast-exit" {
		members = nil
	}
	if !slices.Equal(h.Members, members) {
		f.t.Error("changed members")
	}
	if f.mode == "refused-handoff" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	r := liveBinding(*h)
	if f.mode == "wrong-attempt" {
		r.Attempt.Use.Attempt.GrantID = "other"
	}
	f.reply(w, r)
}

func (f *handoffFixture) reply(w http.ResponseWriter, r hostrelay.ClientRecord) {
	if err := json.NewEncoder(w).Encode(r); err != nil {
		f.t.Error(err)
	}
}

func liveBinding(h hostrelay.ClientHandoff) hostrelay.ClientRecord {
	ticks, _ := hostexec.LocalPeerProcess(os.Getpid())
	m := &fv.FleetMachine{MachineId: "machine", Incarnation: "device"}
	peer := fleet.ClientProcess{
		Host:        "node",
		PID:         os.Getpid(),
		Start:       ticks,
		UID:         uint32(os.Geteuid()),
		BootID:      "boot",
		MachineID:   m.MachineId,
		Incarnation: m.Incarnation,
	}
	return hostrelay.ClientRecord{Child: h.Child, State: hostrelay.ClientLive, Attempt: hostrelay.ClientAttempt{
		Lease: fleet.ClientLease{Process: peer, Directory: "/src", Work: h.Work},
		Use: fleet.Use{
			Snapshot:   fleet.SnapshotRef{ID: "snapshot"},
			DecisionID: "decision-" + h.GrantID,
			Version:    fleet.RequestVersion{RequestID: h.RequestID},
			Attempt: fleet.AttemptFence{
				RequestID: h.RequestID,
				GrantID:   h.GrantID,
				AttemptID: "attempt-" + h.GrantID,
				HolderID:  "holder",
				LeaseID:   "lease-" + h.GrantID,
				Machine:   m,
			},
			Placement: fleet.Placement{HolderID: "holder", RouteID: "route", Destination: m, Members: h.Members},
		},
	}}
}

func TestFleetR9_ClientHandoff(t *testing.T) {
	for _, mode := range []string{"fast-exit", "withheld", "wrong-attempt", "refused-handoff", "reconnect", "stop", "lost-ack"} {
		t.Run(mode, func(t *testing.T) { testHandoff(t, mode) })
	}
}

func testHandoff(t *testing.T, mode string) {
	t.Helper()
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := in.Close(); err != nil {
			t.Error(err)
		}
		if err := out.Close(); err != nil {
			t.Error(err)
		}
	}()
	f := &handoffFixture{t: t, mode: mode, started: make(chan string, 4), input: out}
	mux := http.NewServeMux()
	mux.Handle(enginev1connect.NewPoolsHandler(f))
	mux.Handle(hostrelay.ClientLocalPath, f)
	socket := filepath.Join(t.TempDir(), "s")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(mux)
	if err := srv.Listener.Close(); err != nil {
		t.Fatal(err)
	}
	srv.Listener = ln
	srv.Start()
	defer srv.Close()
	script := "echo $ORRERY_GRANT; exit 17"
	if mode == "reconnect" || mode == "stop" || mode == "lost-ack" {
		script = "echo $ORRERY_GRANT; if [ \"$ORRERY_GRANT\" = first ]; then read -r line; fi; exit 17"
	}
	argv := []string{"sh", "-c", script}
	var stderr bytes.Buffer
	retry := make(chan time.Time)
	close(retry)
	cfg := cli.RunConfig{
		ClientLocal: cli.SessionClientLocal(socket),
		Pools:       enginev1connect.NewPoolsClient(cli.SessionHTTPClient(socket), cli.SessionBaseURL),
		Request: &v1.AcquireRequest{
			ClientPid: int32(os.Getpid()),
			Command:   argv,
		},
		Argv:       argv,
		Stdin:      in,
		Stdout:     f,
		Stderr:     &stderr,
		RetryAfter: func(time.Duration) <-chan time.Time { return retry },
		After:      func(time.Duration) <-chan time.Time { return nil },
	}
	if mode != "fast-exit" {
		cfg.Request.Pools = []*v1.PoolDefinition{{Name: "tests", Host: "pool-host", Members: []string{"one"}}}
		cfg.Request.Needs = []*v1.PoolNeed{{Pool: "tests", Count: 1}}
	}
	want, starts, calls, arms := 17, 1, 1, 1
	switch mode {
	case "withheld":
		cfg.ClientLocal = nil
		want, starts, arms = cli.ExitNoGrant, 0, 0
	case "wrong-attempt", "refused-handoff":
		want, starts = cli.ExitNoGrant, 0
	case "lost-ack":
		want = cli.ExitNoGrant
	case "reconnect":
		calls = 2
	case "stop":
		starts, calls, arms = 2, 2, 2
	}
	got := cli.RunWithGrant(t.Context(), cfg)
	count := int(f.starts.Load())
	if got != want || count != starts || int(f.calls.Load()) != calls || int(f.arms.Load()) != arms ||
		int(f.observed.Load()) != starts ||
		int(f.acks.Load()) != starts {
		t.Fatalf(
			"exit %d, starts %d, acquires %d, arms %d, observed %d, notifications %d: %s",
			got,
			count,
			f.calls.Load(),
			f.arms.Load(),
			f.observed.Load(),
			f.acks.Load(),
			stderr.String(),
		)
	}
	if mode == "lost-ack" && !strings.Contains(stderr.String(), "reconciliation") {
		t.Fatal(stderr.String())
	}
}
