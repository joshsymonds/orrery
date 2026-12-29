package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

type checkoutProbe struct {
	hostexec.Host
	root   string
	packed bool
}

func (n *checkoutProbe) RunCommand(ctx context.Context, q *wire.CommandWork) (*wire.CommandAnswer, error) {
	if q.Operation == snapshotCommand {
		n.packed = true
		return nil, errors.New("unexpected snapshot")
	}
	return NodeCommand(ctx, n.root, "", q)
}

func (y *yard) commitCheckout() {
	y.git("add", ".")
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qm", "project")
}

func TestProjectBeforeSnapshot(t *testing.T) {
	y := newYard(t)
	y.commitCheckout()
	ctx := t.Context()
	n := &checkoutProbe{Host: hostexec.NewLocal(), root: t.TempDir()}
	y.steps = placementSteps(hostexec.Map{"desk": n})
	legacy, err := n.RunCommand(
		ctx,
		&wire.CommandWork{Operation: projectCommand, Directory: y.repo, Execution: "inspect"},
	)
	if err != nil || legacy.GetProject().GetCheckoutId() == "" || legacy.Project.Revision != "" {
		t.Error("old controller could agree an unconfigured checkout", legacy, err)
	}
	q := &v1.RunCommandRequest{Argv: []string{"true"}, Schedule: &v1.Schedule{}}
	for _, host := range []string{y.host, "desk"} {
		_, err = y.planSession(ctx, "@run-"+host, "", host, y.repo, q)
		if err == nil || !strings.Contains(err.Error(), "cpus") || n.packed {
			t.Error("expected missing resources before capture", host, err, n.packed)
		}
	}
	if refs := y.git("for-each-ref", "refs/orrery/retained"); refs != "" {
		t.Error("retained a rejected command", refs)
	}
	if dirs, _ := os.ReadDir(filepath.Join(y.root, "commands")); len(dirs) != 0 {
		t.Error("allocated rejected spools", dirs)
	}
	y.write(projectFile, projectTOML)
	y.commitCheckout()
	if err = os.Remove(filepath.Join(y.repo, projectFile)); err != nil {
		t.Fatal(err)
	}
	q.Schedule = &v1.Schedule{Cpus: 1, MemoryMib: 512, Selected: true}
	if _, err = y.planSession(ctx, "@run-selected", "", y.host, y.repo, q); err == nil {
		t.Fatal("selected HEAD dropped committed project configuration")
	}
}

func TestAutomaticHostRecipe(t *testing.T) {
	y := newYard(t)
	y.commitCheckout()
	y.base = y.git("rev-parse", "HEAD")
	y.design("auto", y.base, nil)
	ctx := t.Context()
	plan := func(id string) (*state, error) {
		return y.planSession(ctx, "@run-"+id, "", y.host, y.repo, &v1.RunCommandRequest{
			OperationId: id, Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512, Selected: true},
		})
	}
	bare, err := plan("bare")
	if err != nil || bare.Environment.Version != y.state("auto").Environment.Version {
		t.Fatal("lost discovered host profile", err)
	}
	y.write(projectFile, strings.Replace(projectTOML, `"host"`, `"flake"`, 1))
	y.write("flake.nix", "{}")
	y.write("flake.lock", "original")
	y.commitCheckout()
	if err = os.Remove(filepath.Join(y.repo, projectFile)); err != nil {
		t.Fatal(err)
	}
	if _, err = plan("first"); err == nil {
		t.Error("selected HEAD ignored a missing recipe before first approval")
	}
	y.git("restore", projectFile)
	configured, err := plan("configured")
	if err != nil || configured.Environment.Recipe.Activate != flakeTools {
		t.Fatal("missing flake approval", err)
	}
	if err = os.Remove(filepath.Join(y.repo, projectFile)); err != nil {
		t.Fatal(err)
	}
	if _, err = plan("missing"); err == nil {
		t.Error("selected HEAD dropped committed flake activation")
	}
	y.commitCheckout()
	if _, err = plan("removed"); err == nil {
		t.Error("prior approval fell back to discovered host tools")
	}
}

