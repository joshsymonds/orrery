package store

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// ptrTo returns a pointer to v, for the nullable fields of a ProcessRun.
func ptrTo[T any](v T) *T {
	return &v
}

// fullProcessRun returns a run of kind with every field its kind has, in the orrery repository, with a CommandKey the
// store must replace. An implementer's command runs its Command and no argv, and measures no cost and no kill.
func fullProcessRun(kind string) ProcessRun {
	run := ProcessRun{
		Kind: kind, Repository: "orrery", Epic: "epic-a", Task: "task-1", Step: "step-2", Gate: "gate-x", Round: 3,
		Host: "host-1", Argv: []string{"go", "test", "./..."}, CommandKey: "the caller's key",
		Workspace: "/work/orrery", Revision: "9f2c1d", Started: time.UnixMilli(1700000000123),
		Ended: time.UnixMilli(1700000005456), RunUsec: 5_432_000, Exit: ptrTo(1), Killed: ptrTo(false),
		Cost: &GateCost{CPUUsec: 2_000_000, PeakBytes: 4096}, HostLoadStart: ptrTo(10.5), HostLoadEnd: ptrTo(20.25),
		Machine: "vermissian", MachineInstance: "i-0abc", MachineLoadStart: ptrTo(30.0), MachineLoadEnd: ptrTo(40.75),
		Output: "runs/output.log",
	}
	if kind == ProcessRunImplementerCommand {
		run.Argv, run.Command, run.Cost, run.Killed = nil, "make check", nil, nil
	}
	return run
}

