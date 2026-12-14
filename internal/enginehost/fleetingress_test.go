package enginehost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

const managedReport = "managed output\n"

type managedHolder struct {
	wait chan struct{}
	exit hostexec.Exit
}

func (h managedHolder) Wait() error {
	if h.wait != nil {
		<-h.wait
	}
	return nil
}

func (h managedHolder) Exit() (hostexec.Exit, bool) { return h.exit, true }

func (h managedHolder) Detach() error { return nil }

type managedHost struct {
	hostexec.Host
	calls                         atomic.Int32
	launches                      []hostexec.Launch
	stop                          chan struct{}
	running                       chan struct{}
	failed, live, loss, failCheck bool
	record                        *hostexec.Exit
}

func managedExit() hostexec.Exit {
	return hostexec.Exit{
		Reason:      hostexec.ReasonExited,
		Stdout:      managedReport,
		StdoutBytes: int64(len(managedReport)),
		KeyLines:    []string{"summary"},
	}
}

func (h *managedHost) Launch(_ context.Context, l hostexec.Launch) (hostexec.Held, error) {
	h.launches = append(h.launches, l)
	first := h.calls.Add(1) == 1
	if first && h.failed {
		return nil, errors.New("failed launch")
	}
	exit := managedExit()
	if first && h.failCheck {
		exit.Code = 1
	}
	if first && h.loss {
		exit.Code = store.EnvironmentExit
	}
	if first && h.stop != nil {
		close(h.running)
		return managedHolder{h.stop, exit}, nil
	}
	return managedHolder{exit: exit}, nil
}

func (h *managedHost) Stop(context.Context, string) error {
	if h.stop != nil {
		close(h.stop)
	}
	return nil
}

func (h *managedHost) Reattach(context.Context, string, string) (hostexec.Held, error) {
	if h.live {
		return managedHolder{exit: managedExit()}, nil
	}
	return nil, hostexec.ErrGone
}

func (h *managedHost) ExitRecord(string) (hostexec.Exit, bool) {
	if h.record != nil {
		return *h.record, true
	}
	return hostexec.Exit{}, false
}

type managedPort struct {
	issued int
	*fakeGatePools
	host                                       *managedHost
	offers                                     chan grants.Request
	answers                                    chan grants.Grant
	checks                                     atomic.Int32
	invocations                                []FleetInvocation
	retries                                    []FleetRetry
	stop                                       *grants.RunStop
	remote, stale, unsafe, privileged, missing bool
	revision                                   string
	ingress                                    *FleetIngress
}

func newManagedPort() *managedPort {
	p := &managedPort{
		fakeGatePools: &fakeGatePools{},
		host:          &managedHost{Host: hostexec.NewLocal()},
		offers:        make(chan grants.Request),
		answers:       make(chan grants.Grant),
	}
	p.ingress = &FleetIngress{PoolCommands: p, Resolve: p.resolve, Reoffer: p.reoffer, Background: p.fakeGatePools}
	return p
}

func (p *managedPort) Ruled() bool { return true }

func (p *managedPort) resolve(_ context.Context, v FleetInvocation) (FleetProvenance, error) {
	p.invocations = append(p.invocations, v)
	if p.missing {
		return FleetProvenance{}, fmt.Errorf("private-address: %w", ErrFleetRoute)
	}
	rev := v.Revision
	if rev == "" {
		rev = p.revision
	}
	return FleetProvenance{Privileged: p.privileged, Restartable: !p.unsafe, Inputs: FleetInputs{
		Selection: fleet.Selection{
			Repository: v.Repository,
			CommonDir:  filepath.Join(v.Repository, ".git"),
			CodeCommit: rev,
		},
		Origin: &fleetv1.FleetMachine{
			MachineId:   "origin",
			Incarnation: "boot",
		},
		Runner:       paperComponent("runner"),
		Capabilities: paperComponent("tools"),
		Policy:       paperComponent("policy"),
	}}, nil
}

func (p *managedPort) reoffer(_ context.Context, r FleetRetry) (fleet.AttemptFence, error) {
	p.retries = append(p.retries, r)
	if p.unsafe {
		return fleet.AttemptFence{}, errors.New("unresolved effect")
	}
	if r.Attempt.AttemptID == "" {
		return managedFence(r.RequestID, 0, "origin"), nil
	}
	return r.Attempt, nil
}

