package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

func bindingOrigin(repo string) FleetOrigin {
	return FleetOrigin{
		Authority: fleet.Authority{
			Name:     "studio",
			Machine:  &fleetv1.FleetMachine{MachineId: "studio", Incarnation: "generation"},
			OriginPC: true,
			BootID:   "boot",
			Mapping:  "owner",
		},
		CommonDir:    filepath.Join(repo, ".git"),
		Reports:      map[string]string{"paper": "report"},
		Runner:       paperComponent("runner"),
		Capabilities: paperComponent("caps"),
		Policy:       paperComponent("site"),
	}
}

func bindingAuthority(t *testing.T, st *store.Store, host hostexec.Host, o *FleetOrigin) FleetWorkAuthority {
	t.Helper()
	factory := FleetWorkFactory(func(_ context.Context, name, repo string) (FleetOrigin, error) {
		if name != o.Authority.Name || repo != filepath.Dir(o.CommonDir) {
			return FleetOrigin{}, ErrFleetRoute
		}
		return *o, nil
	})
	work, err := factory(
		t.Context(),
		FleetInstallation{Store: st, Controller: "studio", Hosts: hostexec.Map{"studio": host}},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	return work
}

func bindingCheck(t *testing.T, f nodeCheckFixture, code string, argv []string) FleetInvocation {
	t.Helper()
	check := nodeCheckOf(code, 30, argv...)
	check.Gate = "ordinary"
	if err := f.st.AddNodeCheck(t.Context(), check, commandTestTime()); err != nil {
		t.Fatal(err)
	}
	return FleetInvocation{
		Kind:       grants.KindNodeCheck,
		ID:         check.ID,
		Epic:       check.Epic,
		Gate:       check.Gate,
		Workspace:  f.repo,
		Repository: f.repo,
		Revision:   code,
		Argv:       argv,
		Launch:     argv,
		Limit:      30 * time.Second,
	}
}

func resolveBinding(
	t *testing.T,
	w FleetWorkAuthority,
	v FleetInvocation,
) (FleetProvenance, fleet.Binding, *fleetv1.FleetRequest) {
	t.Helper()
	source, err := w.Resolve(t.Context(), v)
	if err != nil {
		t.Fatal(err)
	}
	b, err := source.Inputs.gateBinding(v.ID, source.Arrived, v.Argv, grants.Requirement{})
	if err != nil {
		t.Fatal(err)
	}
	req, err := w.Bind(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	return source, b, req
}

func TestFleetR9_BindingMatrix(t *testing.T) {
	argv := []string{"/bin/sh", "check.sh"}
	f := nodeCheckSetup(t)
	code := stepGitTestCommit(
		t,
		f.repo,
		map[string]string{"paper.lock": "original", projectFileRel: stateTestUpProject},
	)
	install := stepGitTestCommit(
		t,
		f.repo,
		map[string]string{fleet.DeclarationPath: paperProfile, "paper.lock": "not code"},
	)
	stepGitTestRun(t, f.repo, "update-ref", fleet.InstalledRef, install)
	stepGitTestRun(t, f.repo, "checkout", "--detach", code)
	stepGitTestRun(t, f.repo, "update-ref", "refs/remotes/origin/main", f.head)
	o := bindingOrigin(f.repo)
	o.InstalledCommit = install
	w := bindingAuthority(t, f.st, hostexec.NewLocal(), &o)
	v := bindingCheck(t, f, code, argv)
	t.Run("installed-old-base", func(t *testing.T) {
		source, b, req := resolveBinding(t, w, v)
		if req.Pins.Declaration.Commit != install || req.Pins.CodeRevision.Commit != code ||
			req.Pins.Profile != "paper" ||
			req.Pins.Source != fleetv1.FleetSource_FLEET_SOURCE_INSTALLED ||
			source.Verified.Source.BaseCommit != f.head ||
			source.Verified.StepBase != "" ||
			source.Verified.Report != "report" ||
			len(source.Routes) != 1 ||
			len(source.Routes[0].Argv) != 0 ||
			source.Routes[0].Runner != "build" ||
			b.Keys[0].WorkId != v.ID {
			t.Fatalf("wrong installed selection %v %+v", req, source)
		}
		// A prior controller supplied the ID and age; neither is derived
		// from today's invocation when recovering the occurrence.
		req.RequestId = "original-request"
		req.Arrived.Seconds--
		if err := f.st.SaveFleetRequest(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		_, _, recovered := resolveBinding(t, w, v)
		if !proto.Equal(recovered, req) {
			t.Fatal("changed original request")
		}
		t.Logf("old runner ignored, code=%s installed=%s original arrival=%s", code, install, b.Arrived)
	})
	t.Run("changed-pin", func(t *testing.T) {
		_, b, req := resolveBinding(t, w, v)
		old := o.Policy
		o.Policy = paperComponent("new site")
		if w.Revalidate(t.Context(), b, req) == nil {
			t.Fatal("accepted replaced policy")
		}
		o.Policy = old
		stepGitTestRun(t, f.repo, "update-ref", fleet.InstalledRef, code)
		if w.Revalidate(t.Context(), b, req) == nil {
			t.Fatal("accepted moved ref")
		}
		stepGitTestRun(t, f.repo, "update-ref", fleet.InstalledRef, install)
	})
	t.Run("later-project", func(t *testing.T) {
		later := nodeCheckSetup(t)
		decl := strings.NewReplacer(`base = "commit"`, `base = "edited"`, `edits = []`, `edits = ["README", "extra"]`).
			Replace(paperProfile)
		rev := stepGitTestCommit(t, later.repo, map[string]string{fleet.DeclarationPath: decl, "paper.lock": "new"})
		other := bindingOrigin(later.repo)
		auth := bindingAuthority(t, later.st, hostexec.NewLocal(), &other)
		inv := bindingCheck(t, later, rev, argv)
		if err := os.Remove(filepath.Join(later.repo, "README")); err != nil {
			t.Fatal(err)
		}
		stepGitTestWrite(t, later.repo, "extra", "new bytes")
		got, b, req := resolveBinding(t, auth, inv)
		if req.Pins.Declaration.Commit != rev || len(b.Selection.Edits) != 2 || !b.Selection.Edits[0].Deleted ||
			len(got.Verified.Source.Edits) != 1 ||
			string(got.Verified.Source.Edits[0].Data) != "new bytes" {
			t.Fatalf("lost delta: %+v", got.Verified)
		}
		stepGitTestWrite(t, later.repo, "extra", "changed")
		if auth.Revalidate(t.Context(), b, req) == nil {
			t.Fatal("changed delta revalidated")
		}
		stepGitTestWrite(t, later.repo, "unauthorized", "not allowed")
		if _, err := auth.Resolve(t.Context(), inv); err == nil {
			t.Fatal("unsafe delta downgraded")
		}
	})
	t.Run("step-command-and-evidence", testBindingRows)
	t.Run("forged-privilege", testBindingPrivilege)
	t.Run("diagnostic", func(t *testing.T) {
		o.Required = func([]string) string { return "missing" }
		row, err := f.st.NodeCheck(t.Context(), v.ID)
		if err != nil {
			t.Fatal(err)
		}
		run := f.checks.gate(f.repo, row, nil)
		req := grants.Request{Kind: v.Kind, Repository: v.Repository, Epic: v.Epic, Command: v.Argv, Ref: v.ID}
		c := newGateCourse(t.Context(), &FleetIngress{Resolve: w.Resolve, Binder: w}, req, run, "")
		d := c.req.Fleet.Diagnostic
		if c.req.Fleet.Binding != nil || d == nil || len(d.Findings) == 0 || len(d.Keys) != 1 ||
			d.Keys[0].Repository == f.repo ||
			d.Keys[0].WorkId != v.ID ||
			len(c.req.Routes) != 0 {
			t.Fatal("diagnostic leaked authority or executable work")
		}
	})
}

func testBindingPrivilege(t *testing.T) {
	step := store.EpicReleaseStep{
		Source: store.ReleaseSourceContract,
		Kind:   releasestep.KindCommand,
		Params: releasestep.Params{
			Run:   []string{"/deploy"},
			Check: []string{"/verify"},
			On:    releasestep.OnControllerValue,
			Limit: 30,
		},
	}
	run := store.NodeRun{ID: "release", Path: "ship", Kind: "release", State: store.NodeRunning, Attempt: 1}
	check := store.NodeCheck{
		ID:           store.ReleaseStepWorkID(run, nil, 1),
		State:        store.NodeRunning,
		Path:         run.Path,
		Revision:     "candidate",
		OnController: true,
		Limit:        30,
		Argv:         releasestep.Argv(step.Kind, step.Params, "candidate", ""),
	}
	flow := store.EpicFlow{
		Epic: store.ChangeRow{
			Candidate:    check.Revision,
			Phase:        store.PhaseReleasing,
			ReleaseSteps: []store.EpicReleaseStep{step},
		},
		Runs:   []store.NodeRun{run},
		Checks: []store.NodeCheck{check},
	}
	flow.Releases = []store.ReleaseRun{
		{Part: store.ReleasePartCandidate, Head: check.Revision, Attempt: 1, Passed: true},
	}
	work := managedWork{check: &check}
	work.identifyNode(flow)
	inv := FleetInvocation{Argv: step.Params.Run, Launch: check.Argv, Revision: check.Revision, Release: &step}
	var got FleetProvenance
	if work.release == nil || work.verifyRelease(flow, inv, &got) != nil || !got.Privileged ||
		got.Verified.Release == nil {
		t.Fatal("did not verify stored deployment")
	}
	step.Params.Check = []string{"/bin/true"}
	if work.verifyRelease(flow, inv, &FleetProvenance{}) == nil {
		t.Fatal("forged postcondition authorized")
	}
	f := nodeCheckSetup(t)
	o := bindingOrigin(f.repo)
	w := bindingAuthority(t, f.st, hostexec.NewLocal(), &o)
	v := bindingCheck(t, f, f.head, check.Argv)
	v.Runner = "deploy"
	source, _, req := resolveBinding(t, w, v)
	if source.Privileged || !req.OriginOnly || !slices.Equal(req.Argv, check.Argv) {
		t.Fatal("command spelling or runner authorized a deployment")
	}
	v.Release = &step
	if _, err := w.Resolve(t.Context(), v); !errors.Is(err, ErrFleetRoute) {
		t.Fatalf("forged release accepted: %v", err)
	}
}

func TestFleetR9_OriginAndGatherer(t *testing.T) {
	t.Run("shell-reclaim", testBindingShell)
	t.Run("no-runner-state", func(t *testing.T) {
		repo, rev := stateTestRepo(t, stateTestUpProject)
		st := epicTestStore(t)
		gathererTestEpicIn(t, st, repo, rev)
		gathererTestAddBrief(t, st, "b1", rev, []string{"/test"})
		host := &stateTestHost{
			Host: hostexec.NewLocal(),
			command: func(context.Context, hostexec.CommandCall) ([]byte, error) {
				t.Fatal("state command executed")
				return nil, nil
			},
		}
		trees := &stateTestWorktrees{path: t.TempDir()}
		g := stateTestGatherers(t, st, &gathererTestSteps{}, &captureTestDeliveries{}, host, trees, &stateTestTimers{})
		g.cfg.Pools = &FleetIngress{}
		row, err := st.Epic(t.Context(), gathererTestEpic)
		if err != nil {
			t.Fatal(err)
		}
		brief, err := st.EvidenceRun(t.Context(), "b1")
		if err != nil {
			t.Fatal(err)
		}
		prompt, err := g.prompt(t.Context(), row, []store.EvidenceRun{brief}, nil)
		if err != nil {
			t.Fatal(err)
		}
		event, err := g.briefText(t.Context(), row, brief, map[string]bool{})
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{prompt, event} {
			if !strings.Contains(text, "Warden alone places work") || !strings.Contains(text, "b1") ||
				strings.Contains(text, "/opt/box") ||
				strings.Contains(text, `"runner"`) ||
				strings.Contains(text, "Choose a runner") {
				t.Fatalf("wrong placement prompt %s", text)
			}
		}
		if asks, _ := trees.askedFor(); len(asks) != 0 || len(host.ran()) != 0 || !strings.Contains(prompt, "1 MiB") ||
			!strings.Contains(prompt, "costs what it builds") {
			t.Fatal("probe or missing cost/limits")
		}
	})
}

type shellOriginHost struct {
	hostexec.Host
	repo string
}

func (h shellOriginHost) ReadFile(ctx context.Context, path string) ([]byte, error) {
	if path == "/proc/123/stat" {
		return []byte("123 (a ) b) S " + strings.Repeat("0 ", 18) + "987"), nil
	}
	return h.Host.ReadFile(ctx, path)
}
func (h shellOriginHost) EvalSymlinks(ctx context.Context, path string) (string, error) {
	if path == "/proc/123/cwd" {
		return h.repo, nil
	}
	return h.Host.EvalSymlinks(ctx, path)
}

func testBindingShell(t *testing.T) {
	f := nodeCheckSetup(t)
	o := bindingOrigin(f.repo)
	auth := bindingAuthority(t, f.st, shellOriginHost{hostexec.NewLocal(), f.repo}, &o)
	ctx := context.WithValue(t.Context(), proofPeerKey{}, ProofProcess{PID: 123, Start: 987})
	if _, err := auth.Lookup(ctx, "", 124, ""); err == nil {
		t.Fatal("forged pid")
	}
	source, err := auth.Lookup(ctx, "", 123, "")
	if err != nil {
		t.Fatal(err)
	}
	in := source.Inputs
	in.RequestID = "occurrence"
	argv := []string{"/run", "literal"}
	shell := grants.Request{GrantID: "grant", ClientPID: 123, Command: argv}
	in.Provenance = signalSubmission(
		"",
		"shell",
		f.repo,
		shellIdentity(shell, in.Checkout),
		argv,
		commandTestTime(),
		nil,
	).Provenance
	b := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND, in.RequestID, commandTestTime(), argv)
	req, err := auth.Bind(ctx, b)
	if err != nil || !req.OriginOnly || req.Pins.CodeRevision.Commit != f.head {
		t.Fatalf("shell origin: %v %v", req, err)
	}
	lease := &fleetv1.FleetLease{GrantId: "grant", HolderId: "holder", Machine: in.Origin}
	history := fleet.History{
		Request: req,
		Records: []*fleetv1.FleetRecord{
			{RecordId: "lease", Body: &fleetv1.FleetRecord_Lease{Lease: lease}},
			{RecordId: "attempt", Body: &fleetv1.FleetRecord_Attempt{Attempt: &fleetv1.FleetAttempt{}}},
		},
	}
	version := fleet.RequestVersion{RequestID: in.RequestID, Revision: 3, Sequence: 8}
	place := fleet.Placement{Destination: in.Origin, RouteID: "here", HolderID: "holder"}
	decision := store.FleetDecision{
		ID:          "decision",
		Allocations: map[string]fleet.Allocation{"lease": {}},
		Batch:       fleet.Batch{Actions: []fleet.Action{{Kind: fleet.Admit, Target: &version, Placement: &place}}},
	}
	state := store.FleetRestore{
		Histories: []fleet.History{history},
		Decisions: []store.FleetDecision{decision},
		Grants: []store.GrantRow{
			{ID: "grant", ClientHost: "studio", ClientPID: 123, ClientStart: 987, Pools: "[]", Command: argv},
		},
	}
	w, ok := auth.(*workAuthority)
	if !ok {
		t.Fatal("missing production work authority")
	}
	got, err := w.reclaim(ctx, state, "", "grant", in)
	if err != nil || got.Prior.Version != version || got.Prior.Attempt.AttemptID != "attempt" ||
		!got.Original.Fleet.Binding.Arrived.Equal(commandTestTime()) ||
		!got.identifies(grants.Request{GrantID: "grant", ClientPID: 123, Command: argv}, false) {
		t.Fatalf("wrong reclaim %+v: %v", got, err)
	}
	state.Grants[0].ClientStart++
	if _, err = w.reclaim(ctx, state, "", "grant", in); err == nil {
		t.Fatal("pid reuse accepted")
	}
}

func testBindingRows(t *testing.T) {
	ctx := t.Context()
	repo := stepGitTestRepo(t)
	start := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	argv := []string{"/bin/sh", "check.sh"}
	code := stepGitTestCommit(t, repo, map[string]string{fleet.DeclarationPath: paperProfile, "paper.lock": "lock"})
	st := epicTestStore(t)
	origin := bindingOrigin(repo)
	auth := bindingAuthority(t, st, hostexec.NewLocal(), &origin)
	step := store.StepAdd{
		ID:        "writer",
		Agent:     "writer",
		Host:      "studio",
		Workspace: repo,
		Revision:  start,
		Gate:      argv,
		GateName:  "paper",
		GateLimit: time.Minute,
	}
	if err := st.ApplyEngine(ctx, []store.EngineOp{step}, commandTestTime()); err != nil {
		t.Fatal(err)
	}
	inv := FleetInvocation{
		Kind:       grants.KindStepGate,
		ID:         "writer:1",
		Step:       step.ID,
		Gate:       step.GateName,
		Repository: repo,
		Workspace:  repo,
		Revision:   code,
		Argv:       argv,
		Launch:     argv,
		Material:   FleetMaterial{StepBase: start},
		Limit:      time.Minute,
		Arrived:    commandTestTime(),
	}
	got, _, _ := resolveBinding(t, auth, inv)
	if got.Verified.StepBase != start || got.Verified.Source.BaseCommit != start {
		t.Fatal("lost step comparison")
	}
	amount := int64(8192)
	row := store.CommandRun{
		Caller:     step.ID,
		Host:       step.Host,
		Dir:        repo,
		Repository: repo,
		Argv:       argv,
		Run:        slices.Concat([]string{"/env", "literal value"}, argv),
		Limit:      time.Minute,
		State:      store.CommandQueued,
		Created:    commandTestTime(),
	}
	row.Signal = signalSubmission(
		row.Caller,
		"writer",
		repo,
		"env",
		argv,
		row.Created,
		&fleetv1.FleetDimensions{RamBytes: &amount},
	)
	id, err := st.AddCommandRun(ctx, row)
	if err != nil {
		t.Fatal(err)
	}
	row.ID = id
	gate := gateRun{Dir: repo, Argv: row.Run, Limit: row.Limit, work: managedWork{command: &row}}
	req := grants.Request{
		Kind:       grants.KindCommand,
		Ref:        commandRunID(id),
		Repository: repo,
		Command:    argv,
		Host:       step.Host,
	}
	course := newGateCourse(ctx, &FleetIngress{Resolve: auth.Resolve, Binder: auth}, req, gate, "")
	b := course.req.Fleet.Binding
	if b == nil || b.Submitted.GetRamBytes() != amount || !slices.Equal(b.Argv, argv) ||
		!slices.Equal(course.invocation("").Launch, row.Run) {
		t.Fatalf("lost command envelope or estimate: %+v", b)
	}
	gathererTestEpicIn(t, st, repo, code)
	gathererTestAddBrief(t, st, "brief", code, []string{"/test"})
	direct := FleetInvocation{
		Kind:       grants.KindCapture,
		ID:         "brief",
		Epic:       gathererTestEpic,
		Workspace:  repo,
		Repository: repo,
		Revision:   code,
		Argv:       []string{"/test"},
		Launch:     []string{"/test"},
		Limit:      time.Minute,
		Material:   FleetMaterial{Files: []string{"marker"}},
	}
	proof, err := auth.Resolve(ctx, direct)
	if err != nil || !slices.Equal(proof.Verified.Files, direct.Material.Files) {
		t.Fatalf("direct proof: %v", err)
	}
	capture := store.Capture{
		ID:         "capture",
		Step:       step.ID,
		Role:       captureRoleStep,
		Epic:       gathererTestEpic,
		Repository: repo,
		Commit:     code,
		Argv:       argv,
		Briefs:     []string{"brief"},
		Files:      []string{"report"},
		Created:    row.Created,
		Limit:      60,
	}
	if err = st.AddCapture(ctx, capture); err != nil {
		t.Fatal(err)
	}
	direct.ID, direct.Step, direct.Argv, direct.Launch, direct.Briefs, direct.Material.Files = capture.ID, step.ID, argv, argv, capture.Briefs, capture.Files
	if _, err = auth.Resolve(ctx, direct); err != nil {
		t.Fatal(err)
	}
	direct.Briefs = []string{"another"}
	if _, err = auth.Resolve(ctx, direct); err == nil {
		t.Fatal("replaced brief accepted")
	}
}

// TestFleetR9_ReviewedLaunchRefusesInsertedEnvironment is the probe for launch authentication. The trusted envelope is the
// reviewed wrapper, then the reviewed environment, then the approved argv. A launch that differs from that envelope by an
// inserted executable or environment word must not match, even though its wrapper and argv are intact.
func TestFleetR9_ReviewedLaunchRefusesInsertedEnvironment(t *testing.T) {
	const dir = "/state/orrery/proof-run-1"
	argv := []string{"go", "run", "./scripts/proofproject", "run", "go-whole"}
	reviewed := []string{"/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"}
	evil := []string{"/tmp/evil", "PROJECT_RECIPE_ENV=reviewed"}
	trusted := slices.Concat(recipePrefix(dir), reviewed, argv)

	if !reviewedLaunchMatches(trusted, trusted) {
		t.Fatal("the reviewed launch must match its trusted envelope")
	}
	if got := reviewedLaunchMatches(slices.Concat(recipePrefix(dir), evil, argv), trusted); got {
		t.Fatal("an inserted executable between the wrapper and argv matched the reviewed launch")
	}
	if got := reviewedLaunchMatches(slices.Concat(recipePrefix(dir), reviewed, []string{"-x"}, argv), trusted); got {
		t.Fatal("an inserted environment word between the environment and argv matched the reviewed launch")
	}
}
