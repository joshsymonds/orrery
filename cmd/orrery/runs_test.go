package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// fakeRuns is an in-process Runs service for the runs tests. It answers ListRuns with the runs of the repository the
// call names, or with all of them when it names none, and GetRun with the run of the id the call names and its tests,
// in the order given. A call for an id no run has is refused as not found, with the message orreryd gives. Each call is
// recorded as text.
type fakeRuns struct {
	runs  []*v1.ProcessRun
	tests map[int64][]*v1.ProcessRunTest

	mu    sync.Mutex
	calls []string
}

// received returns the calls the fake has received, in order.
func (f *fakeRuns) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// record appends call to the calls the fake has received.
func (f *fakeRuns) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// ListRuns implements enginev1connect.RunsHandler.
func (f *fakeRuns) ListRuns(
	_ context.Context,
	req *connect.Request[v1.ListRunsRequest],
) (*connect.Response[v1.ListRunsResponse], error) {
	repository := req.Msg.GetRepository()
	f.record(fmt.Sprintf("list repository=%q", repository))
	runs := make([]*v1.ProcessRun, 0, len(f.runs))
	for _, run := range f.runs {
		if repository == "" || run.GetRepository() == repository {
			runs = append(runs, run)
		}
	}
	return connect.NewResponse(&v1.ListRunsResponse{Runs: runs}), nil
}

// GetRun implements enginev1connect.RunsHandler.
func (f *fakeRuns) GetRun(
	_ context.Context,
	req *connect.Request[v1.GetRunRequest],
) (*connect.Response[v1.GetRunResponse], error) {
	id := req.Msg.GetId()
	f.record(fmt.Sprintf("get id=%d", id))
	for _, run := range f.runs {
		if run.GetId() == id {
			return connect.NewResponse(&v1.GetRunResponse{Run: run, Tests: f.tests[id]}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("id: no process run %d", id))
}

// serveRuns serves fake as Runs on the session socket beside a daemon socket in a temporary directory. It returns the
// daemon socket path that `--socket` names. The server is closed at cleanup.
func serveRuns(t *testing.T, fake enginev1connect.RunsHandler) string {
	t.Helper()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	ln, err := net.Listen("unix", protocol.SessionSocketPath(daemon))
	if err != nil {
		t.Fatalf("listen on the session socket: %v", err)
	}
	mux := http.NewServeMux()
	path, handler := enginev1connect.NewRunsHandler(fake)
	mux.Handle(path, handler)
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("close runs server: %v", err)
		}
	})
	return daemon
}

// runTestTime returns the unix milliseconds of 2026-12-01 at hour:minute UTC, the time the fixtures report.
func runTestTime(hour, minute int) int64 {
	return time.Date(2026, time.December, 1, hour, minute, 0, 0, time.UTC).UnixMilli()
}

// runsFixture returns a fake holding the process runs of the listing and show tests, newest first. Runs five and three
// are in repoA and run four in repoB, so the listing in the order orreryd gives interleaves them. Run five belongs to
// an epic, a task and a step, and has an exit, a machine and every measure set. Run three has no machine, and run four
// belongs to no epic, has no exit and was not measured, so its absent fields read as dashes. Run five's tests are kept
// shortest first, so a show that does not sort them fails.
func runsFixture(repoA, repoB string) *fakeRuns {
	return &fakeRuns{
		runs: []*v1.ProcessRun{
			{
				Id: 5, Kind: "step gate", Repository: repoA, Epic: "EPIC-1", Task: "T2", Step: "S4", Gate: "unit",
				Round: 1, Host: "lab", Argv: []string{"go", "test", "./..."}, CommandKey: "key-5", Workspace: repoA,
				Revision: "abc123", StartedMs: runTestTime(11, 58), EndedMs: runTestTime(12, 0), RunUsec: 1_500_000,
				Exit: proto.Int32(0), Killed: proto.Bool(false), CpuUsec: proto.Int64(1_200_000),
				PeakBytes: proto.Int64(104_857_600), HostLoadStart: proto.Float64(40.5), HostLoadEnd: proto.Float64(55),
				Machine: "vermissian", MachineInstance: "vermissian-1", MachineLoadStart: proto.Float64(30),
				MachineLoadEnd: proto.Float64(60), Output: repoA + "/out-5.log",
			},
			{
				Id: 4, Kind: "capture", Repository: repoB, Command: "just check", Host: "lab", Workspace: repoB,
				Revision: "123abc", EndedMs: runTestTime(11, 0), RunUsec: 250_000,
			},
			{
				Id:         3,
				Kind:       "implementer command",
				Repository: repoA,
				Epic:       "EPIC-1",
				Task:       "T1",
				Argv:       []string{"make"},
				Host:       "lab",
				Workspace:  repoA,
				Revision:   "def456",
				EndedMs:    runTestTime(10, 0),
				RunUsec:    2_000_000,
				Exit:       proto.Int32(2),
			},
		},
		tests: map[int64][]*v1.ProcessRunTest{
			5: {
				{Name: "TestQuick", Package: "orrery/internal/x", DurationUsec: 10_000, Outcome: "pass"},
				{Name: "TestSlow", Package: "orrery/internal/y", DurationUsec: 2_000_000, Outcome: "fail"},
				{Name: "TestMid", Package: "orrery/internal/x", DurationUsec: 500_000, Outcome: "skip"},
			},
		},
	}
}