func (p *managedPort) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	if err := send(grants.Event{Position: 1}); err != nil {
		return err
	}
	select {
	case p.offers <- req:
	case <-ctx.Done():
		return ctx.Err()
	}
	var grant grants.Grant
	select {
	case grant = <-p.answers:
	case <-ctx.Done():
		return ctx.Err()
	}
	if grant.ID == "" {
		return errors.New("declined")
	}
	if err := send(grants.Event{Grant: &grant}); err != nil {
		return err
	}
	if p.host.stop != nil && req.Fleet.Previous == nil {
		select {
		case <-p.host.running:
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := send(grants.Event{Stop: grant.Members, Ruled: p.stop}); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return ctx.Err()
}

func managedFence(id string, i int, dest string) fleet.AttemptFence {
	return fleet.AttemptFence{
		RequestID: id,
		AttemptID: fmt.Sprintf("attempt-%d", i),
		LeaseID:   fmt.Sprintf("lease-%d", i),
		HolderID:  fmt.Sprintf("holder-%d", i),
		GrantID:   fmt.Sprintf("grant-%d", i),
		Machine:   &fleetv1.FleetMachine{MachineId: dest, Incarnation: "boot"},
	}
}

func (p *managedPort) grant(req grants.Request, i int) grants.Grant {
	dest := "origin"
	var route grants.Route
	if p.remote && i == 1 {
		dest = commandFixedHost
		route = grants.Route{Runner: "chosen", Argv: []string{"/exact/adapter", "--"}, MachineEnv: "FLEET_DEST"}
	}
	if req.GrantID != "" {
		i = 0
	}
	fence := managedFence(req.Fleet.Binding.RequestID, i, dest)
	use := fleet.Use{
		Attempt:    fence,
		DecisionID: fmt.Sprintf("decision-%d", i),
		Placement:  fleet.Placement{HolderID: fence.HolderID, Destination: fence.Machine, RouteID: "chosen-route"},
	}
	return grants.Grant{
		ID:      fence.GrantID,
		Members: fakeGateMembers(req.Needs),
		Placed:  grants.Candidate{Machine: dest, Runner: route.Runner, Address: "selected", Class: lostFixedClass},
		Fleet: &grants.Reservation{
			Use:        use,
			Route:      route,
			Reattached: req.GrantID != "",
			Check: func(ctx context.Context, got fleet.Use) error {
				p.checks.Add(1)
				if !sameFence(use.Attempt, got.Attempt) || p.stale {
					return fleet.ErrStaleRuling
				}
				return ctx.Err()
			},
		},
	}
}

// Drive the real caller concurrently. Hold each Acquire open until the test
// has observed the preceding launches and the complete submitted occurrence.
func (p *managedPort) judge(t *testing.T, work func() error, want ...int) []grants.Request {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- work() }()
	var requests []grants.Request
	for {
		select {
		case err := <-done:
			if err != nil || len(requests) != len(want) {
				t.Fatalf("work error=%v, requests=%d want %d", err, len(requests), len(want))
			}
			return requests
		case req := <-p.offers:
			n := len(requests)
			requests = append(requests, req)
			if n >= len(want) || int(p.host.calls.Load()) != want[n] || req.Fleet == nil {
				p.answers <- grants.Grant{}
				t.Fatalf("unexpected offer %d launches=%d occurrence=%+v", n, p.host.calls.Load(), req.Fleet)
			}
			if d := req.Fleet.Diagnostic; d != nil {
				p.answers <- grants.Grant{}
				if req.Fleet.Binding != nil || len(req.Command) != 0 || len(d.Keys) == 0 || len(d.Findings) == 0 ||
					req.Repository != "" || req.Workspace != "" || req.Project != "" || req.Holder != "" ||
					strings.Contains(fmt.Sprint(d), "private-") || strings.Contains(fmt.Sprint(d), "/") {
					t.Fatalf("unsafe diagnostic %+v", d)
				}
				t.Logf(
					"withheld starts=%d request=%.12s diagnostic=%v redacted (no argv or checkout) judged decline launches=0",
					want[n],
					d.RequestID,
					d.Findings,
				)
				continue
			}
			p.issued++
			grant := p.grant(req, p.issued)
			b := req.Fleet.Binding
			t.Logf(
				"withheld=%d work=%s id=%.12s age-from=%d prev=%s ruled=%s %s on=%s reclaim=%t",
				want[n],
				b.Keys[0].WorkId,
				b.RequestID,
				b.Arrived.Unix(),
				previousAttempt(req),
				grant.Fleet.Use.Attempt.AttemptID,
				grant.ID,
				grant.Placed.Machine,
				grant.Fleet.Reattached,
			)
			p.answers <- grant
		}
	}
}

