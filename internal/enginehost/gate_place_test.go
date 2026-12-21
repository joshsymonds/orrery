package enginehost

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// The placed tests run their gates on placeHostName, the requesting host, and their epic is placeEpic. placeGateName is the
// name the gate is defined under.
const (
	placeHostName = "local"
	placeEpic     = "place-epic"
	placeGateName = "check"
)

// placeGateArgv is the command a placed gate runs. It prints a line, so a test sees what ran. Each call returns its own slice.
func placeGateArgv() []string {
	return []string{"/bin/sh", "-c", "echo gate ran"}
}

// placeRunnerScript is the script each placed runner runs ahead of the argv it is given. It names the runner its first
// argument gives, prints the machine variable of each of the two runners, then runs the argv that follows it.
const placeRunnerScript = `name="$1"
shift
echo "runner $name alpha=${ALPHA_MACHINE-unset} beta=${BETA_MACHINE-unset}"
exec "$@"
`

// placeAlpha and placeBeta are the two runners of the placed tests' project. Each runs runner.sh with its name ahead of the argv
// it is given, reaches its own class of machines, and reads its machine's address from its own variable.
const placeAlpha = `[[release.runners]]
name = "alpha"
argv = ["/bin/sh", "runner.sh", "alpha"]
note = "Runs the argv behind it on an alpha machine."
machines = ["alpha-class"]
machine_env = "ALPHA_MACHINE"
`

const placeBeta = `[[release.runners]]
name = "beta"
argv = ["/bin/sh", "runner.sh", "beta"]
note = "Runs the argv behind it on a beta machine."
machines = ["beta-class"]
machine_env = "BETA_MACHINE"
`

// placeProject returns a project file whose release table holds runners.
func placeProject(runners ...string) string {
	return "[release]\n\n" + strings.Join(runners, "\n")
}

// placeBase returns a repository whose base commit holds the project of both placed runners and their script, and returns the
// repository and that base.
func placeBase(t *testing.T) (string, string) {
	t.Helper()
	repo := stepGitTestRepo(t)
	base := stepGitTestCommit(t, repo, map[string]string{
		".orrery/project.toml": placeProject(placeAlpha, placeBeta), "runner.sh": placeRunnerScript,
	})
	return repo, base
}

// placeReleaseArgv is the argv that carries out a release step, which no route may carry.
func placeReleaseArgv() []string {
	return []string{hostexec.Orrery, releasestep.Command}
}

// createPlaceEpic stores placeEpic at base of repo, with the gate placeGateName.
func createPlaceEpic(t *testing.T, st *store.Store, repo, base string) {
	t.Helper()
	at := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID:         placeEpic,
		Repository: repo,
		Base:       base,
		Title:      "Placed epic.",
		Intent:     "Synthetic intent.",
		Care:       "serious",
		Phase:      "accepted",
		Created:    at,
		Changed:    at,
		Gates:      []store.EpicGate{epicGateOf(&v1.EpicGate{Name: placeGateName, Argv: placeGateArgv(), Limit: 60})},
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
}

// placePools is a PoolCommands that grants every request at once, on the place placed, and records each request. The grant
// holds one member for each need, as fakeGatePools' grants do.
type placePools struct {
	placed grants.Candidate

	mu       sync.Mutex
	requests []grants.Request
}

// Acquire records req, grants it on the place placed, and holds the grant until its call's context ends.
func (p *placePools) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	p.mu.Unlock()
	grant := grants.Grant{ID: "grant-placed", Members: fakeGateMembers(req.Needs), Placed: p.placed}
	if err := send(grants.Event{Grant: &grant}); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

// Status implements PoolCommands for the fake. The placed tests do not read it.
func (p *placePools) Status() grants.Status {
	return grants.Status{}
}

// Hold implements PoolCommands for the fake. The placed tests place no holds.
func (p *placePools) Hold(context.Context, string, string) error {
	return nil
}