// TestProcessRunRecordedStore checks that the store keeps each process run as it was recorded, reads an absent value back
// as nil or zero, lists the runs of a repository newest first, and reads a run's tests longest first.
func TestProcessRunRecordedStore(t *testing.T) {
	t.Parallel()
	t.Run("round-trip a run of each kind with every field it has", func(t *testing.T) {
		t.Parallel()
		for _, kind := range []string{
			ProcessRunStepGate, ProcessRunNodeCheck, ProcessRunCapture, ProcessRunReleaseStep,
			ProcessRunImplementerCommand,
		} {
			t.Run(kind, func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				s := openSyncStore(t)
				run := fullProcessRun(kind)
				id, err := s.RecordProcessRun(ctx, run)
				if err != nil {
					t.Fatalf("RecordProcessRun %s: %v", kind, err)
				}
				wantKey := "go test ./..."
				if kind == ProcessRunImplementerCommand {
					wantKey = "make check"
				}
				want := run
				want.ID, want.CommandKey = id, wantKey
				got, tests, err := s.ProcessRun(ctx, id)
				if err != nil {
					t.Fatalf("ProcessRun %d: %v", id, err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("ProcessRun %d = %+v, want %+v", id, got, want)
				}
				if len(tests) != 0 {
					t.Errorf("ProcessRun %d tests = %+v, want none", id, tests)
				}
			})
		}
	})
	t.Run("absent values read back as nil or zero", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		id, err := s.RecordProcessRun(ctx, ProcessRun{
			Kind: ProcessRunCapture, Repository: "orrery", Argv: []string{"go", "vet"},
			Ended: time.UnixMilli(1700000000000),
		})
		if err != nil {
			t.Fatalf("RecordProcessRun: %v", err)
		}
		got, _, err := s.ProcessRun(ctx, id)
		if err != nil {
			t.Fatalf("ProcessRun %d: %v", id, err)
		}
		want := ProcessRun{
			ID: id, Kind: ProcessRunCapture, Repository: "orrery", Argv: []string{"go", "vet"}, CommandKey: "go vet",
			Ended: time.UnixMilli(1700000000000),
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ProcessRun %d = %+v, want %+v: an absent value is read as nil or zero", id, got, want)
		}
	})
	t.Run("list one repository's runs newest first, and every repository's for empty", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		record := func(run ProcessRun) int64 {
			t.Helper()
			id, err := s.RecordProcessRun(ctx, run)
			if err != nil {
				t.Fatalf("RecordProcessRun %+v: %v", run, err)
			}
			return id
		}
		// Ended orders a run, or Started when it has no end. Equal ends are ordered by id, newest first.
		first := record(ProcessRun{Kind: ProcessRunCapture, Repository: "orrery", Argv: []string{"a"},
			Started: time.UnixMilli(90_000), Ended: time.UnixMilli(100_000)})
		second := record(ProcessRun{Kind: ProcessRunCapture, Repository: "orrery", Argv: []string{"b"},
			Started: time.UnixMilli(280_000), Ended: time.UnixMilli(300_000)})
		unended := record(ProcessRun{Kind: ProcessRunNodeCheck, Repository: "orrery", Argv: []string{"c"},
			Started: time.UnixMilli(250_000)})
		elsewhere := record(ProcessRun{Kind: ProcessRunStepGate, Repository: "elsewhere", Argv: []string{"d"},
			Ended: time.UnixMilli(400_000)})
		sameEnd := record(ProcessRun{Kind: ProcessRunCapture, Repository: "orrery", Argv: []string{"e"},
			Ended: time.UnixMilli(300_000)})

		ids := func(runs []ProcessRun) []int64 {
			out := make([]int64, 0, len(runs))
			for _, run := range runs {
				out = append(out, run.ID)
			}
			return out
		}
		orrery, err := s.ProcessRuns(ctx, "orrery")
		if err != nil {
			t.Fatalf("ProcessRuns orrery: %v", err)
		}
		if want := []int64{sameEnd, second, unended, first}; !reflect.DeepEqual(ids(orrery), want) {
			t.Errorf("ProcessRuns orrery = %v, want %v", ids(orrery), want)
		}
		every, err := s.ProcessRuns(ctx, "")
		if err != nil {
			t.Fatalf("ProcessRuns every repository: %v", err)
		}
		if want := []int64{elsewhere, sameEnd, second, unended, first}; !reflect.DeepEqual(ids(every), want) {
			t.Errorf("ProcessRuns every repository = %v, want %v", ids(every), want)
		}
		none, err := s.ProcessRuns(ctx, "nowhere")
		if err != nil {
			t.Fatalf("ProcessRuns nowhere: %v", err)
		}
		if len(none) != 0 {
			t.Errorf("ProcessRuns nowhere = %+v, want none", none)
		}
	})
	t.Run("a run's tests read longest first, then by name", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		id, err := s.RecordProcessRun(ctx, fullProcessRun(ProcessRunCapture))
		if err != nil {
			t.Fatalf("RecordProcessRun: %v", err)
		}
		recorded := []ProcessRunTest{
			{Name: "TestB", Package: "pkg/b", Duration: 9 * time.Millisecond, Outcome: TestFailed},
			{Name: "TestD", Package: "pkg/d", Duration: time.Millisecond, Outcome: TestPassed},
			{Name: "TestA", Package: "pkg/a", Duration: 9 * time.Millisecond, Outcome: TestPassed},
			{Name: "TestC", Package: "pkg/c", Duration: 20 * time.Millisecond, Outcome: TestSkipped},
		}
		if err = s.RecordProcessRunTests(ctx, id, recorded); err != nil {
			t.Fatalf("RecordProcessRunTests: %v", err)
		}
		_, got, err := s.ProcessRun(ctx, id)
		if err != nil {
			t.Fatalf("ProcessRun %d: %v", id, err)
		}
		want := []ProcessRunTest{recorded[3], recorded[2], recorded[0], recorded[1]}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ProcessRun %d tests = %+v, want %+v", id, got, want)
		}
	})
	t.Run("a missing run is ErrProcessRunNotFound", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		if _, _, err := s.ProcessRun(ctx, 999); !errors.Is(err, ErrProcessRunNotFound) {
			t.Errorf("ProcessRun of a missing run: %v, want ErrProcessRunNotFound", err)
		}
		err := s.RecordProcessRunTests(ctx, 999, []ProcessRunTest{{Name: "TestX", Outcome: TestPassed}})
		if !errors.Is(err, ErrProcessRunNotFound) {
			t.Errorf("RecordProcessRunTests of a missing run: %v, want ErrProcessRunNotFound", err)
		}
	})
}