func previousAttempt(req grants.Request) string {
	if req.Fleet.Previous == nil {
		return "none"
	}
	return req.Fleet.Previous.AttemptID
}

func (p *managedPort) counts(t *testing.T, checks, launches int) {
	t.Helper()
	if int(p.checks.Load()) != checks || len(p.host.launches) != launches {
		t.Fatalf("checks=%d launches=%d want %d,%d", p.checks.Load(), len(p.host.launches), checks, launches)
	}
	t.Logf("pre-use checks=%d launches=%d", checks, launches)
}

func TestFleetR2_ManagedEntries(t *testing.T) {
	t.Run("task and step gates repeated rounds", managedSteps)
	for _, kind := range []string{"workflow gate", "direct command", "agent sandbox", "task reproduction", "reproduction", "portable release", "privileged deploy", "unsupported sandbox"} {
		t.Run(kind, func(t *testing.T) { managedNode(t, kind) })
	}
	t.Run("evidence run", managedEvidence)
	t.Run("control and cancellation", managedControl)
	for _, runner := range []string{"local", "private-absent"} {
		t.Run("associated capture "+runner, func(t *testing.T) { managedCapture(t, runner) })
	}
	for _, kind := range []string{"native agent command unmeasured", "invalid declaration", "missing route", "not control"} {
		t.Run(kind, func(t *testing.T) { managedCommand(t, kind) })
	}
}

func managedStepRun(t *testing.T, p *managedPort) *stepRun {
	t.Helper()
	f := newStepGateFixture(t)
	f.steps.pools = p.ingress
	repo, rev := captureTestRepo(t)
	gate := stepCommandGateData([]string{"/bin/true"})
	gate.Starting.Cores = 2
	start := stepCommandGateStart(repo, &gate)
	start.ID = nodeCheckStepID
	start.Task = "T5"
	resolved, err := f.steps.dataCommandGate(t.Context(), "origin", p.host, start)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.ApplyEngine(
		t.Context(),
		[]store.EngineOp{store.StepAdd{ID: start.ID, Agent: "worker", Prompt: "test", Host: "origin"}},
		commandTestTime(),
	); err != nil {
		t.Fatal(err)
	}
	return &stepRun{
		watch: newStepWatch(commandTestTime(), time.Minute),
		stepRunConfig: stepRunConfig{
			id:        start.ID,
			task:      start.Task,
			dir:       repo,
			host:      p.host,
			grant:     resolved.grant,
			pools:     p.ingress,
			writer:    f.steps.writer,
			gate:      resolved.argv,
			gateLimit: resolved.limit,
			gateName:  resolved.name,
			now:       commandTestTime,
			stateDir:  gateShortStateDir(t),
		},
		roundCommit: rev,
	}
}

func managedSteps(t *testing.T) {
	p := newManagedPort()
	r := managedStepRun(t, p)
	var first string
	for round := 1; round <= 2; round++ {
		var result gateResult
		offers := p.judge(
			t,
			func() error { var err error; result, err = r.runDoneGate(t.Context(), round); return err },
			round-1,
		)
		b := offers[0].Fleet.Binding
		if b == nil || b.RequestID == first || b.Keys[0].WorkId != fmt.Sprintf("%s:%d", r.id, round) ||
			offers[0].Task != "T5" ||
			b.Minimum.CPUCores == nil ||
			*b.Minimum.CPUCores != 2 ||
			result.Stdout != managedReport ||
			len(result.Members) != 3 {
			t.Fatalf("round %d binding=%+v result=%+v", round, b, result)
		}
		first = b.RequestID
		t.Logf("round %d report=%q members=%v", round, result.Stdout, result.Members)
	}
	p.counts(t, 2, 2)
}