// Free implements PoolCommands for the fake. The placed tests free no holds.
func (p *placePools) Free(context.Context, string, string) error {
	return nil
}

// requested returns the requests Acquire was called with, in order.
func (p *placePools) requested() []grants.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.requests)
}

// placeLedger is a GateCostLedger that keeps the process runs it records.
type placeLedger struct {
	mu   sync.Mutex
	runs []store.ProcessRun
}

// RecordProcessRun keeps run and returns its position as its id.
func (l *placeLedger) RecordProcessRun(_ context.Context, run store.ProcessRun) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.runs = append(l.runs, run)
	return int64(len(l.runs)), nil
}

// RecordProcessRunTests records no tests, since the placed gates declare none.
func (l *placeLedger) RecordProcessRunTests(context.Context, int64, []store.ProcessRunTest) error {
	return nil
}

// GrantGranted reports the zero time, since the placed gates are never readopted.
func (l *placeLedger) GrantGranted(context.Context, string) (time.Time, error) {
	return time.Time{}, nil
}

// recorded returns the process runs the ledger kept, in order.
func (l *placeLedger) recorded() []store.ProcessRun {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.runs)
}

// placeCase is one place a gate can be placed on: the place its grant holds, what its gate prints, and what its process run
// is recorded with, the runner, the machine and the instance of the place.
type placeCase struct {
	name     string
	placed   grants.Candidate
	stdout   string
	runner   string
	machine  string
	instance string
}

// placeCases returns the places the tests send a gate to: a fixed host and an instance of the first runner's class, a fixed
// host of the second runner's class, and the requesting host, which runs the gate with no runner.
func placeCases() []placeCase {
	return []placeCase{
		{
			name: "fixed host of the first runner",
			placed: grants.Candidate{
				Machine: "fixed-box",
				Runner:  "alpha",
				Address: "fixed-box.example",
				Class:   "alpha-class",
			},
			stdout:  "runner alpha alpha=fixed-box.example beta=unset\ngate ran\n",
			runner:  "alpha",
			machine: "fixed-box",
		},
		{
			name: "instance of the first runner",
			placed: grants.Candidate{
				Machine: "i-0abc", Runner: "alpha", Address: "i-0abc.example", Class: "alpha-class", Instance: "i-0abc",
			},
			stdout: "runner alpha alpha=i-0abc.example beta=unset\ngate ran\n", runner: "alpha", machine: "i-0abc",
			instance: "i-0abc",
		},
		{
			name: "fixed host of the second runner",
			placed: grants.Candidate{
				Machine: "beta-box",
				Runner:  "beta",
				Address: "beta-box.example",
				Class:   "beta-class",
			},
			stdout:  "runner beta alpha=unset beta=beta-box.example\ngate ran\n",
			runner:  "beta",
			machine: "beta-box",
		},
		{
			name:   "requesting host",
			placed: grants.Candidate{Machine: placeHostName},
			stdout: "gate ran\n", machine: placeHostName,
		},
	}
}

// wantRoutes is the routes a gate of the placed project carries: one for each runner, each with the class it reaches.
func wantRoutes() []grants.Route {
	return []grants.Route{
		{Runner: "alpha", Argv: []string{"/bin/sh", "runner.sh", "alpha"}, MachineEnv: "ALPHA_MACHINE",
			Classes: []string{"alpha-class"}},
		{Runner: "beta", Argv: []string{"/bin/sh", "runner.sh", "beta"}, MachineEnv: "BETA_MACHINE",
			Classes: []string{"beta-class"}},
	}
}

