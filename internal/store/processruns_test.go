package store

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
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

// carriedStore returns a store whose gate_costs rows, at version 194, are the carried ones the carried-gate-cost tests
// read: one with no run time, one killed, one of an argv nobody else ran in its project, one killed of the newest, and
// one of the same argv in another project, which is newer. It is migrated up to the latest version.
func carriedStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, provider := storeAtVersion(t, 194)
	if _, err := s.db.DB.ExecContext(ctx, `INSERT INTO gate_costs
		(project, kind, argv, cpu_usec, peak_bytes, run_usec, killed, ended) VALUES
		('orrery', 'capture', '["go","test","./..."]', 2000000, 20, 0, 0, 1700000100),
		('orrery', 'capture', '["go","test","./..."]', 9000000, 900, 30000000, 1, 1700000200),
		('orrery', 'node check', '["make","check"]', 3000000, 30, 12000000, 0, 1700000150),
		('orrery', 'step gate', '["make","lint"]', 4000000, 40, 6000000, 0, 1700000120),
		('orrery', 'node check', '["go","build"]', 8000000, 80, 50000000, 1, 1700000300),
		('elsewhere', 'capture', '["go","test","./..."]', 7000000, 70, 8000000, 0, 1700000400)`); err != nil {
		t.Fatalf("insert gate_costs rows at version 194: %v", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up to the latest version: %v", err)
	}
	return s
}

// carriedRun returns the process run a carried gate_costs row reads as: id, kind and argv as stored, its command key,
// its cost, run time and killed flag, and its end in milliseconds, with no start.
func carriedRun(
	id int64, kind string, argv []string, key string, cost GateCost, runUsec int64, killed bool, endedSec int64,
) ProcessRun {
	return ProcessRun{
		ID: id, Kind: kind, Repository: "orrery", Argv: argv, CommandKey: key, Cost: &cost, RunUsec: runUsec,
		Killed: ptrTo(killed), Ended: time.UnixMilli(endedSec * 1000),
	}
}

// TestProcessRunRecordedCarriedGateCosts checks that the gate_costs rows of a store at version 194 are carried into
// process runs by the migration, and that ExpectedGateCost gives the same results over them as it gave over the rows.
func TestProcessRunRecordedCarriedGateCosts(t *testing.T) {
	t.Parallel()
	t.Run("argv match wins across kinds", func(t *testing.T) {
		t.Parallel()
		s := carriedStore(t)
		requireExpectedRunTime(t, s, "orrery", "step gate", []string{"make", "check"},
			GateCost{CPUUsec: 3_000_000, PeakBytes: 30}, 12_000_000)
		requireExpectedRunTime(t, s, "orrery", "capture", []string{"go", "test", "./..."},
			GateCost{CPUUsec: 2_000_000, PeakBytes: 20}, 0)
		// Another project's run of the same argv is its own expectation, and does not reach orrery's.
		requireExpectedRunTime(t, s, "elsewhere", "capture", []string{"go", "test", "./..."},
			GateCost{CPUUsec: 7_000_000, PeakBytes: 70}, 8_000_000)
	})
	t.Run("kind fallback when no argv matches", func(t *testing.T) {
		t.Parallel()
		s := carriedStore(t)
		requireExpectedRunTime(t, s, "orrery", "node check", []string{"go", "vet"},
			GateCost{CPUUsec: 3_000_000, PeakBytes: 30}, 12_000_000)
		requireExpectedRunTime(t, s, "orrery", "step gate", []string{"go", "vet"},
			GateCost{CPUUsec: 4_000_000, PeakBytes: 40}, 6_000_000)
		requireExpectedRunTime(t, s, "orrery", "capture", []string{"go", "vet"},
			GateCost{CPUUsec: 2_000_000, PeakBytes: 20}, 0)
	})
	t.Run("killed runs left out", func(t *testing.T) {
		t.Parallel()
		s := carriedStore(t)
		// The newest run of go build is killed, so the expectation is the latest run of the kind that was not.
		requireExpectedRunTime(t, s, "orrery", "node check", []string{"go", "build"},
			GateCost{CPUUsec: 3_000_000, PeakBytes: 30}, 12_000_000)
		// The newest capture of go test is killed, so the expectation is the older one.
		requireExpectedRunTime(t, s, "orrery", "capture", []string{"go", "test", "./..."},
			GateCost{CPUUsec: 2_000_000, PeakBytes: 20}, 0)
	})
	t.Run("carried rows list as process runs with no start", func(t *testing.T) {
		t.Parallel()
		s := carriedStore(t)
		runs, err := s.ProcessRuns(context.Background(), "orrery")
		if err != nil {
			t.Fatalf("ProcessRuns orrery: %v", err)
		}
		// Newest first by end, and the ids are the rows' ids.
		want := []ProcessRun{
			carriedRun(5, ProcessRunNodeCheck, []string{"go", "build"}, "go build",
				GateCost{CPUUsec: 8_000_000, PeakBytes: 80}, 50_000_000, true, 1700000300),
			carriedRun(2, ProcessRunCapture, []string{"go", "test", "./..."}, "go test ./...",
				GateCost{CPUUsec: 9_000_000, PeakBytes: 900}, 30_000_000, true, 1700000200),
			carriedRun(3, ProcessRunNodeCheck, []string{"make", "check"}, "make check",
				GateCost{CPUUsec: 3_000_000, PeakBytes: 30}, 12_000_000, false, 1700000150),
			carriedRun(4, ProcessRunStepGate, []string{"make", "lint"}, "make lint",
				GateCost{CPUUsec: 4_000_000, PeakBytes: 40}, 6_000_000, false, 1700000120),
			carriedRun(1, ProcessRunCapture, []string{"go", "test", "./..."}, "go test ./...",
				GateCost{CPUUsec: 2_000_000, PeakBytes: 20}, 0, false, 1700000100),
		}
		if !reflect.DeepEqual(runs, want) {
			t.Errorf("ProcessRuns orrery = %+v, want %+v", runs, want)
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
