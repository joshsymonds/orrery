package fleetagent_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// preBuild is the build a host runs before the install that the update tests queue, which installs testBuild.
const preBuild = "1111111111111111111111111111111111111111"

// installArgv returns the install argv that the update tests queue, which installs testBuild.
func installArgv() []string {
	return []string{"install-orrery", testBuild}
}

// unitName is the transient unit that the install of updateID runs in.
const unitName = "orrery-update-" + updateID

// unitFailedState is the state the fake systemd reports for a unit whose run failed.
const unitFailedState = "failed"

// unitRun is one call of the fake RunUnit: the unit and argv it was asked to run, and whether the done file of the Work
// already marked the install as started when the call came.
type unitRun struct {
	unit    string
	argv    []string
	started bool
}

// fakeSystemd stands in for systemd's transient units. RunUnit records each call on runs, and fails with runErr when it
// is set. UnitState records the unit it is asked about on asked, and answers state. The fields are set before a run
// starts.
type fakeSystemd struct {
	stateDir string
	runs     chan unitRun
	asked    chan string
	runErr   error
	state    string
}

// newFakeSystemd returns a fakeSystemd whose done files are in stateDir.
func newFakeSystemd(stateDir string) *fakeSystemd {
	return &fakeSystemd{stateDir: stateDir, runs: make(chan unitRun, 8), asked: make(chan string, 8)}
}

// RunUnit records the call, with whether the Work's done file is an empty started marker, and returns runErr.
func (s *fakeSystemd) RunUnit(_ context.Context, unit string, argv []string) error {
	data, err := os.ReadFile(doneFileOf(s.stateDir))
	s.runs <- unitRun{unit: unit, argv: argv, started: err == nil && len(data) == 0}
	return s.runErr
}

// UnitState records the unit it is asked about, and answers the state the test set.
func (s *fakeSystemd) UnitState(_ context.Context, unit string) (string, error) {
	s.asked <- unit
	return s.state, nil
}

// doneFileOf returns the done file of updateID under stateDir.
func doneFileOf(stateDir string) string {
	return filepath.Join(stateDir, "fleet", "done", updateID)
}

// agentRun is one run of the host's agent, which holds one Take stream against a controller that delivers works on it.
type agentRun struct {
	server *takeServer
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

// startAgent runs Take under cfg, with the host's name, a fake controller that delivers works on one held stream, and a
// fake clock. The run ends when the test ends, unless the test stops it first.
func startAgent(t *testing.T, cfg fleetagent.Config, works ...*fleetv1.Work) *agentRun {
	t.Helper()
	server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
	server.streams <- takeStream{works: works, hold: true}
	cfg.Host = testHost
	cfg.Fleet = newTakeClient(t, server)
	cfg.Clock = newFakeClock()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	run := &agentRun{server: server, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(run.done)
		run.err = fleetagent.Take(ctx, cfg)
	}()
	return run
}

// stop ends the run, waits for Take to return, and returns the Results the host reported that were not received yet.
// Take sends each Result before it returns, so none is missed.
func (r *agentRun) stop(t *testing.T) []*fleetv1.Result {
	t.Helper()
	r.cancel()
	<-r.done
	if r.err != nil {
		t.Fatalf("Take: %v", r.err)
	}
	var got []*fleetv1.Result
	for {
		select {
		case req := <-r.server.reports:
			got = append(got, req.GetResult())
		default:
			return got
		}
	}
}

// recv receives the next value of ch, and fails the test when the run ends first.
func recv[T any](t *testing.T, run *agentRun, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-run.done:
		t.Fatalf("Take ended before the agent got there: %v", run.err)
	}
	var zero T
	return zero
}

// nextResult waits for the next Result the host reports, and fails the test when the run ends first.
func nextResult(t *testing.T, run *agentRun) *fleetv1.Result {
	t.Helper()
	return recv(t, run, run.server.reports).GetResult()
}

// doneFileIsStarted reports whether the done file of updateID under stateDir is the empty marker of a started install.
func doneFileIsStarted(t *testing.T, stateDir string) bool {
	t.Helper()
	data, err := os.ReadFile(doneFileOf(stateDir))
	if err != nil {
		t.Fatalf("read the done file of work %s: %v", updateID, err)
	}
	return len(data) == 0
}

// TestUpdateOrreryRunsInTransientUnit checks that an UpdateOrrery whose target is not the build the host runs is
// started as the transient unit orrery-update-<id>, which runs the item's argv. The done file marks the install as
// started before the unit runs, and the host answers no Result yet.
func TestUpdateOrreryRunsInTransientUnit(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	run := startAgent(t, fleetagent.Config{
		Build: preBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState,
	}, updateWork())
	call := recv(t, run, sys.runs)
	if got := run.stop(t); len(got) != 0 {
		t.Errorf("host reported %v while the install runs, want no Result", got)
	}
	if call.unit != unitName {
		t.Errorf("RunUnit ran unit %q, want %q", call.unit, unitName)
	}
	if !slices.Equal(call.argv, installArgv()) {
		t.Errorf("RunUnit ran argv %v, want %v", call.argv, installArgv())
	}
	if !call.started {
		t.Errorf("the done file did not mark the install as started before RunUnit ran")
	}
	if !doneFileIsStarted(t, stateDir) {
		t.Errorf("the done file holds a Result while the install runs, want the started marker")
	}
}