// checkPlacedRun checks that the one process run recorded is the gate's own argv, recorded with the runner, the machine and the
// instance of the place it ran on.
func checkPlacedRun(t *testing.T, runs []store.ProcessRun, c placeCase) {
	t.Helper()
	if len(runs) != 1 {
		t.Fatalf("%s: process runs = %+v, want one", c.name, runs)
	}
	run := runs[0]
	if !slices.Equal(run.Argv, placeGateArgv()) {
		t.Errorf("%s: recorded argv = %v, want the gate's own %v", c.name, run.Argv, placeGateArgv())
	}
	if run.Runner != c.runner || run.Machine != c.machine || run.MachineInstance != c.instance {
		t.Errorf("%s: recorded runner %q machine %q instance %q, want %q %q %q",
			c.name, run.Runner, run.Machine, run.MachineInstance, c.runner, c.machine, c.instance)
	}
}

// TestPlaceStepGateSentToFixedHostAndInstance resolves a command gate of a step of the placed epic and runs it under a grant the
// pools place on each case's place. The gate's request carries both runners' routes. The run goes through the placed runner's argv
// and sets its machine variable, and is recorded under the gate's own argv with the runner and machine it ran on.
func TestPlaceStepGateSentToFixedHostAndInstance(t *testing.T) {
	t.Parallel()
	repo, base := placeBase(t)
	for _, c := range placeCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
			createPlaceEpic(t, st, repo, base)
			s := &Steps{store: st, environ: startingGateEnviron(t)}
			dir := t.TempDir()
			stepGateWriteFile(t, filepath.Join(dir, "runner.sh"), placeRunnerScript)
			gate, err := s.resolveStepGate(t.Context(), placeHostName, hostexec.NewLocal(), StepStart{
				ID: "place-step", Epic: placeEpic, Workspace: dir,
				CommandGate: &gates.Gate{Name: placeGateName, Argv: placeGateArgv(), Limit: time.Minute},
			})
			if err != nil {
				t.Fatalf("resolve step gate: %v", err)
			}
			if !slices.EqualFunc(gate.grant.Routes, wantRoutes(), routesEqual) {
				t.Fatalf("step gate routes = %+v, want %+v", gate.grant.Routes, wantRoutes())
			}
			pools := &placePools{placed: c.placed}
			ledger := &placeLedger{}
			result, err := runGrantedGate(t.Context(), pools, gate.grant, gateRun{
				Argv: gate.argv, Dir: dir, Limit: gate.limit, Environ: gateEnv(), Host: hostexec.NewLocal(),
				StateDir: gateShortStateDir(t), Ledger: gateLedger{ledger: ledger},
				Run: store.ProcessRun{Epic: placeEpic, Step: "place-step"},
			})
			if err != nil {
				t.Fatalf("run placed gate: %v", err)
			}
			if result.Stdout != c.stdout || result.Exit != 0 {
				t.Errorf("stdout %q exit %d, want %q and 0", result.Stdout, result.Exit, c.stdout)
			}
			if got := pools.requested(); len(got) != 1 || !slices.Equal(got[0].Command, placeGateArgv()) {
				t.Errorf("requested commands = %+v, want the gate's own argv once", got)
			}
			checkPlacedRun(t, ledger.recorded(), c)
		})
	}
}

// routesEqual reports whether two routes are the same route: the runner it reaches, the argv it runs, the variable it reads its
// machine from and the classes it reaches.
func routesEqual(got, want grants.Route) bool {
	return got.Runner == want.Runner && slices.Equal(got.Argv, want.Argv) && got.MachineEnv == want.MachineEnv &&
		slices.Equal(got.Classes, want.Classes)
}

// placeNodeStore is the store a placed node check's NodeChecks runs over: nodeCheckStore, whose process runs go to ledger.
type placeNodeStore struct {
	nodeCheckStore
	ledger *placeLedger
}

// RecordProcessRun keeps the run in ledger, as the ledger of a placed gate does.
func (s placeNodeStore) RecordProcessRun(ctx context.Context, run store.ProcessRun) (int64, error) {
	return s.ledger.RecordProcessRun(ctx, run)
}

