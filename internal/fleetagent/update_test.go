package fleetagent_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

// unitActiveState is the state the fake systemd reports for a unit that is running.
const unitActiveState = "active"

// unitRun is one call of the fake RunUnit: the unit and argv it was asked to run, and whether the done file of the Work
// already marked the install as started when the call came.
type unitRun struct {
	unit    string
	argv    []string
	started bool
}

// fakeSystemd stands in for systemd's transient units. RunUnit records each call on runs, and fails with runErr when it
// is set. UnitState records the unit it is asked about on asked, and answers the state that units gives the unit, or
// state when units does not name it. The fields are set before a run starts.
type fakeSystemd struct {
	stateDir string
	runs     chan unitRun
	asked    chan string
	runErr   error
	state    string
	units    map[string]string
}

// newFakeSystemd returns a fakeSystemd whose done files are in stateDir.
func newFakeSystemd(stateDir string) *fakeSystemd {
	return &fakeSystemd{stateDir: stateDir, runs: make(chan unitRun, 8), asked: make(chan string, 8)}
}

// RunUnit records the call, with whether the done file of the Work that the unit names is an empty started marker, and
// returns runErr.
func (s *fakeSystemd) RunUnit(_ context.Context, unit string, argv []string) error {
	data, err := os.ReadFile(doneFileFor(s.stateDir, strings.TrimPrefix(unit, "orrery-update-")))
	s.runs <- unitRun{unit: unit, argv: argv, started: err == nil && len(data) == 0}
	return s.runErr
}

// UnitState answers the state of unit. The state is read before the unit is recorded on asked, so a test that is told
// of the call may then set the state.
func (s *fakeSystemd) UnitState(_ context.Context, unit string) (string, error) {
	state, ok := s.units[unit]
	if !ok {
		state = s.state
	}
	s.asked <- unit
	return state, nil
}

// doneFileOf returns the done file of updateID under stateDir.
func doneFileOf(stateDir string) string {
	return doneFileFor(stateDir, updateID)
}

// doneFileFor returns the done file of the Work that id names under stateDir.
func doneFileFor(stateDir, id string) string {
	return filepath.Join(stateDir, "fleet", "done", id)
}

// unitFor returns the transient unit that the install of the Work that id names runs in.
func unitFor(id string) string {
	return "orrery-update-" + id
}

// updateWorkID is the UpdateOrrery Work with id, which installs testBuild.
func updateWorkID(id string) *fleetv1.Work {
	return &fleetv1.Work{Id: id, Kind: &fleetv1.Work_UpdateOrrery{UpdateOrrery: &fleetv1.UpdateOrrery{
		TargetBuild: testBuild,
		Argv:        installArgv(),
	}}}
}

// nextStart waits for the next RunUnit call, and checks that it runs the install of the Work that id names.
func nextStart(t *testing.T, run *agentRun, sys *fakeSystemd, id string) {
	t.Helper()
	call := recv(t, run, sys.runs)
	if call.unit != unitFor(id) {
		t.Errorf("RunUnit ran unit %q, want %q", call.unit, unitFor(id))
	}
	if !slices.Equal(call.argv, installArgv()) {
		t.Errorf("RunUnit ran argv %v, want %v", call.argv, installArgv())
	}
}