type managedNodeStore struct {
	NodeCheckStore
	flow store.EpicFlow
}

func (s managedNodeStore) EpicFlow(ctx context.Context, _ string) (store.EpicFlow, error) {
	return s.flow, ctx.Err()
}

func managedNode(t *testing.T, kind string) {
	t.Helper()
	p := newManagedPort()
	loads := 0
	home := t.TempDir()
	f := nodeCheckSetupWith(t, func(cfg *NodeChecksConfig) {
		cfg.Pools = p.ingress
		cfg.Now = commandTestTime
		cfg.HostLoad = func(context.Context, string) (node.Load, error) { loads++; return node.Load{LoadPercent: 42}, nil }
		cfg.Environ = append(cfg.Environ, "HOME="+home)
		cfg.Hosts = hostexec.Map{"": p.host, "controller": p.host}
		cfg.Controller = "controller"
		if kind == "agent sandbox" {
			cfg.Sandbox = "/sandbox"
		}
	})
	check := nodeCheckOf(f.head, 70, "/bin/true")
	run := store.NodeRun{ID: "node", Path: check.Path, Kind: "release", Attempt: 1}
	step := store.EpicReleaseStep{
		Kind:   releasestep.KindCommand,
		Params: releasestep.Params{Run: check.Argv, Check: []string{"/bin/false"}, Limit: 70},
	}
	flow := store.EpicFlow{Epic: store.ChangeRow{ID: check.Epic, Base: f.head}, Runs: []store.NodeRun{run}}
	switch kind {
	case "workflow gate":
		check.Gate = "unit"
	case "direct command":
		check.Argv = releasestep.Argv(step.Kind, step.Params, f.head, "")
	case "agent sandbox", "unsupported sandbox":
		addNodeCheckStep(t, f.st, f.repo)
		check.Step = nodeCheckStepID
		check.Epic = ""
	case "task reproduction":
		check.Path = "T5"
		flow.Epic.Tasks = []store.ChangeTask{{Seq: 5, Red: &store.EvidenceRun{ID: "red", Epic: check.Epic}}}
	case "reproduction":
		flow.Runs[0].Kind = "integrate"
		flow.Epic.Requirements = []store.ChangeRequirement{{ID: "R2"}}
		flow.Evidence = []store.EvidenceRun{
			{ID: "red", Epic: check.Epic, Item: "R2", Phase: evidence.PhaseRed, State: "ended", Revision: f.head},
		}
		check.ID = store.NodeWorkID(run.ID, run.Attempt, "repro R2")
	case "portable release", "privileged deploy":
		if kind == "privileged deploy" {
			step.Params.On = releasestep.OnControllerValue
			check.OnController = true
			p.privileged = true
		}
		check.ID = store.ReleaseStepWorkID(run, nil, 1)
		flow.Epic.ReleaseSteps = []store.EpicReleaseStep{step}
		check.Argv = releasestep.Argv(step.Kind, step.Params, f.head, "")
	}
	f.checks.store = managedNodeStore{f.checks.store, flow}
	var end store.NodeCheck
	work := func() error {
		if _, err := f.checks.Run(t.Context(), check); err != nil {
			return err
		}
		var err error
		end, err = f.checks.Await(t.Context(), check.ID)
		return err
	}
	if p.privileged {
		p.judge(t, work)
		p.counts(t, 0, 1)
		if loads != 2 || len(p.requested()) != 1 || end.Stdout != managedReport ||
			p.host.launches[0].Path != hostexec.Orrery {
			t.Fatalf("privileged host run %+v", end)
		}
		t.Log("verified privileged deploy: host lock only; fleet offers=0, background load recorded at start and end")
		return
	}
	offers := p.judge(t, work, 0)
	if kind == "unsupported sandbox" {
		p.counts(t, 0, 0)
		if end.NotRun == "" || offers[0].Fleet.Diagnostic == nil {
			t.Fatal(end)
		}
		return
	}
	p.counts(t, 1, 1)
	b := offers[0].Fleet.Binding
	if b.Keys[0].WorkId != check.ID || end.Stdout != managedReport || end.Exit != 0 || len(end.KeyLines) != 1 ||
		p.host.launches[0].Limit != 70*time.Second {
		t.Fatalf("node binding=%+v report=%+v", b, end)
	}
	if strings.HasSuffix(kind, "reproduction") && b.Reproduces.GetWorkId() != "red" {
		t.Fatal("lost reproduction link")
	}
	if kind == "agent sandbox" &&
		(!slices.Contains(p.host.launches[0].Args, "/sandbox") || !slices.Contains(p.host.launches[0].Args, "PrivateNetwork=yes")) {
		t.Fatal("sandbox lost")
	}
	if kind == "portable release" &&
		(!slices.Equal(b.Argv, step.Params.Run) || !slices.Equal(p.host.launches[0].Args, check.Argv[1:])) {
		t.Fatal("lost declared release work or check")
	}
	if kind == "direct command" && (!slices.Equal(b.Argv, check.Argv) || p.invocations[0].Release != nil) {
		t.Fatal("argv became a release")
	}
	t.Logf("report=%q key lines=%v reproduces=%s", end.Stdout, end.KeyLines, b.Reproduces.GetWorkId())
}

