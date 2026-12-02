package interpret

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// skewController is the name the controller's own host has in the skew tests' hosts, which the Runner's Controller
// names.
const skewController = "controller"

// controllerCommand returns a command step of the skew tests, named name, that runs on the controller.
func controllerCommand(name string) store.EpicReleaseStep {
	step := sourceCommand(name)
	step.Params.On = releasestep.OnControllerValue
	return step
}

// callLog records the Git calls a host receives, from any goroutine.
type callLog struct {
	mu    sync.Mutex
	calls []hostexec.GitCall
}

// record adds call to the log.
func (l *callLog) record(call hostexec.GitCall) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, call)
}

// snapshot returns the calls the log holds.
func (l *callLog) snapshot() []hostexec.GitCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls)
}

// refusingHost is a host behind the controller's protocol: it refuses every Git call, and records each one it receives.
type refusingHost struct {
	hostexec.Host
	calls callLog
}

// Git records the call and refuses it.
func (h *refusingHost) Git(_ context.Context, call hostexec.GitCall) ([]byte, error) {
	h.calls.record(call)
	return nil, errors.New("this host is behind the controller's protocol, so it takes only its update")
}

// recordingHost is a host that runs each Git call on the host it wraps, and records each one it receives.
type recordingHost struct {
	hostexec.Host
	calls callLog
}

// Git records the call, and runs it on the host it wraps.
func (h *recordingHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	h.calls.record(call)
	return h.Host.Git(ctx, call)
}

// recordSkewPassed records steps as the first steps of the release run's attempt, each passed at the run's candidate,
// as the steps ran before the host went behind.
func recordSkewPassed(t *testing.T, w *releaseWorld, run store.NodeRun, steps []store.EpicReleaseStep) {
	t.Helper()
	for i, step := range steps {
		passed := store.ReleaseRun{
			Part: store.ReleasePartStep, Position: int64(i + 1), Attempt: run.Attempt, Step: step.Step,
			Start: run.Revision, Head: run.Revision, End: releaseDone, Passed: true, At: runClock(),
		}
		if err := w.s.RecordRelease(t.Context(), runEpic, passed); err != nil {
			t.Fatalf("RecordRelease step %d: %v", i+1, err)
		}
	}
}

// passUntilCall runs passes as passSettled does, until a pass wakes no epic. It waits for each pass's drives only while
// behind takes no call, so a call to the behind host fails the test at once, rather than holding the test on a drive
// that waits for the host.
func passUntilCall(t *testing.T, w *releaseWorld, behind *enteredHost) {
	t.Helper()
	for range settlePasses {
		w.runner.Pass(t.Context())
		drained := make(chan struct{})
		go func() {
			waitDrives(w.runner)
			close(drained)
		}()
		select {
		case <-drained:
		case <-behind.entered:
			t.Fatal(
				"the epic's host received a call while it was behind, want the hosts step to read on the controller",
			)
		}
		if len(w.runner.takeWoken()) == 0 {
			return
		}
	}
	t.Fatalf("the flows had not rested after %d passes", settlePasses)
}

