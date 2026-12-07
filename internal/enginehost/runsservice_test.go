package enginehost

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// The repositories the Runs tests record under.
const (
	runTestRepoA = "/work/runs-service-a"
	runTestRepoB = "/work/runs-service-b"
)

// startRunsServer serves the Runs service over runs on a sessions socket in a temporary directory, and returns the
// client that dials it. The server stops at cleanup.
func startRunsServer(t *testing.T, runs RunStore) enginev1connect.RunsClient {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sessions.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- ServeWith(ctx, ln, ServeConfig{Runs: runs}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeWith after cleanup: %v", err)
		}
	})
	return enginev1connect.NewRunsClient(unixHTTPClient(t, path), "http://runs.invalid")
}

// recordRunTest records run in st and returns its id, failing the test when the store refuses it.
func recordRunTest(t *testing.T, st *store.Store, run store.ProcessRun) int64 {
	t.Helper()
	id, err := st.RecordProcessRun(t.Context(), run)
	if err != nil {
		t.Fatalf("RecordProcessRun of %s in %s: %v", run.Kind, run.Repository, err)
	}
	return id
}

// runIDsOf returns the ids of runs, in order.
func runIDsOf(runs []*v1.ProcessRun) []int64 {
	ids := make([]int64, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.GetId())
	}
	return ids
}