// TestProcessRunRecordedCommandKey checks that a run's command key is its command with its whitespace collapsed, its
// workspace replaced and its commit id replaced, and that different commands keep different keys.
func TestProcessRunRecordedCommandKey(t *testing.T) {
	t.Parallel()
	t.Run("whitespace collapses and trims", func(t *testing.T) {
		t.Parallel()
		if got := CommandKey([]string{"  go ", "test\t", "  ./...\n"}, ""); got != "go test ./..." {
			t.Errorf("CommandKey = %q, want %q", got, "go test ./...")
		}
		if got := CommandKey([]string{"go", "test", "./..."}, ""); got != "go test ./..." {
			t.Errorf("CommandKey of the spaced command = %q, want %q", got, "go test ./...")
		}
	})
	t.Run("workspace becomes <workspace>", func(t *testing.T) {
		t.Parallel()
		got := CommandKey([]string{"go", "test", "/home/me/repo/..."}, "/home/me/repo")
		if got != "go test <workspace>/..." {
			t.Errorf("CommandKey = %q, want %q", got, "go test <workspace>/...")
		}
		if got := CommandKey([]string{"cp", "/w/a", "/w/b"}, "/w"); got != "cp <workspace>/a <workspace>/b" {
			t.Errorf("CommandKey with each occurrence = %q, want %q", got, "cp <workspace>/a <workspace>/b")
		}
		if got := CommandKey([]string{"go", "test"}, ""); got != "go test" {
			t.Errorf("CommandKey with no workspace = %q, want %q", got, "go test")
		}
	})
	t.Run("commit id becomes <commit>", func(t *testing.T) {
		t.Parallel()
		commit := strings.Repeat("ab", 20)
		if got := CommandKey([]string{"git", "show", commit}, ""); got != "git show <commit>" {
			t.Errorf("CommandKey = %q, want %q", got, "git show <commit>")
		}
		// A run of hex digits longer or shorter than a commit id, or joined to a word, is not one.
		for _, token := range []string{"x" + commit, commit + "a", commit[:39]} {
			if got := CommandKey([]string{"git", "show", token}, ""); got != "git show "+token {
				t.Errorf("CommandKey of %q = %q, want it unchanged", token, got)
			}
		}
	})
	t.Run("different commands keep different keys", func(t *testing.T) {
		t.Parallel()
		test := CommandKey([]string{"go", "test", "./..."}, "/w")
		if same := CommandKey([]string{"go ", " test", "./..."}, "/w"); same != test {
			t.Errorf("CommandKey of the same command = %q, want %q", same, test)
		}
		if vet := CommandKey([]string{"go", "vet", "./..."}, "/w"); vet == test {
			t.Errorf("CommandKey of go vet = %q, the same as go test's", vet)
		}
	})
	t.Run("the store keys each run by its command", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		argvID, err := s.RecordProcessRun(ctx, ProcessRun{
			Kind: ProcessRunImplementerCommand, Repository: "orrery", Argv: []string{"go", "test", "/w/x/pkg"},
			Workspace: "/w/x", CommandKey: "caller's key",
		})
		if err != nil {
			t.Fatalf("RecordProcessRun argv: %v", err)
		}
		commandID, err := s.RecordProcessRun(ctx, ProcessRun{
			Kind: ProcessRunImplementerCommand, Repository: "orrery", Command: "make check", Workspace: "/w/x",
		})
		if err != nil {
			t.Fatalf("RecordProcessRun command: %v", err)
		}
		argvRun, _, err := s.ProcessRun(ctx, argvID)
		if err != nil {
			t.Fatalf("ProcessRun argv: %v", err)
		}
		if want := "go test <workspace>/pkg"; argvRun.CommandKey != want {
			t.Errorf("argv run's CommandKey = %q, want %q: the caller's key is ignored", argvRun.CommandKey, want)
		}
		commandRun, _, err := s.ProcessRun(ctx, commandID)
		if err != nil {
			t.Fatalf("ProcessRun command: %v", err)
		}
		if want := "make check"; commandRun.CommandKey != want {
			t.Errorf("command run's CommandKey = %q, want %q", commandRun.CommandKey, want)
		}
	})
}

func TestProcessExecutionLink(t *testing.T) {
	s, ctx := openSyncStore(t), t.Context()
	h := activeJournal("gate")
	for n, r := range h.Records {
		r.RequestId = h.Request.RequestId
		r.Recorded = &timestamppb.Timestamp{Seconds: int64(n) + 101}
	}
	if err := s.SaveFleetRequest(ctx, h.Request); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendFleetRecords(ctx, fleet.Append{RequestID: h.Request.RequestId, Records: h.Records}); err != nil {
		t.Fatal(err)
	}
	run := fullProcessRun(ProcessRunStepGate)
	run.Repository, run.Grant = "paper", "wrong"
	run.Execution = &fleetv1.FleetReadings{
		AttemptId: "running",
		Machine:   h.Request.Origin,
		CpuUsec:   proto.Int64(0),
		Progress:  &fleetv1.FleetProgress{HeldUsec: proto.Int64(23)},
	}
	if _, err := s.RecordProcessRun(ctx, run); err == nil {
		t.Fatal("cross-grant attempt accepted")
	}
	run.Grant = "g1"
	if _, err := s.RecordProcessRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	rows, err := s.InstanceRuns(ctx, run.MachineInstance, run.Started.Add(-time.Second), run.Ended.Add(time.Second))
	if err != nil || len(rows) != 1 || !proto.Equal(rows[0].Execution, run.Execution) {
		t.Fatalf("execution or rollback: %+v %v", rows, err)
	}
	got, err := s.ReadFleetHistory(ctx, h.Request.RequestId)
	if err != nil || len(got.Records) != 6 || !proto.Equal(got.Records[4].GetReadings(), run.Execution) ||
		got.Records[5].GetPulse().GetReadingsId() != got.Records[4].RecordId ||
		!proto.Equal(got.Records[5].GetPulse().GetProgress(), run.Execution.Progress) {
		t.Fatalf("links: %v %v", got, err)
	}
}