func managedEvidence(t *testing.T) {
	p := newManagedPort()
	repo, rev := captureTestRepo(t)
	c := evidenceCaptureFor(t, p.ingress).onHost("origin", p.host)
	c.now = commandTestTime
	item := evidence.Item{Capture: []string{"/bin/true"}, Limit: 42}
	var end store.EvidenceCapture
	offers := p.judge(t, func() error {
		var err error
		end, err = c.run(t.Context(), repo, rev, "evidence-1", item, nil)
		return err
	}, 0)
	p.counts(t, 1, 1)
	if offers[0].Fleet.Binding.Keys[0].Kind != fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN ||
		end.LogHash != evidenceCaptureHash(managedReport) ||
		end.NotCaptured != "" {
		t.Fatalf("capture %+v", end)
	}
	t.Logf("exit=%d log=%s", end.Exit, end.LogHash)
}

func managedCapture(t *testing.T, runner string) {
	t.Helper()
	p := newManagedPort()
	repo, rev := captureTestRepo(t)
	st := captureTestStore{Store: epicTestStore(t)}
	briefs := captureTestSeed(t, st, repo, rev, 10, 40)
	rig := captureTestNewRig(t, st, "")
	c := rig.captures(t)
	c.captures.pools = p.ingress
	c.captures.now = commandTestTime
	c.now = commandTestTime
	c.hosts = hostexec.Map{"": p.host}
	var row store.Capture
	offers := p.judge(t, func() error {
		var err error
		row, err = c.Capture(
			t.Context(),
			captureTestStep,
			CaptureArgs{Commit: rev, Argv: []string{"/bin/true"}, Briefs: briefs, Runner: runner},
		)
		c.drives.Wait()
		return err
	}, 0)
	got := captureTestStored(t, st, row.ID)
	if runner != "local" {
		p.counts(t, 0, 0)
		if offers[0].Fleet.Diagnostic == nil || got.NotCaptured == "" {
			t.Fatal(got)
		}
		return
	}
	p.counts(t, 1, 1)
	keys := offers[0].Fleet.Binding.Keys
	if len(keys) != 3 || keys[0].WorkId != row.ID || keys[1].WorkId != briefs[0] || keys[2].WorkId != briefs[1] ||
		got.Grant != "grant-1" || got.Holder == "" || got.LogHash != evidenceCaptureHash(managedReport) ||
		p.host.launches[0].Limit != 40*time.Second {
		t.Fatalf("keys=%v row=%+v", keys, got)
	}
	t.Logf("associated briefs=%v stored grant=%s log=%s", briefs, got.Grant, got.LogHash)
}

func managedPortableRepo(t *testing.T) (string, string) {
	t.Helper()
	repo := stepGitTestRepo(t)
	rev := stepGitTestCommit(
		t,
		repo,
		map[string]string{fleet.DeclarationPath: paperProfile, "paper.lock": "lock", "check.sh": "exit 0"},
	)
	return repo, rev
}