func TestStandaloneMove(t *testing.T) {
	y := newYard(t)
	y.write(projectFile, projectTOML)
	y.commitCheckout()
	plan := func(id, actor string) (*state, error) {
		return y.planSession(
			t.Context(),
			"@run-"+id,
			actor,
			y.host,
			y.repo,
			&v1.RunCommandRequest{OperationId: id, Argv: []string{"true"}, Schedule: &v1.Schedule{}},
		)
	}
	prior, err := plan("before", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(y.repo, y.repo+"-new"); err != nil {
		t.Fatal(err)
	}
	y.repo += "-new"
	if _, err = plan("unapproved", "talk"); err == nil {
		t.Fatal("reused authority after move")
	}
	next, err := plan("after", "")
	if err != nil {
		t.Fatal(err)
	}
	p := y.sourceProfile(sourceKey(next.Environment))
	if prior.Environment.Version == next.Environment.Version ||
		projectOf(prior.Environment) != projectOf(next.Environment) ||
		p == nil ||
		y.checkScheduledGrant("builder", p) != nil {
		t.Fatal("expected fresh permission for same project", next.Environment)
	}
	if _, err = plan("again", "talk"); err != nil {
		t.Fatal(err)
	}
}

// Recreate both halves of the base approval, before OriginVersion existed.
func (y *yard) legacyApproval(env *v1.ProjectEnvironment) *profile {
	y.t.Helper()
	key := sourceKey(env)
	p := y.sourceProfile(key)
	if p == nil {
		y.t.Fatal("missing approval")
	}
	p.Public.OriginVersion = ""
	if err := persist(profilePath(y.root, p.Public.Version), p); err != nil {
		y.t.Fatal(err)
	}
	if err := persist(profilePath(y.root, key), p.Public); err != nil {
		y.t.Fatal(err)
	}
	y.knownSources = nil
	return p
}

func TestLegacyStandalone(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	y.write(projectFile, projectTOML)
	y.commitCheckout()
	q := &v1.RunCommandRequest{OperationId: "prior", Argv: []string{"true"}, Schedule: &v1.Schedule{}}
	s, err := y.planSession(ctx, "@run-prior", "", y.host, y.repo, q)
	if err != nil {
		t.Fatal(err)
	}
	p := y.legacyApproval(s.Environment)
	o, err := readRecord[order](y.flightDir(s.Attempts[0].Execution), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	s.sessionPlan.Environment = p.Public
	o.Request.Project = p.Source
	o.Request.Budget = p.Source + "/" + s.id
	if err = persist(filepath.Join(y.planDir(s.id), planFile), s.sessionPlan); err != nil {
		t.Fatal(err)
	}
	if err = persist(filepath.Join(y.flightDir(o.Request.ID), orderFile), o); err != nil {
		t.Fatal(err)
	}
	y.Controller = y.restarted()
	again, err := y.planSession(ctx, "@run-next", "talk", y.host, y.repo, &v1.RunCommandRequest{
		OperationId: "next", Argv: q.Argv, Schedule: &v1.Schedule{},
	})
	if err != nil || again.Environment.Version != p.Public.Version {
		t.Error("unchanged submission replaced the queued approval", err)
	}
	if !y.currentProject(o) || y.checkScheduledGrant("builder", p) != nil {
		t.Error("unchanged legacy approval cannot resume")
	}
	h := &v1.FleetHost{Name: y.host, Cpus: 2, MemoryMib: 2048}
	if err = y.changeFleet(
		ctx,
		&v1.FleetRequest{OperationId: "enroll", Action: &v1.FleetRequest_Enroll{Enroll: h}},
	); err != nil {
		t.Fatal(err)
	}
	resumed, err := y.scheduleSession(
		ctx,
		"run-prior",
		"",
		y.host,
		y.repo,
		&v1.RunCommandRequest{OperationId: q.OperationId},
	)
	if err != nil || resumed.Execution != o.Request.ID || resumed.Placement.GetOutcome() != ranHere {
		t.Fatal("failed to resume legacy operation", resumed, err)
	}
	snap := schedulerSnapshot(t, y.Controller)
	if len(snap.Queue) != 1 || snap.Queue[0].Request.Project != projectOf(s.Environment) ||
		snap.Queue[0].Request.Budget != budgetOf(p.Source, s.id) {
		t.Fatal("failed to restore identity and payer", snap.Queue)
	}
	y.git("rm", projectFile)
	y.commitCheckout()
	q.Schedule = &v1.Schedule{Cpus: 1, MemoryMib: 512}
	if _, err = y.planSession(ctx, "@run-bare", "", y.host, y.repo, q); err == nil {
		t.Error("missing legacy recipe fell back to host tools")
	}
	if workspace.CheckoutID(y.repo) != p.Public.CheckoutId {
		t.Fatal("checkout changed")
	}
}

func TestLegacyRemoteProject(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	y.steps = placementSteps(hostexec.Map{"desk": &checkoutProbe{Host: hostexec.NewLocal(), root: t.TempDir()}})
	y.write(projectFile, projectTOML)
	y.commitCheckout()
	id := projectIdentity(ctx, t, y.repo)
	env := &v1.ProjectEnvironment{
		Host:       "desk",
		Repository: y.repo,
		CheckoutId: workspace.CheckoutID(y.repo),
		Recipe:     &v1.ProjectRecipe{Activate: hostTools},
		Version:    "OLD",
	}
	key := sourceKey(env)
	if err := os.MkdirAll(filepath.Join(y.root, "profiles"), dirMode); err != nil {
		t.Fatal(err)
	}
	if err := persist(profilePath(y.root, key), env); err != nil {
		t.Fatal(err)
	}
	y.checkOfflineClone(gitProject("desk", id.CommonId))
}

func (y *yard) checkOfflineClone(remote string) {
	y.t.Helper()
	ctx := y.t.Context()
	online := y.steps
	y.Controller = y.restarted()
	y.steps = placementSteps(hostexec.Map{})
	name := filepath.Base(y.repo)
	clone := filepath.Join(y.t.TempDir(), name)
	y.git("clone", "-q", y.repo, clone)
	remoteThreadRows(y.t, y, store.EngineAdd{ID: "clone", Kind: store.KindEngine, Host: y.host, Dir: clone})
	if err := y.ledger.SetHost(ctx, schedulerBuilder()); err != nil {
		y.t.Fatal(err)
	}
	words := "Exclude " + name + " from builder"
	y.Scheduler = scriptedScheduling(projectAnswer("exclude", name, words))
	reply, err := y.schedulerTurn(ctx, "offline", words, "")
	local := gitProject(y.host, sourceID(filepath.Join(clone, ".git")))
	choice := name + "@" + digestID(local)[:8]
	if err != nil || !strings.Contains(reply, "desk") || !strings.Contains(reply, choice) ||
		len(schedulerSnapshot(y.t, y.Controller).Hosts[0].Owner.Excluded) != 0 {
		y.t.Errorf("offline source allowed an ambiguous exclusion: %q %v", reply, err)
	}
	if id, _ := y.schedulerProjects(ctx).resolve(choice); id != local {
		y.t.Error("cannot select qualified local clone", id)
	}
	y.steps = online
	if got, _ := y.schedulerProjects(ctx).resolve(name + "@" + digestID(remote)[:8]); got != remote {
		y.t.Errorf("legacy rule targets %q, want %q", got, remote)
	}
}

func legacyRetainedProject(t *testing.T) (*yard, *state, string) {
	t.Helper()
	t.Parallel()
	y := newStoreYard(t)
	ctx := t.Context()
	nodes := fleettest.StartHosts(t, fleettest.Options{RunCommand: idleNode}, "desk")
	y.steps = placementSteps(nodes.Hosts)
	y.repo = filepath.Join(nodes.Roots["desk"], "repo")
	y.write(projectFile, projectTOML)
	y.git("init", "-q", "-b", "main")
	y.commitCheckout()
	remoteThreadRows(t, y, store.EngineAdd{ID: "talk", Kind: store.KindEngine, Host: "desk", Dir: y.repo})
	s := y.state("old")
	a := &v1.AgreeRequest{DesignId: s.id, Base: y.git("rev-parse", "HEAD")}
	if err := y.selectCheckout(ctx, s, "talk", a); err != nil {
		t.Fatal(err)
	}
	s.Checkout.OriginVersion = ""
	s.Agreements = []*v1.AgreeRequest{a}
	s.Generation, s.Execution = 1, active
	y.discover(ctx, s)
	if err := y.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	return y, s, gitProject("desk", projectIdentity(ctx, t, y.repo).CommonId)
}

func TestLegacyClosedRemote(t *testing.T) {
	y, s, remote := legacyRetainedProject(t)
	y.edit(s.id, func(s *state) { s.Delivered = &v1.Fulfillment{Explanation: "done"} })
	if !y.state(s.id).rowClosed {
		t.Fatal("Design still open")
	}
	y.checkOfflineClone(remote)
}

func TestLegacyRetainedProject(t *testing.T) {
	y, s, want := legacyRetainedProject(t)
	ctx := t.Context()
	key := sourceKey(s.Environment)
	p := y.sourceProfile(key)
	if p == nil || y.checkScheduledGrant("builder", p) == nil {
		t.Error("unresolved origin permitted transfer")
	}
	if got := y.scheduledProject(key); got != key {
		t.Error("unverified retained copy was eligible", got)
	}
	online := y.steps
	y.Controller = y.restarted()
	y.steps = placementSteps(hostexec.Map{})
	y.recoverSources(ctx)
	y.steps = online
	q := &v1.RunCommandRequest{
		OperationId: "reconnect", Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512},
	}
	plan, err := y.planSession(ctx, "@run-reconnect", "", "desk", y.repo, q)
	if err != nil {
		t.Fatal(err)
	}
	o, err := readRecord[order](y.flightDir(plan.Attempts[0].Execution), orderFile)
	if err != nil || o.Request.Project != want {
		t.Fatal("ordinary submission after reconnect", o, err)
	}
	if err := y.checkScheduledGrant("builder", p); err != nil {
		t.Error("ordinary submission did not restore Design dispatch", err)
	}
	if got := y.scheduledProject(key); got != want {
		t.Error("Design still unresolved before Scheduler conversation", got)
	}
	y.Controller = y.restarted()
	y.steps = placementSteps(hostexec.Map{})
	if got, _ := y.schedulerProjects(ctx).resolve(filepath.Base(y.repo)); got != want {
		t.Error("recovered the wrong Scheduler name", got)
	}
	if got := y.scheduledProject(key); got != want {
		t.Errorf("legacy Design request resolves to %s, want %s", got, want)
	}
	next := y.state("next")
	y.steps = online
	a := s.agreement()
	if err := y.selectCheckout(ctx, next, "talk", a); err != nil {
		t.Fatal(err)
	}
	next.Agreements = []*v1.AgreeRequest{a}
	y.discover(ctx, next)
	if projectOf(next.Environment) != want {
		t.Fatal("reused automatic profile lost original project", next.Environment)
	}
}
