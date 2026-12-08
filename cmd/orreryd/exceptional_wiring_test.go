package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// exceptionalWorkspace is the workspace the normal run time tests run their commands in.
const exceptionalWorkspace = "/work/orrery"

// recordExceptionalRun records a passing run of kind that ran argv in exceptionalWorkspace on machine for the given
// number of minutes, and fails the test when it cannot.
func recordExceptionalRun(t *testing.T, st *store.Store, kind string, argv []string, machine string, minutes int) {
	t.Helper()
	exit, killed := 0, false
	if _, err := st.RecordProcessRun(t.Context(), store.ProcessRun{
		Kind: kind, Repository: "orrery", Argv: argv, Workspace: exceptionalWorkspace, Machine: machine,
		Ended:   time.UnixMilli(1700000000000),
		RunUsec: int64(minutes) * time.Minute.Microseconds(),
		Exit:    &exit, Killed: &killed,
	}); err != nil {
		t.Fatalf("record %s run of %v on %s: %v", kind, argv, machine, err)
	}
}

// checkNormalRunTime checks that normal reads the median wantMedian over wantRuns runs for query.
func checkNormalRunTime(
	t *testing.T, normal func(context.Context, grants.NormalQuery) (time.Duration, int, error),
	query grants.NormalQuery, wantMedian time.Duration, wantRuns int,
) {
	t.Helper()
	median, runs, err := normal(t.Context(), query)
	if err != nil {
		t.Fatalf("normal of %v kind %q on %s: %v", query.Argv, query.Kind, query.Machine, err)
	}
	if median != wantMedian || runs != wantRuns {
		t.Errorf("normal of %v kind %q on %s = %v over %d runs, want %v over %d",
			query.Argv, query.Kind, query.Machine, median, runs, wantMedian, wantRuns)
	}
}

// TestExceptionalRunWakesOrrerydNormalFromStore checks that the normal run time the grants broker reads for a run is the
// store's median for the same command on the same machine, of the kind the run's gate records it as. A step gate's
// query reads the step gates' runs of its command on its machine, and a release step's query reads the release steps'
// runs of the same argv, which its gate records as a release step.
func TestExceptionalRunWakesOrrerydNormalFromStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	normal := normalRunTime(st)

	gateArgv := []string{"go", "test", "./..."}
	for _, minutes := range []int{1, 3, 5} {
		recordExceptionalRun(t, st, store.ProcessRunStepGate, gateArgv, "vermissian", minutes)
	}
	// Runs of the same command on another machine, which the query must not read.
	recordExceptionalRun(t, st, store.ProcessRunStepGate, gateArgv, "other-box", 10)
	recordExceptionalRun(t, st, store.ProcessRunStepGate, gateArgv, "other-box", 10)

	stepGate := grants.NormalQuery{
		Project: "orrery", Kind: grants.KindStepGate, Argv: gateArgv, Workspace: exceptionalWorkspace,
		Machine: "vermissian",
	}
	checkNormalRunTime(t, normal, stepGate, 3*time.Minute, 3)

	releaseArgv := []string{hostexec.Orrery, releasestep.Command, "check"}
	recordExceptionalRun(t, st, store.ProcessRunReleaseStep, releaseArgv, "vermissian", 2)
	recordExceptionalRun(t, st, store.ProcessRunReleaseStep, releaseArgv, "vermissian", 8)
	// The release step's argv is recorded as a release step, so a query of its step gate kind reads those runs and not
	// the step gates' runs of the argv, of which there are none.
	releaseGate := grants.NormalQuery{
		Project: "orrery", Kind: grants.KindStepGate, Argv: releaseArgv, Workspace: exceptionalWorkspace,
		Machine: "vermissian",
	}
	checkNormalRunTime(t, normal, releaseGate, 5*time.Minute, 2)
}

// errExceptionalRuling is what exceptionalTasksSpy returns for every ruling, so a test sees the error the ruling
// returns reach its caller.
var errExceptionalRuling = errors.New("ruling failed")

// exceptionalTasksSpy is the build runner a test sets the relay to: it records each run it is asked to rule on.
type exceptionalTasksSpy struct {
	runs []enginehost.ExceptionalRun
}

// Exceptional records run and returns errExceptionalRuling.
func (s *exceptionalTasksSpy) Exceptional(_ context.Context, run enginehost.ExceptionalRun) error {
	s.runs = append(s.runs, run)
	return errExceptionalRuling
}

// TestExceptionalRunWakesOrrerydHandsTaskRunToBuild checks that the relay the warden hands a task's exceptional run to
// holds a call made before the build runner is set, so that the call ends only with its context, then delivers the run
// to the runner once it is set and returns the ruling's error.
func TestExceptionalRunWakesOrrerydHandsTaskRunToBuild(t *testing.T) {
	var relay exceptionalTasksRelay
	run := enginehost.ExceptionalRun{
		Host: "box",
		Run:  grants.BoardRun{Grant: "grant-1", Task: "T2", Mark: grants.MarkFailure},
	}

	// The runner is not set yet, so the call is held until its context ends, and ends with that context's error.
	ctx, cancel := context.WithCancel(t.Context())
	held := make(chan error, 1)
	go func() { held <- relay.Exceptional(ctx, run) }()
	cancel()
	if err := <-held; !errors.Is(err, context.Canceled) {
		t.Fatalf("Exceptional before the runner is set = %v, want the context's error %v", err, context.Canceled)
	}

	runner := &exceptionalTasksSpy{}
	relay.set(runner)
	if err := relay.Exceptional(t.Context(), run); !errors.Is(err, errExceptionalRuling) {
		t.Fatalf("Exceptional once the runner is set = %v, want the ruling's error %v", err, errExceptionalRuling)
	}
	if len(runner.runs) != 1 || runner.runs[0].Run.Task != "T2" || runner.runs[0].Host != "box" {
		t.Errorf("runner was given %+v, want the task run once", runner.runs)
	}
}