// placeNodeFixture is a NodeChecks over the placed epic, with the pools that place its grants and the ledger its runs go to.
type placeNodeFixture struct {
	checks *NodeChecks
	ended  <-chan error
	st     *store.Store
	pools  *placePools
	ledger *placeLedger
}

// placeNodeSetup returns the fixture of a NodeChecks whose pools place every grant on placed, over the placed epic at base of repo.
func placeNodeSetup(t *testing.T, repo, base string, placed grants.Candidate) placeNodeFixture {
	t.Helper()
	st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	createPlaceEpic(t, st, repo, base)
	ended := make(chan error, 4)
	pools := &placePools{placed: placed}
	ledger := &placeLedger{}
	checks := NewNodeChecks(NodeChecksConfig{
		Store:        placeNodeStore{nodeCheckStore: nodeCheckStore{Store: st, ended: ended}, ledger: ledger},
		Pools:        pools,
		Environ:      startingGateEnviron(t),
		StateDir:     t.TempDir(),
		GateStateDir: gateShortStateDir(t),
	})
	t.Cleanup(checks.Close)
	return placeNodeFixture{checks: checks, ended: ended, st: st, pools: pools, ledger: ledger}
}

// TestPlaceNodeCheckSentToFixedHostAndInstance runs a node check that runs the placed epic's gate, under a grant the pools place on
// each case's place. The check's request carries both runners' routes, its run goes through the placed runner's argv, and its process
// run is recorded under the check's own argv with the runner and machine it ran on.
func TestPlaceNodeCheckSentToFixedHostAndInstance(t *testing.T) {
	t.Parallel()
	repo, base := placeBase(t)
	for _, c := range placeCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := placeNodeSetup(t, repo, base, c.placed)
			started, err := f.checks.Run(t.Context(), store.NodeCheck{
				ID: nodeCheckID, Epic: placeEpic, Path: "check", Revision: base, Gate: placeGateName,
				Argv: placeGateArgv(), Limit: 60,
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if started.ID != nodeCheckID {
				t.Fatalf("Run = %+v, want the check %s", started, nodeCheckID)
			}
			nodeCheckEnded(t, f.ended)
			got := nodeCheckStored(t, f.st)
			if got.Stdout != c.stdout || got.Exit != 0 {
				t.Errorf("stdout %q exit %d, want %q and 0", got.Stdout, got.Exit, c.stdout)
			}
			requested := f.pools.requested()
			if len(requested) != 1 || !slices.EqualFunc(requested[0].Routes, wantRoutes(), routesEqual) {
				t.Fatalf("requested routes = %+v, want %+v", requested, wantRoutes())
			}
			checkPlacedRun(t, f.ledger.recorded(), c)
		})
	}
}

// TestPlaceReleaseStepCheckNeverSent checks that a release step's gate carries no routes, though the project at the epic's base
// names runners with machines, so no place is judged for it and its run stays where it runs today. A step's release gate is
// the data command gate of the step, and a node check of the release step is a command node, which names no gate.
func TestPlaceReleaseStepCheckNeverSent(t *testing.T) {
	t.Parallel()
	repo, base := placeBase(t)
	st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	createPlaceEpic(t, st, repo, base)

	s := &Steps{store: st, environ: startingGateEnviron(t)}
	gate, err := s.resolveStepGate(t.Context(), placeHostName, hostexec.NewLocal(), StepStart{
		ID: "place-release", Epic: placeEpic, Workspace: t.TempDir(),
		CommandGate: &gates.Gate{Name: "release", Argv: placeReleaseArgv(), Limit: time.Minute},
	})
	if err != nil {
		t.Fatalf("resolve release step gate: %v", err)
	}
	if len(gate.grant.Routes) != 0 {
		t.Errorf("release step gate routes = %+v, want none", gate.grant.Routes)
	}

	n := NewNodeChecks(NodeChecksConfig{
		Store: nodeCheckStore{Store: st}, Pools: &placePools{}, Environ: startingGateEnviron(t),
		StateDir: t.TempDir(), GateStateDir: gateShortStateDir(t),
	})
	req, err := n.request(t.Context(), hostexec.NewLocal(), placeHostName, t.TempDir(), store.NodeCheck{
		ID: nodeCheckID, Epic: placeEpic, Path: "release", Revision: base, Argv: placeReleaseArgv(), Limit: 60,
	})
	if err != nil {
		t.Fatalf("node check request: %v", err)
	}
	if len(req.Routes) != 0 {
		t.Errorf("release step check routes = %+v, want none", req.Routes)
	}
}