// TestUpdateOrreryOnTargetBuildRunsNoInstall checks that an UpdateOrrery whose target is the build the host runs is
// answered with an ok Result, and that no install runs for it.
func TestUpdateOrreryOnTargetBuildRunsNoInstall(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	run := startAgent(t, fleetagent.Config{
		Build: testBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState,
	}, updateWork())
	got := nextResult(t, run)
	run.stop(t)
	want := &fleetv1.Result{Id: updateID, Ok: true, Build: testBuild}
	if !proto.Equal(got, want) {
		t.Errorf("answer = %v, want %v", got, want)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called %d times for a host on the target build, want none", n)
	}
}

// TestUpdateOrreryResultWhenReportShowsTarget checks that an agent restarted on the target build, after its install, is
// delivered the UpdateOrrery again and answers it with an ok Result without running the install again. The Result is
// stored, so an agent that answers the Work later, on any build, answers the same Result.
func TestUpdateOrreryResultWhenReportShowsTarget(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	cfg := fleetagent.Config{StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState}

	before := cfg
	before.Build = preBuild
	first := startAgent(t, before, updateWork())
	recv(t, first, sys.runs)
	first.stop(t)

	// The install's switch restarts the agent on the target build, which the controller delivers the Work to again.
	after := cfg
	after.Build = testBuild
	second := startAgent(t, after, updateWork())
	got := nextResult(t, second)
	second.stop(t)
	want := &fleetv1.Result{Id: updateID, Ok: true, Build: testBuild}
	if !proto.Equal(got, want) {
		t.Errorf("answer after the switch = %v, want %v", got, want)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("the install ran again on the target build %d times, want none", n)
	}

	stored := startAgent(t, before, updateWork())
	again := nextResult(t, stored)
	stored.stop(t)
	if !proto.Equal(again, want) {
		t.Errorf("answer on the old build = %v, want the stored %v", again, want)
	}
}

// TestUpdateOrreryFailedUnitAnswersFailure checks that an agent delivered an UpdateOrrery whose install has started, on
// a build other than the target, answers a failed Result that names the unit's state when the unit failed, and runs the
// install no more.
func TestUpdateOrreryFailedUnitAnswersFailure(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	cfg := fleetagent.Config{Build: preBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState}

	first := startAgent(t, cfg, updateWork())
	recv(t, first, sys.runs)
	first.stop(t)

	sys.state = unitFailedState
	second := startAgent(t, cfg, updateWork())
	got := nextResult(t, second)
	second.stop(t)
	if got.GetOk() {
		t.Errorf("answer = %v, want a failed Result", got)
	}
	if !strings.Contains(got.GetDetail(), unitName) || !strings.Contains(got.GetDetail(), unitFailedState) {
		t.Errorf("detail = %q, want it to name unit %s and its state %s", got.GetDetail(), unitName, unitFailedState)
	}
	if got.GetBuild() != preBuild {
		t.Errorf("build = %q, want the build the host runs, %q", got.GetBuild(), preBuild)
	}
	if asked := <-sys.asked; asked != unitName {
		t.Errorf("UnitState was asked about %q, want %q", asked, unitName)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called again %d times, want none", n)
	}
}

// TestUpdateOrreryWaitsOnRunningUnit checks that an agent delivered an UpdateOrrery whose install has started, while
// the unit is still running, answers nothing and runs nothing: the Work waits for a later delivery.
func TestUpdateOrreryWaitsOnRunningUnit(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	cfg := fleetagent.Config{Build: preBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState}

	first := startAgent(t, cfg, updateWork())
	recv(t, first, sys.runs)
	first.stop(t)

	sys.state = "active"
	second := startAgent(t, cfg, updateWork())
	if asked := recv(t, second, sys.asked); asked != unitName {
		t.Errorf("UnitState was asked about %q, want %q", asked, unitName)
	}
	if got := second.stop(t); len(got) != 0 {
		t.Errorf("host reported %v while its unit runs, want no Result", got)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called again %d times, want none", n)
	}
}

// TestUpdateOrreryFailedStartAnswersFailure checks that an install whose unit does not start answers a failed Result
// that names the unit and the failure, and that the install is not run again when the Work is delivered again.
func TestUpdateOrreryFailedStartAnswersFailure(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	sys.runErr = errors.New("no user manager")
	cfg := fleetagent.Config{Build: preBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState}

	first := startAgent(t, cfg, updateWork())
	recv(t, first, sys.runs)
	got := nextResult(t, first)
	first.stop(t)
	if got.GetOk() || !strings.Contains(got.GetDetail(), unitName) ||
		!strings.Contains(got.GetDetail(), "no user manager") {
		t.Errorf("answer = %v, want a failed Result that names unit %s and the failure", got, unitName)
	}

	second := startAgent(t, cfg, updateWork())
	again := nextResult(t, second)
	second.stop(t)
	if !proto.Equal(again, got) {
		t.Errorf("answer after the restart = %v, want the stored %v", again, got)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called again %d times, want none", n)
	}
}