// agentRun is one run of the host's agent, which holds one Take stream against a controller that delivers works on it.
type agentRun struct {
	server *takeServer
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

// startAgent runs Take under cfg, with the host's name, a fake controller that delivers works on one held stream, and a
// fake clock unless cfg sets one. The run ends when the test ends, unless the test stops it first.
func startAgent(t *testing.T, cfg fleetagent.Config, works ...*fleetv1.Work) *agentRun {
	t.Helper()
	return startRefusingAgent(t, cfg, nil, works...)
}

// refuseReport is the refuse function of a controller that refuses every Report, so the host keeps the Result it sent.
func refuseReport(*fleetv1.ReportRequest) error {
	return errRefused
}

// startRefusingAgent is startAgent with a controller that refuses each Report that refuse returns an error for. A nil
// refuse refuses none.
func startRefusingAgent(
	t *testing.T, cfg fleetagent.Config, refuse func(*fleetv1.ReportRequest) error, works ...*fleetv1.Work,
) *agentRun {
	t.Helper()
	server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
	server.streams <- takeStream{works: works, hold: true}
	// A refused report never reaches the takeServer, so it is sent on the server's reports here, where the test reads it.
	seeRefused := func(req *fleetv1.ReportRequest) error {
		if refuse == nil {
			return nil
		}
		if err := refuse(req); err != nil {
			server.reports <- req
			return err
		}
		return nil
	}
	cfg.Host = testHost
	cfg.Fleet = newTakeClient(t, &refusingFleet{takeServer: server, refuse: seeRefused})
	if cfg.Clock == nil {
		cfg.Clock = newFakeClock()
	}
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
	sys.state = unitActiveState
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
// delivered the UpdateOrrery again and answers it with an ok Result without running the install again. The controller
// refuses that Result, so the host keeps it, and an agent that starts later, on any build, sends the same Result without
// running anything.
func TestUpdateOrreryResultWhenReportShowsTarget(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	sys.state = unitActiveState
	cfg := fleetagent.Config{StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState}

	before := cfg
	before.Build = preBuild
	first := startAgent(t, before, updateWork())
	recv(t, first, sys.runs)
	first.stop(t)

	// The install's switch restarts the agent on the target build, which the controller delivers the Work to again.
	after := cfg
	after.Build = testBuild
	second := startRefusingAgent(t, after, refuseReport, updateWork())
	got := nextResult(t, second)
	second.stop(t)
	want := &fleetv1.Result{Id: updateID, Ok: true, Build: testBuild}
	if !proto.Equal(got, want) {
		t.Errorf("answer after the switch = %v, want %v", got, want)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("the install ran again on the target build %d times, want none", n)
	}

	stored := startAgent(t, before)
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
	sys.state = unitActiveState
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
// the unit is still running, answers nothing and runs nothing: the Work stays open until its unit ends.
func TestUpdateOrreryWaitsOnRunningUnit(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	sys.state = unitActiveState
	cfg := fleetagent.Config{Build: preBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState}

	first := startAgent(t, cfg, updateWork())
	recv(t, first, sys.runs)
	first.stop(t)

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

	first := startRefusingAgent(t, cfg, refuseReport, updateWork())
	recv(t, first, sys.runs)
	got := nextResult(t, first)
	first.stop(t)
	if got.GetOk() || !strings.Contains(got.GetDetail(), unitName) ||
		!strings.Contains(got.GetDetail(), "no user manager") {
		t.Errorf("answer = %v, want a failed Result that names unit %s and the failure", got, unitName)
	}

	second := startAgent(t, cfg)
	again := nextResult(t, second)
	second.stop(t)
	if !proto.Equal(again, got) {
		t.Errorf("answer after the restart = %v, want the stored %v", again, got)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called again %d times, want none", n)
	}
}

// storedResult returns the Result that the done file of updateID under stateDir holds.
func storedResult(t *testing.T, stateDir string) *fleetv1.Result {
	t.Helper()
	data, err := os.ReadFile(doneFileOf(stateDir))
	if err != nil {
		t.Fatalf("read the done file of work %s: %v", updateID, err)
	}
	stored := &fleetv1.Result{}
	if err = proto.Unmarshal(data, stored); err != nil {
		t.Fatalf("decode the done file of work %s: %v", updateID, err)
	}
	return stored
}

// checkEnded checks that got is the failed Result of an install whose unit has ended, on the build preBuild that the
// update tests' host runs: it names the unit, says the install ended, and names the host's build and the target.
func checkEnded(t *testing.T, got *fleetv1.Result) {
	t.Helper()
	if got.GetOk() || got.GetId() != updateID || got.GetBuild() != preBuild {
		t.Errorf("answer = %v, want a failed Result of work %s on build %s", got, updateID, preBuild)
	}
	for _, want := range []string{unitName, "ended", preBuild, testBuild} {
		if !strings.Contains(got.GetDetail(), want) {
			t.Errorf("detail = %q, want it to contain %q", got.GetDetail(), want)
		}
	}
}

// TestUpdateEndedSettlesOnOpenStream checks that an install started on an open Take stream is answered once its unit has
// ended, with no new delivery. The agent checks the unit when the fake clock fires its watch, so the unit that reads
// inactive then is answered at once. The Result is not ok, since the host runs preBuild and not the target. The Result
// arrives on the open stream, so nothing is delivered again. The controller refuses it, so the done file keeps the Result,
// and a later Take sends that Result without running the install again.
func TestUpdateEndedSettlesOnOpenStream(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	sys.state = unitActiveState
	clock := newFakeClock()
	cfg := fleetagent.Config{
		Build: preBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState, Clock: clock,
	}
	run := startRefusingAgent(t, cfg, refuseReport, updateWork())
	recv(t, run, sys.runs)
	watch := recv(t, run, clock.waits)
	if watch.d != 10*time.Second {
		t.Errorf("the agent checks its unit after %v, want 10s", watch.d)
	}

	sys.state = "inactive"
	watch.ch <- time.Time{}
	got := nextResult(t, run)
	select {
	case <-run.done:
		t.Fatalf("Take ended before the Result arrived, want the Result on the open stream: %v", run.err)
	default:
	}
	checkEnded(t, got)
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called again %d times, want none", n)
	}
	if stored := storedResult(t, stateDir); !proto.Equal(stored, got) {
		t.Errorf("done file = %v, want the Result %v", stored, got)
	}
	if extra := run.stop(t); len(extra) != 0 {
		t.Errorf("host reported %v after the Result, want none", extra)
	}

	// The next Take sends the stored Result before it delivers anything, and the install is not run again.
	second := startAgent(t, cfg)
	again := nextResult(t, second)
	second.stop(t)
	if !proto.Equal(again, got) {
		t.Errorf("answer on the next delivery = %v, want the stored %v", again, got)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called again %d times on the next delivery, want none", n)
	}
}

// TestUpdateEndedSettlesCollectedUnit checks that an install whose unit systemd has collected is answered when the agent
// is delivered the Work again. A collected unit reads inactive, as an ended unit does, so the Result is the one an ended
// unit gets, and no install runs again.
func TestUpdateEndedSettlesCollectedUnit(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	sys.state = unitActiveState
	cfg := fleetagent.Config{Build: preBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState}

	first := startAgent(t, cfg, updateWork())
	recv(t, first, sys.runs)
	first.stop(t)

	// systemd has collected the unit, which systemctl show reports as inactive.
	sys.state = "inactive"
	second := startAgent(t, cfg, updateWork())
	got := nextResult(t, second)
	second.stop(t)
	checkEnded(t, got)
	if asked := <-sys.asked; asked != unitName {
		t.Errorf("UnitState was asked about %q, want %q", asked, unitName)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called again %d times, want none", n)
	}
}

// TestUpdateEndedSettlesOkOnTarget checks that an install whose unit has ended is answered ok when the agent runs the
// target build. The agent runs the target, so it answers the ok Result of the target without consulting the unit, and no
// install runs.
func TestUpdateEndedSettlesOkOnTarget(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	sys.state = unitActiveState
	cfg := fleetagent.Config{StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState}

	before := cfg
	before.Build = preBuild
	first := startAgent(t, before, updateWork())
	recv(t, first, sys.runs)
	first.stop(t)

	// The install has ended, and its switch has restarted the agent on the target build.
	sys.state = "inactive"
	after := cfg
	after.Build = testBuild
	second := startAgent(t, after, updateWork())
	got := nextResult(t, second)
	second.stop(t)
	if !proto.Equal(got, targetResult()) {
		t.Errorf("answer = %v, want the ok Result of work %s on build %s", got, updateID, testBuild)
	}
	if n := len(sys.asked); n != 0 {
		t.Errorf("UnitState was asked %d times for a host on the target build, want none", n)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called again %d times, want none", n)
	}
}

// TestUpdateEndedSettlesFailedUnitAsToday checks that an install whose unit fails while the Take stream is open is
// answered with the failed Result that a failed unit gets on delivery: not ok, with the detail that names the unit and
// its state. The Result of a failed unit does not change, and no install runs again.
func TestUpdateEndedSettlesFailedUnitAsToday(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	sys.state = unitActiveState
	clock := newFakeClock()
	cfg := fleetagent.Config{
		Build: preBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState, Clock: clock,
	}
	run := startAgent(t, cfg, updateWork())
	recv(t, run, sys.runs)
	watch := recv(t, run, clock.waits)

	sys.state = unitFailedState
	watch.ch <- time.Time{}
	got := nextResult(t, run)
	run.stop(t)
	want := &fleetv1.Result{
		Id: updateID, Build: preBuild, Detail: fmt.Sprintf("unit %s is %s", unitName, unitFailedState),
	}
	if !proto.Equal(got, want) {
		t.Errorf("answer = %v, want %v", got, want)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called again %d times, want none", n)
	}
}

// TestUpdateOneAtATimeThreeItems checks that three installs delivered together run one at a time, in id order. The
// first starts at once, and the others wait while its unit is active. Each time the running unit is set inactive and the
// watch fires, its Work is answered and the next waiting install starts, so RunUnit is called once for each item, and no
// install starts while another's unit is active.
func TestUpdateOneAtATimeThreeItems(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	// Each unit reads active. A unit is started only when its turn comes, and the test ends a unit by setting it inactive
	// before the watch fires.
	sys.units = map[string]string{
		unitFor("7"): unitActiveState, unitFor("8"): unitActiveState, unitFor("9"): unitActiveState,
	}
	clock := newFakeClock()
	cfg := fleetagent.Config{
		Build: preBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState, Clock: clock,
	}
	ids := []string{"7", "8", "9"}
	run := startAgent(t, cfg, updateWorkID(ids[0]), updateWorkID(ids[1]), updateWorkID(ids[2]))
	nextStart(t, run, sys, ids[0])
	// Each of the next two Works is read against the unit of 7 when it is delivered, so two reads mean both are delivered.
	recv(t, run, sys.asked)
	recv(t, run, sys.asked)
	for i, id := range ids {
		if n := len(sys.runs); n != 0 {
			t.Errorf("RunUnit was called %d more times while unit %s runs, want none", n, unitFor(id))
		}
		sys.units[unitFor(id)] = "inactive"
		watch := recv(t, run, clock.waits)
		watch.ch <- time.Time{}
		if got := nextResult(t, run); got.GetId() != id || got.GetOk() {
			t.Errorf("answer %d = %v, want a failed Result of work %s", i, got, id)
		}
		if i+1 < len(ids) {
			nextStart(t, run, sys, ids[i+1])
		}
	}
	if extra := run.stop(t); len(extra) != 0 {
		t.Errorf("host reported %v after the last install, want none", extra)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called %d more times than the three installs, want none", n)
	}
}

// TestUpdateOneAtATimeAcrossRestart checks that an install an earlier agent started holds back the install of a new
// agent while its unit is active. The new agent is delivered only a different item, so the earlier item is not
// delivered and is never answered. RunUnit is not called until the earlier unit is set inactive and the watch fires,
// and then it is called once, for the new item.
func TestUpdateOneAtATimeAcrossRestart(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	sys := newFakeSystemd(stateDir)
	sys.state = unitActiveState
	cfg := fleetagent.Config{Build: preBuild, StateDir: stateDir, RunUnit: sys.RunUnit, UnitState: sys.UnitState}

	first := startAgent(t, cfg, updateWork())
	recv(t, first, sys.runs)
	first.stop(t)

	clock := newFakeClock()
	cfg.Clock = clock
	second := startAgent(t, cfg, updateWorkID("8"))
	if asked := recv(t, second, sys.asked); asked != unitName {
		t.Errorf("UnitState was asked about %q, want %q", asked, unitName)
	}
	// The watch is set once the agent has decided about the new install, so RunUnit has been called by then if it was.
	watch := recv(t, second, clock.waits)
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called %d times while unit %s is active, want none", n, unitName)
	}
	sys.state = "inactive"
	watch.ch <- time.Time{}
	nextStart(t, second, sys, "8")
	if got := second.stop(t); len(got) != 0 {
		t.Errorf("host reported %v, want no Result while the new install runs", got)
	}
	if n := len(sys.runs); n != 0 {
		t.Errorf("RunUnit was called %d more times after the new install, want none", n)
	}
	if !doneFileIsStarted(t, stateDir) {
		t.Errorf("the earlier install's done file no longer marks it as started, want it kept")
	}
}