// TestPlaceCaptureUnderRunnerPlacedSameWay runs a capture under the alpha runner, which names machines, on a grant the pools place
// on each case's place. A capture on a fixed host or an instance runs through the runner's argv and sets its variable, and a
// capture on the requesting host runs with no runner. The grant request carries the runner's route, and the capture's own argv.
func TestPlaceCaptureUnderRunnerPlacedSameWay(t *testing.T) {
	t.Parallel()
	for _, c := range placeCases() {
		if c.runner != "alpha" && c.runner != "" {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			repo := stepGitTestRepo(t)
			base := stepGitTestCommit(t, repo, map[string]string{
				".orrery/project.toml": placeProject(placeAlpha), "runner.sh": placeRunnerScript, "marker": "base\n",
			})
			commit := stepGitTestCommit(t, repo, map[string]string{"marker": "at commit\n"})
			st := captureTestStore{Store: epicTestStore(t)}
			briefs := captureTestSeed(t, st, repo, base, 60)
			rig := captureTestNewRig(t, st, "")
			pools := &placePools{placed: c.placed}
			captures := NewCaptures(CapturesConfig{
				Store: rig.st, Steps: rig.steps, Pools: pools,
				Environ: rig.environ, StateDir: rig.stateDir, GateStateDir: rig.gateRoot,
			})
			t.Cleanup(captures.Close)

			capture, err := captures.Capture(t.Context(), captureTestStep, CaptureArgs{
				Commit: commit, Runner: "alpha", Argv: []string{"/bin/sh", "-c", "cat marker"}, Briefs: briefs,
			})
			if err != nil {
				t.Fatalf("Capture: %v", err)
			}
			if capture.Runner != "alpha" {
				t.Fatalf("stored runner = %q, want alpha", capture.Runner)
			}
			got := captureTestDelivered(t, captures, rig.ends, 1)
			// The runner's line, if the place runs one, comes before the capture's own output.
			want := strings.TrimSuffix(c.stdout, "gate ran\n") + "at commit\n"
			if len(got) != 1 || !strings.Contains(got[0].Text, "exit: 0\n") ||
				!strings.Contains(got[0].Text, "stdout, last 200 lines:\n"+want) {
				t.Fatalf("delivered = %+v, want stdout %q with exit 0", got, want)
			}
			requested := pools.requested()
			if len(requested) != 1 || !slices.Equal(requested[0].Command, []string{"/bin/sh", "-c", "cat marker"}) {
				t.Fatalf("requested commands = %+v, want the capture's own argv once", requested)
			}
			if !slices.EqualFunc(requested[0].Routes, wantRoutes()[:1], routesEqual) {
				t.Fatalf("requested routes = %+v, want the alpha runner's route", requested[0].Routes)
			}
		})
	}
}