// TestProtocolSkewUpdatesRelease: a release whose candidate raises the controller's protocol goes on without a hand
// step, and the host that runs behind the protocol takes its update and nothing else. A step that runs on the
// controller reads its candidate there, so the epic's host, which is behind, is not asked for the read, and the release
// goes on once that host reports the controller's protocol.
func TestProtocolSkewUpdatesRelease(t *testing.T) {
	t.Parallel()

	t.Run("hosts_step_reads_candidate_on_controller", func(t *testing.T) {
		t.Parallel()
		steps := []store.EpicReleaseStep{
			sourceCommand("one"), sourceCommand("two"), sourceCommand("three"), sourceCommand("four"),
			controllerCommand("hosts"),
		}
		w := newSourceWorld(t, "", projectFile(steps...))
		w.createEpic(runEpic, store.PhaseClean, withSource(store.ReleaseSourceProject, steps...)...)
		w.pass()
		run := runAt(t, w.s, releaseNodePath)
		recordSkewPassed(t, w, run, steps[:4])

		// The epic's host is behind the controller's protocol, so it refuses every call. The controller answers.
		behind := &refusingHost{Host: hostexec.NewLocal()}
		controller := &recordingHost{Host: hostexec.NewLocal()}
		w.runner.hosts = hostexec.Map{"": behind, skewController: controller}
		w.runner.controller = skewController
		w.pass()

		if calls := behind.calls.snapshot(); len(calls) != 0 {
			t.Errorf("the behind host's calls = %+v, want none: the hosts step reads on the controller", calls)
		}
		read := []string{"ls-tree", "--full-tree", run.Revision, "--", sourceProjectFile}
		if !slices.ContainsFunc(controller.calls.snapshot(), func(call hostexec.GitCall) bool {
			return call.Dir == w.repo && slices.Equal(call.Args, read)
		}) {
			t.Errorf("controller calls = %+v, want the candidate's project file read there as %v",
				controller.calls.snapshot(), read)
		}
		want := sourceCheck(w, 5, steps[4], run.Revision)
		want.OnController = true
		if len(w.fakes.checks.calls) != 2 || !reflect.DeepEqual(w.fakes.checks.calls[1], want) {
			t.Errorf("check starts = %+v, want the hosts step started on the controller as %+v",
				w.fakes.checks.calls, want)
		}
	})

	t.Run("protocol_raise_releases_with_no_hand_step", func(t *testing.T) {
		t.Parallel()
		steps := []store.EpicReleaseStep{
			pushMainStep(),
			tagKindStep(),
			sourceCommand("pin"),
			controllerCommand("update"),
			controllerCommand("hosts"),
		}
		w := newSourceWorld(t, "", projectFile(steps...))
		w.createEpic(runEpic, store.PhaseClean, withSource(store.ReleaseSourceProject, steps...)...)
		ending, ok := w.runner.ending.(*recordingEnding)
		if !ok {
			t.Fatalf("the runner's Ending is %T, want the recording Ending the world sets", w.runner.ending)
		}

		// The epic's host answers until the update raises the controller's protocol. Then its calls wait, as a host
		// behind the protocol does, until the hosts step reports the protocol.
		epicHost := newEnteredHost(hostexec.NewLocal())
		t.Cleanup(epicHost.open)
		w.runner.hosts = hostexec.Map{"": epicHost, skewController: hostexec.NewLocal()}
		w.runner.controller = skewController

		w.pass()
		candidate := runAt(t, w.s, releaseNodePath).Revision
		w.endCheck(w.stepID(1), 0, "origin's main contains "+candidate+"\n", "")
		w.pass()
		w.endCheck(w.stepID(2), 0, "origin's tag v0.1.1 peels to "+candidate+"\n", "")
		w.pass()
		w.endCheck(w.stepID(3), 0, "pinned nix-config to the candidate's tag\n", "")
		w.pass()
		// The update moves the controller to the candidate and its protocol, so the epic's host is behind it from here.
		w.endCheck(w.stepID(4), 0, "the controller runs the candidate\n", "")
		epicHost.shut.Store(true)
		passUntilCall(t, w, epicHost)
		if got := len(w.fakes.checks.calls); got != 5 {
			t.Fatalf("check starts = %d, want the hosts step started with the epic's host behind", got)
		}

		// The epic has a host call under way that waits on its behind host, so the epic makes no progress until the call
		// returns. The hosts step's check is already running on the controller, which the call does not hold up.
		waiting := make(chan error, 1)
		started, err := w.runner.driveHost(
			t.Context(), w.flowOf(runEpic), "await the behind host", func(ctx context.Context) error {
				_, callErr := epicHost.Git(ctx, hostexec.GitCall{Dir: w.repo, Args: []string{"rev-parse", "HEAD"}})
				waiting <- callErr
				return callErr
			})
		if !started || err != nil {
			t.Fatalf("start the epic's host call: started %t, err %v", started, err)
		}
		// A pass does not wait on the drive, which is under way, so it makes the progress the epic's drive allows: none.
		w.endCheck(w.stepID(5), 0, "the hosts run the candidate\n", "")
		w.runner.Pass(t.Context())
		if got := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartStep); len(got) != 4 {
			t.Errorf(
				"step runs = %d while the epic's host call waits, want steps 1 to 4 recorded and not step 5",
				len(got),
			)
		}
		if len(ending.calls) != 0 {
			t.Errorf("EndEpic calls = %+v while the epic's host call waits, want none", ending.calls)
		}

		// The hosts step moved both hosts to the candidate and its protocol, so the behind host reports the controller's
		// protocol. Its waiting call goes on, and the release runs on.
		epicHost.open()
		if callErr := <-waiting; callErr != nil {
			t.Fatalf("the waiting host call = %v, want it to go on once its host reports the protocol", callErr)
		}
		waitDrives(w.runner)
		w.pass()

		runs := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartStep)
		if len(runs) != len(steps) {
			t.Fatalf("step runs = %+v, want all %d steps recorded", runs, len(steps))
		}
		for i, run := range runs {
			if !run.Passed {
				t.Errorf("step run %d = %+v, want it passed", i+1, run)
			}
		}
		checks := w.fakes.checks.calls
		if len(checks) != len(steps) {
			t.Fatalf("check starts = %d, want one per step", len(checks))
		}
		for i, check := range checks {
			onController := i >= 3
			if check.ID != w.stepID(i+1) || check.Revision != candidate || check.OnController != onController {
				t.Errorf("check start %d = %+v, want step %d at %s with OnController %t",
					i+1, check, i+1, candidate, onController)
			}
		}
		if len(w.fakes.steps.calls) != 0 {
			t.Errorf("step starts = %+v, want no step done by hand", w.fakes.steps.calls)
		}
		want := endedEpic{
			epic:  runEpic,
			phase: "released",
			body:  kinds.EndingBody("released", nil, nil),
			at:    runClock(),
		}
		if len(ending.calls) == 0 {
			t.Fatalf("EndEpic calls = none, want %+v", want)
		}
		for _, call := range ending.calls {
			if !reflect.DeepEqual(call, want) {
				t.Errorf("EndEpic call = %+v, want %+v", call, want)
			}
		}
	})
}
