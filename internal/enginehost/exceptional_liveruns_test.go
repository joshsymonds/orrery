package enginehost

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// liveRunsNow is the fixed clock the tests in this file read instead of the real one.
func liveRunsNow() time.Time {
	return time.Unix(1700000000, 0)
}

// liveRunStarted is what the Started hook of a gate under test reports: the grant the gate holds and its holder
// directory.
type liveRunStarted struct {
	grant  string
	holder string
}

// liveRunReport is one call of the report func a LiveRuns under test was made with.
type liveRunReport struct {
	grant   string
	machine string
}

// TestExceptionalRunWakesGateReportsMachine holds a registered gate running. Its run-info file names a machine after
// the gate launches, and the machine is not reported until the gate's watch takes its next 30-second tick. The tick
// reports it once, and the gate's end unregisters the gate.
func TestExceptionalRunWakesGateReportsMachine(t *testing.T) {
	t.Parallel()
	started := make(chan liveRunStarted, 1)
	launched := make(chan struct{})
	waits := make(chan time.Duration, 4)
	tick := make(chan time.Time)
	reports := make(chan liveRunReport, 4)
	live := NewLiveRuns(func(grant, machine string) { reports <- liveRunReport{grant: grant, machine: machine} })
	release := filepath.Join(t.TempDir(), "release")
	marker := filepath.Join(t.TempDir(), "marker")
	stateDir := gateShortStateDir(t)
	type outcome struct {
		result gateResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := runGrantedGate(t.Context(), &fakeGatePools{}, gateGrantRequest(), gateRun{
			Host:     gateTestHost(),
			Argv:     []string{"/bin/sh", "-c", gateHeldScript},
			Dir:      t.TempDir(),
			Limit:    time.Hour,
			Environ:  gateEnv("MARKER="+marker, "RELEASE="+release),
			StateDir: stateDir,
			Started: func(_ context.Context, grant, holder string) error {
				started <- liveRunStarted{grant: grant, holder: holder}
				return nil
			},
			Live: live,
			After: func(d time.Duration) <-chan time.Time {
				waits <- d
				return tick
			},
			launched: func() { close(launched) },
			Ledger:   gateLedger{now: liveRunsNow},
		})
		done <- outcome{result: result, err: err}
	}()

	<-launched
	run := <-started
	if err := os.WriteFile(filepath.Join(run.holder, gateRunInfoName), []byte("machine=box-1\n"), 0o600); err != nil {
		t.Fatalf("write run-info after launch: %v", err)
	}
	if d := <-waits; d != liveRunInterval {
		t.Fatalf("watch waits %s, want %s between reads of the run-info file", d, liveRunInterval)
	}
	select {
	case r := <-reports:
		t.Fatalf("reported %+v before the watch's tick", r)
	default:
	}

	tick <- time.Time{}
	if got := <-reports; got != (liveRunReport{grant: run.grant, machine: "box-1"}) {
		t.Fatalf("reported %+v, want grant %s on machine box-1", got, run.grant)
	}
	select {
	case d := <-waits:
		t.Fatalf("watch armed again after reporting the machine, for %s", d)
	default:
	}

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatalf("release gate: %v", err)
	}
	got := <-done
	if got.err != nil {
		t.Fatalf("runGrantedGate: %v", got.err)
	}
	if got.result.Exit != 0 {
		t.Fatalf("Exit = %d, want 0", got.result.Exit)
	}
	select {
	case r := <-reports:
		t.Fatalf("reported %+v a second time", r)
	default:
	}
	live.mu.Lock()
	registered := len(live.runs)
	live.mu.Unlock()
	if registered != 0 {
		t.Fatalf("%d gates still registered after the gate ended, want none", registered)
	}
}

// requestNamesStore is the NodeCheckStore of the request test. It holds the step row, the epic and the node runs a
// check reads its task and repository from, and nothing else, so a request reads no other row.
type requestNamesStore struct {
	NodeCheckStore
	step store.StepRow
	epic store.EpicRow
	runs []store.NodeRun
}

// Step returns the step row the store holds.
func (s requestNamesStore) Step(context.Context, string) (store.StepRow, error) {
	return s.step, nil
}

// Epic returns the epic row the store holds.
func (s requestNamesStore) Epic(context.Context, string) (store.EpicRow, error) {
	return s.epic, nil
}

// NodeRuns returns the node runs the store holds.
func (s requestNamesStore) NodeRuns(context.Context, string) ([]store.NodeRun, error) {
	return s.runs, nil
}

// RecordProcessRun enters no process run: the gates of the request test end on their own, and their runs are not read.
func (requestNamesStore) RecordProcessRun(context.Context, store.ProcessRun) (int64, error) {
	return 0, nil
}

