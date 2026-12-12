package enginehost

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// identityClock is the fake clock the tests give their gates and stores. It reads one fixed instant, so a test reads no
// real clock, and a gate that launches and ends under it runs for no time at all.
func identityClock() time.Time {
	return time.Unix(1700000000, 0)
}

// identityHosts is a Hosts that resolves every name to host.
type identityHosts struct {
	host hostexec.Host
}

// Host returns the Host the fake resolves every name to.
func (h identityHosts) Host(string) (hostexec.Host, error) {
	return h.host, nil
}

// identityExitHost is a Host whose launches exit 0 in place of the program a gate names. It runs a release step's check,
// whose program is orrery's own, which the test binary cannot run.
type identityExitHost struct {
	hostexec.Host
}

// Launch launches the gate on the Host it wraps, with a shell that exits 0 in place of the gate's program.
func (h identityExitHost) Launch(ctx context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	cfg.Path = "/bin/sh"
	cfg.Args = []string{"-c", "exit 0"}
	return h.Host.Launch(ctx, cfg)
}

// identityStepConfig returns a configure func that makes the fixture's step a writing step of epic-1 and task-1 on
// engine-a, whose gate gate-1 runs argv under a grant of the step gate kind that holds its needs from pools. The step
// reads its host's load from loads and its clock from identityClock.
func identityStepConfig(
	dir, start string, argv []string, pools *fakeGatePools, loads *processRunLoads,
) func(*stepRunConfig) {
	configure := stepDoneWriting(dir, start, argv, time.Minute, pools)
	return func(cfg *stepRunConfig) {
		configure(cfg)
		cfg.epic, cfg.task, cfg.gateName, cfg.hostName = "epic-1", "task-1", "gate-1", "engine-a"
		cfg.grant.Kind, cfg.grant.Host, cfg.grant.Command = grants.KindStepGate, "engine-a", argv
		cfg.hostLoad, cfg.now = loads.read, identityClock
	}
}

// requireRecordedRun fails unless st holds exactly one process run, and it is want in every field. The store's id and
// command key are left out, and so is the workspace, since each test names its own directory where it matters. The
// start and end are compared as instants. The cost is left out too, since a run on this machine measures what its scope
// used, which the test does not predict.
func requireRecordedRun(t *testing.T, st *store.Store, want store.ProcessRun) {
	t.Helper()
	runs, err := st.ProcessRuns(t.Context(), "")
	if err != nil {
		t.Fatalf("list process runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("process runs recorded = %d, want 1", len(runs))
	}
	got := runs[0]
	if !got.Started.Equal(want.Started) || !got.Ended.Equal(want.Ended) {
		t.Errorf("run from %v to %v, want from %v to %v", got.Started, got.Ended, want.Started, want.Ended)
	}
	got.ID, got.CommandKey, got.Workspace, got.Cost = 0, "", "", nil
	got.Started, got.Ended, want.Started, want.Ended = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("process run = %+v\nwant %+v", got, want)
	}
}