// TestRunsRPC checks the Runs service over a store holding runs in two repositories: ListRuns lists a repository's runs
// newest first and every repository's for an empty repository, GetRun returns a run with every field mapped and its
// tests longest first, and a run with its optional fields absent has them unset, an unknown id is NotFound, and a
// server with no store refuses every call as unavailable.
func TestRunsRPC(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	oldID := recordRunTest(t, st, store.ProcessRun{
		Kind: store.ProcessRunCapture, Repository: runTestRepoA, Ended: time.UnixMilli(1_700_000_010_000),
	})
	exit, killed := 0, false
	newID := recordRunTest(t, st, store.ProcessRun{
		Kind: store.ProcessRunStepGate, Repository: runTestRepoA, Epic: "epic-runs", Task: "task-runs",
		Step: "step-runs", Gate: "gate-runs", Round: 2, Host: "host-runs", Argv: []string{"go", "test", "./..."},
		Workspace: runTestRepoA, Revision: "rev-runs", Started: time.UnixMilli(1_700_000_100_123),
		Ended: time.UnixMilli(1_700_000_300_456), RunUsec: 200_333_000, Exit: &exit, Killed: &killed,
		Cost:          &store.GateCost{CPUUsec: 5_000_000, PeakBytes: 1 << 20},
		HostLoadStart: proto.Float64(40.5), HostLoadEnd: proto.Float64(61.25),
		Machine: "box-runs", MachineInstance: "i-runs", MachineLoadStart: proto.Float64(10),
		MachineLoadEnd: proto.Float64(20), Output: "/out/runs-new.log",
	})
	midID := recordRunTest(t, st, store.ProcessRun{
		Kind: store.ProcessRunNodeCheck, Repository: runTestRepoA, Command: "npm test",
		Ended: time.UnixMilli(1_700_000_200_000),
	})
	bID := recordRunTest(t, st, store.ProcessRun{
		Kind: store.ProcessRunReleaseStep, Repository: runTestRepoB, Ended: time.UnixMilli(1_700_000_250_000),
	})
	if err := st.RecordProcessRunTests(t.Context(), midID, []store.ProcessRunTest{
		{Name: "TestShort", Package: "pkg/a", Duration: 5 * time.Millisecond, Outcome: store.TestFailed},
		{Name: "TestLong", Package: "pkg/b", Duration: time.Second, Outcome: store.TestPassed},
	}); err != nil {
		t.Fatalf("RecordProcessRunTests of run %d: %v", midID, err)
	}
	client := startRunsServer(t, st)

	t.Run("ListRuns_one_repository_newest_first", func(t *testing.T) {
		t.Parallel()
		listed, err := client.ListRuns(t.Context(), connect.NewRequest(&v1.ListRunsRequest{Repository: runTestRepoA}))
		if err != nil {
			t.Fatalf("ListRuns of %s: %v", runTestRepoA, err)
		}
		if got, want := runIDsOf(listed.Msg.GetRuns()), []int64{newID, midID, oldID}; !slices.Equal(got, want) {
			t.Errorf("ListRuns of %s lists runs %v, want %v", runTestRepoA, got, want)
		}
		one, err := client.ListRuns(t.Context(), connect.NewRequest(&v1.ListRunsRequest{Repository: runTestRepoB}))
		if err != nil {
			t.Fatalf("ListRuns of %s: %v", runTestRepoB, err)
		}
		if got, want := runIDsOf(one.Msg.GetRuns()), []int64{bID}; !slices.Equal(got, want) {
			t.Errorf("ListRuns of %s lists runs %v, want %v", runTestRepoB, got, want)
		}
	})

	t.Run("ListRuns_every_repository_for_empty_repository", func(t *testing.T) {
		t.Parallel()
		every, err := client.ListRuns(t.Context(), connect.NewRequest(&v1.ListRunsRequest{}))
		if err != nil {
			t.Fatalf("ListRuns of every repository: %v", err)
		}
		if got, want := runIDsOf(every.Msg.GetRuns()), []int64{newID, bID, midID, oldID}; !slices.Equal(got, want) {
			t.Errorf("ListRuns of every repository lists runs %v, want %v", got, want)
		}
	})

	t.Run("GetRun_maps_every_field_and_lists_tests_longest_first", func(t *testing.T) {
		t.Parallel()
		got, err := client.GetRun(t.Context(), connect.NewRequest(&v1.GetRunRequest{Id: newID}))
		if err != nil {
			t.Fatalf("GetRun of run %d: %v", newID, err)
		}
		want := &v1.GetRunResponse{Run: &v1.ProcessRun{
			Id: newID, Kind: store.ProcessRunStepGate, Repository: runTestRepoA, Epic: "epic-runs", Task: "task-runs",
			Step: "step-runs", Gate: "gate-runs", Round: 2, Host: "host-runs", Argv: []string{"go", "test", "./..."},
			CommandKey: "go test ./...", Workspace: runTestRepoA, Revision: "rev-runs",
			StartedMs: 1_700_000_100_123, EndedMs: 1_700_000_300_456, RunUsec: 200_333_000,
			Exit: proto.Int32(0), Killed: proto.Bool(false), CpuUsec: proto.Int64(5_000_000),
			PeakBytes: proto.Int64(1 << 20), HostLoadStart: proto.Float64(40.5), HostLoadEnd: proto.Float64(61.25),
			Machine: "box-runs", MachineInstance: "i-runs", MachineLoadStart: proto.Float64(10),
			MachineLoadEnd: proto.Float64(20), Output: "/out/runs-new.log",
		}}
		if !proto.Equal(got.Msg, want) {
			t.Errorf("GetRun of run %d = %v, want %v", newID, got.Msg, want)
		}
	})

	t.Run("GetRun_absent_optional_fields_unset", func(t *testing.T) {
		t.Parallel()
		got, err := client.GetRun(t.Context(), connect.NewRequest(&v1.GetRunRequest{Id: midID}))
		if err != nil {
			t.Fatalf("GetRun of run %d: %v", midID, err)
		}
		want := &v1.GetRunResponse{
			Run: &v1.ProcessRun{
				Id: midID, Kind: store.ProcessRunNodeCheck, Repository: runTestRepoA, Command: "npm test",
				CommandKey: "npm test", EndedMs: 1_700_000_200_000,
			},
			Tests: []*v1.ProcessRunTest{
				{Name: "TestLong", Package: "pkg/b", DurationUsec: 1_000_000, Outcome: store.TestPassed},
				{Name: "TestShort", Package: "pkg/a", DurationUsec: 5_000, Outcome: store.TestFailed},
			},
		}
		if !proto.Equal(got.Msg, want) {
			t.Errorf("GetRun of run %d = %v, want %v", midID, got.Msg, want)
		}
	})

	t.Run("GetRun_unknown_id_NotFound", func(t *testing.T) {
		t.Parallel()
		_, err := client.GetRun(t.Context(), connect.NewRequest(&v1.GetRunRequest{Id: 999_999}))
		wantFailureCode(t, "GetRun of an unknown id", err, connect.CodeNotFound)
	})

	t.Run("nil_store_unavailable", func(t *testing.T) {
		t.Parallel()
		none := startRunsServer(t, nil)
		_, err := none.ListRuns(t.Context(), connect.NewRequest(&v1.ListRunsRequest{}))
		wantFailureCode(t, "ListRuns with no store", err, connect.CodeUnavailable)
		_, err = none.GetRun(t.Context(), connect.NewRequest(&v1.GetRunRequest{Id: newID}))
		wantFailureCode(t, "GetRun with no store", err, connect.CodeUnavailable)
	})
}