// RecordProcessRunTests records no tests of a process run, which RecordProcessRun never enters.
func (requestNamesStore) RecordProcessRunTests(context.Context, int64, []store.ProcessRunTest) error {
	return nil
}

// GrantGranted reports no grant's start, which a gate that is not re-adopted never reads.
func (requestNamesStore) GrantGranted(context.Context, string) (time.Time, error) {
	return time.Time{}, nil
}

// wantExceptionalRequest checks that the request named by got names task, repository, workspace and limit.
func wantExceptionalRequest(
	t *testing.T, name string, got grants.Request, task, repository, workspace string, limit time.Duration,
) {
	t.Helper()
	if got.Task != task || got.Repository != repository || got.Workspace != workspace || got.Limit != limit {
		t.Fatalf(
			"%s request names task %q, repository %q, workspace %q and limit %s, want %q, %q, %q and %s",
			name, got.Task, got.Repository, got.Workspace, got.Limit, task, repository, workspace, limit,
		)
	}
}

// TestExceptionalRunWakesRequestNamesTaskRepositoryLimit runs a step gate of a task's step, two node checks (one
// through its step and one through its node run) and two captures, one for a task and one for a Requirement. Each
// request the gate or the capture queues names its task, its repository, the workspace it runs in and its limit, and
// the Requirement's names no task. A step gate re-adopted after a restart rebuilds its grant with the same task, epic,
// ref and repository.
func TestExceptionalRunWakesRequestNamesTaskRepositoryLimit(t *testing.T) {
	t.Parallel()
	limit := time.Minute
	pools := &fakeGatePools{}
	repo := t.TempDir()
	stateDir := gateShortStateDir(t)

	// The pools file declares the default gate pool, which the requests of the gates below are granted from.
	home := t.TempDir()
	stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), stepGatePoolsText(gates.DefaultPool))
	environ := []string{"XDG_CONFIG_HOME=" + home}
	steps := &Steps{environ: environ}
	gate, err := steps.dataCommandGate(t.Context(), "local", hostexec.NewLocal(), StepStart{
		ID: "step-1", Epic: "epic-1", Task: "T2", Workspace: repo,
		CommandGate: &gates.Gate{Name: "check", Argv: []string{"/bin/sh", "-c", "true"}, Limit: limit},
	})
	if err != nil {
		t.Fatalf("dataCommandGate: %v", err)
	}
	if _, err := runGrantedGate(t.Context(), pools, gate.grant, gateRun{
		Host: gateTestHost(), Argv: gate.argv, Dir: repo, Limit: gate.limit, StateDir: stateDir,
	}); err != nil {
		t.Fatalf("step gate: %v", err)
	}
	wantExceptionalRequest(t, "step gate", pools.requested()[0], "T2", repo, repo, limit)

	worktree := t.TempDir()
	stepChecks := NewNodeChecks(NodeChecksConfig{
		Store:        requestNamesStore{step: store.StepRow{ID: "step-2", Task: "T4", Workspace: repo}},
		Pools:        pools,
		Environ:      environ,
		GateStateDir: stateDir,
		Now:          liveRunsNow,
	})
	stepCheck := store.NodeCheck{
		ID: "check-step", Epic: "epic-1", Step: "step-2", Argv: []string{"/bin/sh", "-c", "true"},
		Limit: int64(limit / time.Second),
	}
	runNodeCheckRequest(t, stepChecks, pools, worktree, stepCheck)
	wantExceptionalRequest(t, "node check through its step", pools.requested()[1], "T4", repo, worktree, limit)

	runChecks := NewNodeChecks(NodeChecksConfig{
		Store: requestNamesStore{
			epic: store.EpicRow{ID: "epic-1", Repository: repo}, runs: []store.NodeRun{{Path: "p1", Task: 3}},
		},
		Pools:        pools,
		Environ:      environ,
		GateStateDir: stateDir,
		Now:          liveRunsNow,
	})
	runCheck := store.NodeCheck{
		ID: "check-run", Epic: "epic-1", Path: "p1", Argv: []string{"/bin/sh", "-c", "true"},
		Limit: int64(limit / time.Second),
	}
	runNodeCheckRequest(t, runChecks, pools, worktree, runCheck)
	wantExceptionalRequest(t, "node check through its node run", pools.requested()[2], "T3", repo, worktree, limit)

	wantCaptureRequests(t, limit)

	t.Run("re-adopted step gate", func(t *testing.T) {
		t.Parallel()
		row := store.StepRow{
			ID: "step-3", Epic: "epic-1", Task: "T5", Host: "local", Workspace: repo,
			Gate: []string{"/bin/sh", "-c", "true"}, GateName: "check", GateLimit: limit,
		}
		steps := &Steps{environ: environ}
		state, err := steps.readoptHostState(row, hostexec.NewLocal())(t.Context())
		if err != nil {
			t.Fatalf("readoptHostState: %v", err)
		}
		got := state.grant
		if got.Task != "T5" || got.Epic != "epic-1" || got.Ref != "step-3" || got.Repository != repo {
			t.Fatalf(
				"re-adopted step gate names task %q, epic %q, ref %q and repository %q, want %q, %q, %q and %q",
				got.Task, got.Epic, got.Ref, got.Repository, "T5", "epic-1", "step-3", repo,
			)
		}
	})
}