// TestProcessRunRecordedKinds checks the identity each kind of process run is entered with: what it belongs to, the
// revision it ran at, where its output is kept, the host it ran on, and the engine host's load at its start and end, read
// from a fake HostLoad. Each run is entered in a real store, which the test reads back.
func TestProcessRunRecordedKinds(t *testing.T) {
	t.Parallel()
	t.Run("a step gate round names its step, task, gate, round, revision and output", func(t *testing.T) {
		t.Parallel()
		dir, start := stepDoneRepo(t)
		commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
		gate := stepDoneScript(t, "echo green")
		loads := &processRunLoads{loads: []float64{25, 75}}
		f := newStepDoneFixture(t, identityStepConfig(dir, start, []string{gate}, &fakeGatePools{}, loads))
		_, done := f.start(t)

		f.run.Return(stepDoneReturn(commit))
		waitRunEnd(t, done)

		if row := f.row(t); row.End != stepLoopEndDone {
			t.Fatalf("end = %q, want done for a green gate", row.End)
		}
		requireRecordedRun(t, f.store, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunStepGate, Repository: "orrery", Epic: "epic-1", Task: "task-1", Step: stepLoopID,
			Gate: "gate-1", Round: 1, Host: "engine-a", Argv: []string{gate}, Revision: commit,
			Output:  "step " + stepLoopID + " check " + stepLoopGateName + " round 1",
			Started: identityClock(), Ended: identityClock(), Exit: processRunInt(0), Killed: processRunBool(false),
			Machine: "engine-a", HostLoadStart: processRunFloat(25), HostLoadEnd: processRunFloat(75),
		})
	})

	t.Run("a re-adopted step gate names the same", func(t *testing.T) {
		t.Parallel()
		dir, start := stepDoneRepo(t)
		commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
		stateDir := gateShortStateDir(t)
		counter := filepath.Join(t.TempDir(), "counter")
		release := filepath.Join(t.TempDir(), "release")
		pools := &fakeGatePools{}
		run := resumeGateRun(t, stateDir, stepLoopID+"-gate", counter, release)
		gateDetachedRun(t, pools, run, counter)
		plan, err := planGate(run)
		if err != nil {
			t.Fatalf("planGate: %v", err)
		}
		// A re-adopted gate's start was read before the restart, so only its end is read here.
		loads := &processRunLoads{loads: []float64{75}}
		f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
			identityStepConfig(dir, start, run.Argv, pools, loads)(cfg)
			cfg.stateDir = stateDir
		})
		row := f.commit(t, store.StepGate{ID: stepLoopID, Grant: "grant-1", Holder: plan.dir, Round: 1})
		f.resumeFrom(stepRestore{
			Row: row, Turn: store.StepTurnEnd{Seq: 3, Output: resumeDoneOutput(commit)}, Found: true,
		})
		_, done := f.start(t)
		gateWaitRequests(t, pools, 2, done)
		if err = os.WriteFile(release, nil, 0o600); err != nil {
			t.Fatalf("release the gate: %v", err)
		}
		waitRunEnd(t, done)

		if row = f.row(t); row.End != stepLoopEndDone {
			t.Fatalf("end = %q reason %q, want done", row.End, row.Reason)
		}
		// The grant was never stored, so its start cannot be read, and the run's start is unmeasured.
		requireRecordedRun(t, f.store, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunStepGate, Repository: "orrery", Epic: "epic-1", Task: "task-1", Step: stepLoopID,
			Gate: "gate-1", Round: 1, Host: "engine-a", Argv: run.Argv, Revision: commit,
			Output: "step " + stepLoopID + " check " + stepLoopGateName + " round 1",
			Ended:  identityClock(), Exit: processRunInt(0), Killed: processRunBool(false),
			Machine: "engine-a", HostLoadEnd: processRunFloat(75),
		})
	})

	t.Run("a node check names its epic, revision, output and the step that asked for it", func(t *testing.T) {
		t.Parallel()
		systemdRun, _, _ := fakeSandbox(t, fakeSandboxScript)
		home := t.TempDir()
		loads := &processRunLoads{loads: []float64{25, 75}}
		f := nodeCheckSetupWith(t, func(cfg *NodeChecksConfig) {
			cfg.Sandbox = systemdRun
			cfg.Environ = append(cfg.Environ, "HOME="+home)
			cfg.HostLoad, cfg.Now = loads.read, identityClock
		})
		addNodeCheckStep(t, f.st, f.repo)
		check := store.NodeCheck{
			ID: nodeCheckID, Epic: nodeCheckEpic, Step: nodeCheckStepID, Path: testRunPath(nodeCheckStepID, 1),
			Revision: f.head, Argv: []string{"sh", "-c", "exit 0"}, Limit: 60,
		}
		if _, err := f.checks.Run(t.Context(), check); err != nil {
			t.Fatalf("Run: %v", err)
		}
		nodeCheckEnded(t, f.ended)

		got, err := f.st.ProcessRuns(t.Context(), "")
		if err != nil || len(got) != 1 {
			t.Fatalf("process runs = %d, %v; want one", len(got), err)
		}
		// The argv is the sandboxed command the gate ran, which the sandbox tests check, so the test names it as the
		// run recorded it.
		requireRecordedRun(t, f.st, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunNodeCheck, Repository: f.repo, Epic: nodeCheckEpic, Step: nodeCheckStepID,
			Argv: got[0].Argv, Revision: f.head, Output: "node check " + nodeCheckID,
			Started: identityClock(), Ended: identityClock(), Exit: processRunInt(0), Killed: processRunBool(false),
			Machine: "", HostLoadStart: processRunFloat(25), HostLoadEnd: processRunFloat(75),
		})
	})

	t.Run("a release-step check is kind release step", func(t *testing.T) {
		t.Parallel()
		loads := &processRunLoads{loads: []float64{25, 75}}
		f := nodeCheckSetupWith(t, func(cfg *NodeChecksConfig) {
			cfg.Hosts = identityHosts{host: identityExitHost{Host: hostexec.NewLocal()}}
			cfg.HostLoad, cfg.Now = loads.read, identityClock
		})
		argv := []string{hostexec.Orrery, releasestep.Command}
		if _, err := f.checks.Run(t.Context(), nodeCheckOf(f.head, 60, argv...)); err != nil {
			t.Fatalf("Run: %v", err)
		}
		nodeCheckEnded(t, f.ended)

		requireRecordedRun(t, f.st, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunReleaseStep, Repository: f.repo, Epic: nodeCheckEpic, Argv: argv,
			Revision: f.head, Output: "node check " + nodeCheckID,
			Started: identityClock(), Ended: identityClock(), Exit: processRunInt(0), Killed: processRunBool(false),
			HostLoadStart: processRunFloat(25), HostLoadEnd: processRunFloat(75),
		})
	})

	t.Run("a capture names its revision and output", func(t *testing.T) {
		t.Parallel()
		repo, head := evidenceCaptureRepo(t)
		loads := &processRunLoads{loads: []float64{25, 75}}
		st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
		c := evidenceCaptureFor(t, &fakeGatePools{})
		c.ledger, c.load, c.now = st, loads.read, identityClock
		c = c.onHost("engine-a", hostexec.NewLocal()).forEpic("capture-epic")
		item := evidenceCaptureItem()
		got, err := c.run(t.Context(), repo, head, "keep", item, nil)
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		if got.NotCaptured != "" || got.Exit != 3 {
			t.Fatalf("capture = %+v, want exit 3 and captured", got)
		}
		requireRecordedRun(t, st, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunCapture, Repository: repo, Epic: "capture-epic", Host: "engine-a",
			Argv: item.Capture, Revision: head, Output: "evidence capture keep",
			Started: identityClock(), Ended: identityClock(), Exit: processRunInt(3), Killed: processRunBool(false),
			Machine: "engine-a", HostLoadStart: processRunFloat(25), HostLoadEnd: processRunFloat(75),
		})
	})
}