// TestPlacedGateRunRunsRouteArgvAndSetsMachine checks the argv and environment a placed gate runs with: the route's argv ahead of
// the gate's own, and the route's machine variable set once to the place's address, with an older value dropped. A place on the
// requesting host, or a grant with no place, runs the gate as it is.
func TestPlacedGateRunRunsRouteArgvAndSetsMachine(t *testing.T) {
	t.Parallel()
	base := gateRun{Argv: placeGateArgv(), Environ: []string{"PATH=/bin", "ALPHA_MACHINE=old"}}
	routes := wantRoutes()

	placed, err := placedGateRun(
		base,
		routes,
		grants.Candidate{Machine: "fixed-box", Runner: "alpha", Address: "fixed-box.example"},
	)
	if err != nil {
		t.Fatalf("placedGateRun: %v", err)
	}
	if want := append(slices.Clone(routes[0].Argv), placeGateArgv()...); !slices.Equal(placed.Argv, want) {
		t.Errorf("placed argv = %v, want %v", placed.Argv, want)
	}
	if want := []string{"PATH=/bin", "ALPHA_MACHINE=fixed-box.example"}; !slices.Equal(placed.Environ, want) {
		t.Errorf("placed environ = %v, want %v", placed.Environ, want)
	}
	if !slices.Equal(base.Argv, placeGateArgv()) {
		t.Errorf("gate argv changed to %v; a placed run must not change its own", base.Argv)
	}

	for _, candidate := range []grants.Candidate{{Machine: placeHostName}, {}} {
		same, err := placedGateRun(base, routes, candidate)
		if err != nil {
			t.Fatalf("placedGateRun on %+v: %v", candidate, err)
		}
		if !slices.Equal(same.Argv, placeGateArgv()) || !slices.Equal(same.Environ, base.Environ) {
			t.Errorf("place %+v ran argv %v environ %v, want the gate as it is", candidate, same.Argv, same.Environ)
		}
	}

	if _, err := placedGateRun(base, routes, grants.Candidate{Machine: "x", Runner: "gamma"}); err == nil {
		t.Errorf("placed on runner gamma, which no route names: placedGateRun returned no error")
	} else if !strings.Contains(err.Error(), "gamma") {
		t.Errorf("error %q does not name runner gamma", err)
	}
}