// runNodeCheckRequest queues check's request in worktree, naming the repository its drive names (see checkRepository),
// and runs its gate under that request, so the request reaches the pools with the workspace and limit its gate runs
// under.
func runNodeCheckRequest(
	t *testing.T, checks *NodeChecks, pools *fakeGatePools, worktree string, check store.NodeCheck,
) {
	t.Helper()
	repo, err := checks.checkRepository(t.Context(), check)
	if err != nil {
		t.Fatalf("repository of node check %s: %v", check.ID, err)
	}
	req, err := checks.checkRequest(t.Context(), hostexec.NewLocal(), "local", repo, worktree, check)
	if err != nil {
		t.Fatalf("request of node check %s: %v", check.ID, err)
	}
	gate := checks.gate(worktree, check, nil)
	gate.Host = hostexec.NewLocal()
	if _, err := runGrantedGate(t.Context(), pools, req, gate); err != nil {
		t.Fatalf("node check %s: %v", check.ID, err)
	}
}

// wantCaptureRequests runs two captures of one commit: one for the Requirement R1's brief and one for the task T3's
// brief. Each is delivered once it ends. The Requirement's request names no task, and the task's names T3, and both
// name the epic's repository, the capture's worktree and its limit.
func wantCaptureRequests(t *testing.T, limit time.Duration) {
	t.Helper()
	repo, head := captureTestRepo(t)
	st := captureTestStore{Store: epicTestStore(t)}
	captureTestSeed(t, st, repo, head, int64(limit/time.Second))
	created := time.Unix(1700000001, 0)
	if err := st.AddEvidenceRun(t.Context(), store.EvidenceRun{
		ID:       "brief-task",
		Epic:     captureTestEpic,
		Item:     "T3",
		Revision: head,
		Phase:    evidence.PhaseRed,
		Source:   evidence.SourceCaptured,
		State:    store.RunWaiting,
		Spec: evidence.Item{
			Capture: []string{"/bin/sh", "-c", "true"},
			Limit:   int64(limit / time.Second),
		},
		Created: created,
	}); err != nil {
		t.Fatalf("AddEvidenceRun brief-task: %v", err)
	}
	rig := captureTestNewRig(t, st, "")
	delivered := make(chan struct{}, 2)
	clock := &turnsClock{at: liveRunsNow()}
	c := NewCaptures(CapturesConfig{
		Store: st,
		Steps: rig.steps,
		Deliver: func(context.Context, DeliverRequest) error {
			delivered <- struct{}{}
			return nil
		},
		Pools:        rig.pools,
		Environ:      rig.environ,
		StateDir:     rig.stateDir,
		GateStateDir: rig.gateRoot,
		Now:          clock.now,
		NewTimer:     turnsTimer,
	})
	t.Cleanup(c.Close)
	argv := []string{"/bin/sh", "-c", "true"}
	requirement, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
		Commit: head, Argv: argv, Briefs: []string{"brief-1"},
	})
	if err != nil {
		t.Fatalf("Capture for the Requirement: %v", err)
	}
	<-delivered
	task, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
		Commit: head, Argv: argv, Briefs: []string{"brief-task"},
	})
	if err != nil {
		t.Fatalf("Capture for the task: %v", err)
	}
	<-delivered

	worktree := captureWorktreePath(filepath.Join(rig.stateDir, "evidence-worktrees"), repo, head)
	requests := rig.pools.requested()
	if len(requests) != 2 {
		t.Fatalf("captures queued %d requests, want 2", len(requests))
	}
	wantExceptionalRequest(t, "Requirement's capture", requests[0], "", repo, worktree, limit)
	wantExceptionalRequest(t, "task's capture", requests[1], "T3", repo, worktree, limit)
	if requests[0].Ref != requirement.ID || requests[1].Ref != task.ID {
		t.Fatalf(
			"captures name units %s and %s, want %s and %s",
			requests[0].Ref,
			requests[1].Ref,
			requirement.ID,
			task.ID,
		)
	}
}