func managedCommand(t *testing.T, kind string) {
	t.Helper()
	p := newManagedPort()
	repo, rev := managedPortableRepo(t)
	p.revision = rev
	f := newCommandStartFixture(t, stepGatePoolsText("gate"))
	f.runs.cfg.Pools = p.ingress
	f.runs.cfg.Hosts = hostexec.Map{commandStartHost: p.host}
	f.runs.cfg.GateStateDir = gateShortStateDir(t)
	switch kind {
	case "native agent command unmeasured":
		p.remote = true
	case "invalid declaration":
		p.revision = stepGitTestCommit(t, repo, map[string]string{fleet.DeclarationPath: "private-invalid"})
	case "missing route":
		p.missing = true
	case "not control":
		p.privileged = true
	}
	service := commandService{runs: f.runs}
	argv := []string{"/bin/sh", "check.sh"}
	req := connect.NewRequest(&v1.RunCommandRequest{Dir: repo, Argv: argv, Limit: 60})
	req.Header().Set(protocol.HeaderSession, commandStartStep)
	done := make(chan error, 1)
	f.runs.launchRun = func(ctx context.Context, row store.CommandRun) error {
		err := f.runs.launch(ctx, row)
		done <- err
		return err
	}
	var events []CommandEvent
	f.runs.cfg.observe = func(_ int64, ev CommandEvent) { events = append(events, ev) }
	offers := p.judge(t, func() error {
		_, err := service.RunCommand(t.Context(), req)
		if err != nil {
			return err
		}
		return <-done
	}, 0)
	row, err := f.store.CommandRunByID(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !p.remote {
		p.counts(t, 0, 0)
		if offers[0].Fleet.Diagnostic == nil || row.End.State != commandNotRun {
			t.Fatalf("%+v", row)
		}
		return
	}
	p.counts(t, 1, 1)
	launch := p.host.launches[0]
	if p.invocations[0].Step != commandStartStep || !slices.Equal(offers[0].Fleet.Binding.Argv, argv) ||
		len(events) != 3 ||
		events[0].Queued == nil ||
		events[1].Running == nil ||
		events[1].Running.Machine != commandFixedHost ||
		events[2].Ended == nil ||
		row.Machine != commandFixedHost || row.Grant != "grant-1" ||
		string(row.End.Stdout) != managedReport ||
		launch.Path != "/exact/adapter" ||
		!slices.Contains(launch.Env, "FLEET_DEST=selected") {
		t.Fatalf("events=%+v row=%+v launch=%+v", events, row, launch)
	}
	t.Logf(
		"agent caller=%s queue/running/end observed; selected=%s grant=%s report=%q",
		row.Caller,
		row.Machine,
		row.Grant,
		row.End.Stdout,
	)
}

// The judge has a page reader and an inbox, not a path to a work grant.
type managedControlPlane struct {
	fleet.RulingQueue
	fleet.Incidents
}

func managedControl(t *testing.T) {
	p := newManagedPort()
	f, row := managedRun(t, p)
	done := f.launchAsync(row)
	var offer grants.Request
	select {
	case offer = <-p.offers:
	case err := <-done:
		t.Fatalf("no pending command: %v", err)
	}
	plane := managedControlPlane{}
	warden := NewFleetWarden(FleetWardenConfig{Now: commandTestTime, Rulings: &FleetRulingConfig{
		Queue:     plane,
		Incidents: plane,
		Judge: func(_ context.Context, page fleet.BoardPage, _ fleet.PageReader) (fleet.Batch, error) {
			return fleet.Batch{Snapshot: page.Snapshot}, nil
		},
	}})
	page := fleet.BoardPage{Snapshot: fleet.SnapshotRef{ID: "control"}}
	batch, err := warden.JudgeFleet(t.Context(), page)
	if err != nil || batch.Snapshot != page.Snapshot || offer.Fleet == nil || offer.Fleet.Binding == nil {
		t.Fatalf("control blocked: %v %+v", err, offer)
	}
	if err = f.runs.Stop(t.Context(), commandRunID(row.ID), "cancel"); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if got := f.stored(row); got.End.State != commandStopped || len(p.invocations) != 1 {
		t.Fatal(got.End)
	}
	p.counts(t, 0, 0)
	t.Log("one project request withheld; control judge and owner stop completed without acquiring work; no grant")
}