func TestRemoteOnlyNodeAndReproduction(t *testing.T) {
	t.Parallel()
	repo, base := placeBase(t)
	f := placeNodeSetup(t, repo, base, grants.Candidate{})
	_, err := f.st.AnswerEpic(
		t.Context(), placeEpic, "placement-remote-only", "Remote verification only.", store.Maker{}, time.Now(),
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.checks.Run(t.Context(), store.NodeCheck{
		ID: nodeCheckID, Epic: placeEpic, Path: "repro R1", Revision: base, Argv: placeGateArgv(), Limit: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	nodeCheckEnded(t, f.ended)
	got := nodeCheckStored(t, f.st)
	if got.Stdout != "" || !strings.Contains(got.NotRun, "remote-only") {
		t.Errorf("local fallback ran or missing explanation: %+v", got)
	}
	requests := f.pools.requested()
	if len(requests) != 1 || !requests[0].RemoteOnly || len(requests[0].Routes) != 2 {
		t.Fatalf("missing restricted reproduction routes: %+v", requests)
	}
}

func TestRemoteOnlyRejectsLocalGrant(t *testing.T) {
	t.Parallel()
	c := gateCourse{req: grants.Request{Host: placeHostName, RemoteOnly: true, Routes: wantRoutes()}}
	for _, tc := range placeCases() {
		if tc.runner == "" {
			continue
		}
		placed, err := c.place(grants.Grant{Placed: tc.placed})
		if err != nil || len(placed.Argv) == 0 {
			t.Fatalf("rejecting remote route %s: %v", tc.name, err)
		}
	}
	for _, placed := range []grants.Candidate{
		{}, {Machine: placeHostName, Runner: "alpha", Address: "self"}, {Machine: "other"},
	} {
		if _, err := c.place(grants.Grant{Placed: placed}); err == nil {
			t.Errorf("accepted %+v", placed)
		}
	}
}

func TestRemoteOnlyContractPlacement(t *testing.T) {
	t.Parallel()
	repo, base := placeBase(t)
	st := epicTestStore(t)
	ctx := t.Context()
	at := time.Unix(1700000000, 0)
	if err := st.CreateEpic(ctx, store.ChangeRow{
		ID:         placeEpic,
		Repository: repo,
		Base:       base,
		Title:      "Restrict checks",
		Intent:     "Exercise placement",
		Care:       "serious",
		Phase:      "accepted",
		Checks:     "verify usage\nplacement: remote-only\ncheck",
		Created:    at,
		Changed:    at,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: nodeCheckStepID, Dir: repo, State: "working", Kind: store.KindStep},
		store.StepAdd{
			ID:        nodeCheckStepID,
			Agent:     "integrator",
			Prompt:    "merge",
			Schema:    stepLoopSchema,
			Workspace: repo,
			Epic:      placeEpic,
			Revision:  base,
			DoneValue: "done",
		},
	}, at); err != nil {
		t.Fatal(err)
	}
	host := hostexec.NewLocal()
	env := startingGateEnviron(t)
	cmd := CommandRuns{cfg: CommandRunsConfig{Store: st, Environ: env}}
	run := store.CommandRun{
		ID: 1, Host: placeHostName, Caller: nodeCheckStepID, Repository: repo, Dir: repo, Argv: placeGateArgv(),
	}
	req, err := cmd.request(ctx, run, host)
	if err != nil {
		t.Fatal(err)
	}
	capture := evidenceCapture{
		placement: st,
		epic:      placeEpic,
		host:      host,
	}.captureGate(
		repo,
		"test",
		evidence.Item{},
		nil,
	)
	step := stepRun{stepRunConfig: stepRunConfig{store: st, host: host}}
	for _, tc := range []struct {
		run gateRun
		req grants.Request
	}{
		{cmd.gateOf(run, host, nil), req},
		{capture, grants.Request{Epic: placeEpic, Kind: grants.KindCapture, Routes: wantRoutes()[:1]}},
		{step.doneGateRun(1), grants.Request{Epic: placeEpic, Kind: grants.KindStepGate}},
	} {
		if err := tc.run.restrictPlacement(ctx, nil, &tc.req); err != nil {
			t.Fatal(err)
		}
		if !tc.req.RemoteOnly || len(tc.req.Routes) == 0 {
			t.Fatalf("missing placement for %+v", tc.req)
		}
	}
	node := NodeChecks{store: nodeCheckStore{Store: st}, environ: env}
	stepCheck := store.NodeCheck{Step: nodeCheckStepID, Argv: placeGateArgv()}
	check, err := node.request(ctx, host, placeHostName, repo, stepCheck)
	if err != nil || check.Epic != placeEpic {
		t.Fatalf("step-only check lost its Change: %v %+v", err, check)
	}
	absolute := run
	absolute.Argv = []string{repo + "/scripts/build"}
	local, localErr := cmd.request(ctx, absolute, host)
	if localErr != nil {
		t.Fatal(localErr)
	}
	if err := cmd.gateOf(absolute, host, nil).restrictPlacement(ctx, nil, &local); err == nil {
		t.Fatal("remote-only command offered an origin executable")
	}
	deploy := grants.Request{Epic: placeEpic, Command: placeReleaseArgv()}
	if err := capture.restrictPlacement(ctx, nil, &deploy); err != nil || deploy.RemoteOnly {
		t.Fatalf("deployment changed: %v %+v", err, deploy)
	}
}

func TestMergeGateOffersOnlyDirectCheckout(t *testing.T) {
	t.Parallel()
	repo, base := placeBase(t)
	f := placeNodeSetup(t, repo, base, placeCases()[0].placed)
	check := store.NodeCheck{
		Epic:     placeEpic,
		Path:     store.OrdinaryMergePath("integrator"),
		Revision: base,
		Gate:     placeGateName,
		Argv:     placeGateArgv(),
	}
	routes, err := f.checks.checkRoutes(t.Context(), hostexec.NewLocal(), check)
	if err != nil || len(routes) != 0 {
		t.Fatalf("offered unsupported runners: %v, %v", routes, err)
	}
}