// TestOrreryRunsCommand runs `orrery runs` against a fake Runs service on the session socket. The listing prints
// every run under its repository, or only one repository's runs with no path line. show prints a run's fields, then
// its tests, longest first. A missing or non-numeric ID, an extra argument or an unknown flag exits 2 with the usage
// and calls nothing, and an id no run has exits 1 with the refusal orreryd gives.
func TestOrreryRunsCommand(t *testing.T) {
	t.Parallel()
	repoA, err := filepath.Abs("repo-a")
	if err != nil {
		t.Fatalf("absolute path of repo-a: %v", err)
	}
	repoB, err := filepath.Abs("repo-b")
	if err != nil {
		t.Fatalf("absolute path of repo-b: %v", err)
	}

	t.Run("listing all repositories and one", func(t *testing.T) {
		t.Parallel()
		fake := runsFixture(repoA, repoB)
		daemon := serveRuns(t, fake)

		var all bytes.Buffer
		res := awaitOrrery(t, startOrrery(t, &all, "--socket", daemon, "runs"))
		if res.code != exitOK {
			t.Fatalf("listing exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
		}
		wantAll := repoA + "\n" +
			"5 step gate 2026-12-01T12:00:00Z 1.5s 0 vermissian change=EPIC-1 task=T2 step=S4 go test ./...\n" +
			"3 implementer command 2026-12-01T10:00:00Z 2s 2 - change=EPIC-1 task=T1 make\n" +
			repoB + "\n" +
			"4 capture 2026-12-01T11:00:00Z 250ms - - just check\n"
		if got := all.String(); got != wantAll {
			t.Errorf("listing stdout %q, want %q", got, wantAll)
		}

		var one bytes.Buffer
		res = awaitOrrery(t, startOrrery(t, &one, "--socket", daemon, "runs", "--repository", "repo-a"))
		if res.code != exitOK {
			t.Fatalf("listing one repository exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
		}
		wantOne := "5 step gate 2026-12-01T12:00:00Z 1.5s 0 vermissian change=EPIC-1 task=T2 step=S4 go test ./...\n" +
			"3 implementer command 2026-12-01T10:00:00Z 2s 2 - change=EPIC-1 task=T1 make\n"
		if got := one.String(); got != wantOne {
			t.Errorf("listing one repository stdout %q, want %q", got, wantOne)
		}

		want := []string{`list repository=""`, fmt.Sprintf("list repository=%q", repoA)}
		if got := fake.received(); !slices.Equal(got, want) {
			t.Errorf("orreryd received %q, want %q", got, want)
		}
	})

	t.Run("show prints a run and its tests longest first", func(t *testing.T) {
		t.Parallel()
		fake := runsFixture(repoA, repoB)
		daemon := serveRuns(t, fake)

		var five bytes.Buffer
		res := awaitOrrery(t, startOrrery(t, &five, "--socket", daemon, "runs", "show", "5"))
		if res.code != exitOK {
			t.Fatalf("show exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
		}
		wantFive := strings.Join([]string{
			"run 5",
			"kind step gate",
			"repository " + repoA,
			"change EPIC-1",
			"task T2",
			"step S4",
			"gate unit",
			"round 1",
			"host lab",
			"command go test ./...",
			"command key key-5",
			"workspace " + repoA,
			"revision abc123",
			"started 2026-12-01T11:58:00Z",
			"ended 2026-12-01T12:00:00Z",
			"duration 1.5s",
			"exit 0",
			"killed false",
			"cpu usec 1200000",
			"peak bytes 104857600",
			"host load start 40.5",
			"host load end 55",
			"machine vermissian",
			"machine instance vermissian-1",
			"machine load start 30",
			"machine load end 60",
			"output " + repoA + "/out-5.log",
			"tests 3",
			"2s fail orrery/internal/y TestSlow",
			"500ms skip orrery/internal/x TestMid",
			"10ms pass orrery/internal/x TestQuick",
		}, "\n") + "\n"
		if got := five.String(); got != wantFive {
			t.Errorf("show of run five stdout %q, want %q", got, wantFive)
		}

		var four bytes.Buffer
		res = awaitOrrery(t, startOrrery(t, &four, "--socket", daemon, "runs", "show", "4"))
		if res.code != exitOK {
			t.Fatalf("show of run four exit status %d, want %d; stderr %q", res.code, exitOK, res.stderr)
		}
		wantFour := strings.Join([]string{
			"run 4",
			"kind capture",
			"repository " + repoB,
			"change -",
			"task -",
			"step -",
			"gate -",
			"round 0",
			"host lab",
			"command just check",
			"command key -",
			"workspace " + repoB,
			"revision 123abc",
			"started -",
			"ended 2026-12-01T11:00:00Z",
			"duration 250ms",
			"exit -",
			"killed -",
			"cpu usec -",
			"peak bytes -",
			"host load start -",
			"host load end -",
			"machine -",
			"machine instance -",
			"machine load start -",
			"machine load end -",
			"output -",
			"tests 0",
		}, "\n") + "\n"
		if got := four.String(); got != wantFour {
			t.Errorf("show of run four stdout %q, want %q", got, wantFour)
		}

		if got, want := fake.received(), []string{"get id=5", "get id=4"}; !slices.Equal(got, want) {
			t.Errorf("orreryd received %q, want %q", got, want)
		}
	})

	t.Run("usage errors", func(t *testing.T) {
		t.Parallel()
		fake := runsFixture(repoA, repoB)
		daemon := serveRuns(t, fake)

		for _, args := range [][]string{
			{"runs", "show"},
			{"runs", "show", "five"},
			{"runs", "show", "5", "6"},
			{"runs", "show", "--bogus"},
			{"runs", "extra"},
			{"runs", "--bogus"},
			{"runs", "--repository"},
		} {
			bad := awaitOrrery(t, startOrrery(t, &bytes.Buffer{}, append([]string{"--socket", daemon}, args...)...))
			if bad.code != exitUsage {
				t.Errorf("%q exit status %d, want %d; stderr %q", args, bad.code, exitUsage, bad.stderr)
			}
			if !strings.Contains(bad.stderr, "usage: orrery") {
				t.Errorf("%q stderr %q does not print the usage", args, bad.stderr)
			}
		}
		if got := fake.received(); len(got) != 0 {
			t.Errorf("orreryd received %q for usage errors, want no calls", got)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		t.Parallel()
		fake := runsFixture(repoA, repoB)
		daemon := serveRuns(t, fake)

		var stdout bytes.Buffer
		res := awaitOrrery(t, startOrrery(t, &stdout, "--socket", daemon, "runs", "show", "9"))
		if res.code != exitFailure {
			t.Errorf("show of a missing run exit status %d, want %d; stderr %q", res.code, exitFailure, res.stderr)
		}
		if !strings.Contains(res.stderr, "orrery runs show: ") ||
			!strings.Contains(res.stderr, "id: no process run 9") {
			t.Errorf("show of a missing run stderr %q, want the refusal", res.stderr)
		}
		if stdout.Len() != 0 {
			t.Errorf("show of a missing run stdout %q, want nothing", stdout.String())
		}
		if got, want := fake.received(), []string{"get id=9"}; !slices.Equal(got, want) {
			t.Errorf("orreryd received %q, want %q", got, want)
		}
	})
}
