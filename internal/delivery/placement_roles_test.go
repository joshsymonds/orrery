package delivery

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/delivery/workspace"
	"github.com/joshsymonds/vada/internal/enginehost"
	"github.com/joshsymonds/vada/internal/fleettest"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	wire "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/portable"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

func TestPlacementRelay(t *testing.T) {
	srv := httptest.NewServer(enginehost.NewRelayHandler(enginehost.ServeConfig{Delivery: &Controller{}}))
	defer srv.Close()
	client := enginev1connect.NewDeliveryClient(srv.Client(), srv.URL)
	req := connect.NewRequest(&v1.ActRequest{})
	req.Header().Set(protocol.HeaderSession, "forged")
	req.Header().Set("Vada-Verified-Session", "forged")
	_, act := client.Act(t.Context(), req)
	_, inspect := client.Inspect(t.Context(), connect.NewRequest(&v1.InspectRequest{}))
	_, control := client.Control(t.Context(), connect.NewRequest(&v1.ControlRequest{}))
	claim := connect.NewRequest(&v1.ControlRequest{})
	claim.Header().Set(protocol.HeaderSession, "forged")
	claim.Header().Set("Vada-Verified-Session", "forged")
	_, forged := client.Control(t.Context(), claim)
	if connect.CodeOf(act) != connect.CodePermissionDenied || connect.CodeOf(inspect) != connect.CodePermissionDenied ||
		connect.CodeOf(control) != connect.CodeUnimplemented || connect.CodeOf(forged) != connect.CodeUnimplemented {
		t.Fatal(act, inspect, control, forged)
	}
}

type placedSession struct {
	*enginehost.Manager
	step enginehost.StepSession
	stop func()
}

func (p *placedSession) StartStep(_ context.Context, step enginehost.StepSession) error {
	p.step = step
	p.stop()
	return context.Canceled
}

func TestPlacementFleetRoles(t *testing.T) { //nolint:tparallel // The subtests take turns with one fixture.
	f := newCheckFixture(t, "true")
	fleet := fleettest.Start(t, "build")
	f.root = filepath.Join(fleet.Roots["build"], "delivery")
	s := f.state(t)
	s.Invocations = nil
	s.Placement = &v1.DesignPlacement{Host: "build"}
	base := s.agreement().Base
	ch := s.Changes[0]
	ch.Commission.Owned = []string{"file"}
	s.assign(ch, "correction")
	e := s.invocation(ch.Engineer)
	d := s.enqueue(director, "agreement", base, subject(designKind, s.id))
	a := s.enqueue(implementer, "assignment", base, subject(assignmentKind, "task"))
	s.Assignments = []*v1.Assignment{
		{Change: "render", Execution: a.Id, Brief: &v1.Delegate{Id: "task", Owned: []string{"file"}}},
	}
	roles := make([]*v1.Invocation, 0, 11)
	roles = append(roles, e, d, a)
	r := s.Reviews[0]
	r.Plan = &v1.ReviewPlan{}
	for _, stage := range []string{mapping, discovery, materiality, verification, assessment, decision, closure, convergence} {
		r.Stage = stage
		s.task(r, "scope", nil, nil)
		roles = append(roles, s.Invocations[len(s.Invocations)-1])
	}
	for _, i := range roles {
		t.Run(i.Role+"-"+i.Cause, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := new(placedSession)
			f.steps = enginehost.NewSteps(
				enginehost.StepsConfig{Sessions: p, Store: f.db, Hosts: fleet.Hosts, Host: "controller"},
			)
			p.stop = func() { cancel(); f.steps.EndStarts() }
			s.gate.Lock()
			err := f.launch(ctx, s, i)
			s.gate.Unlock()
			if !errors.Is(err, context.Canceled) || p.step.Host != "build" || p.step.Dir != f.roleDir(s, i) ||
				p.step.Files != fleet.Hosts["build"] ||
				p.step.ReadOnly != (i != e && i != a) {
				t.Fatal(err, i.Fault, p.step.Dir, p.step.Host)
			}
			if _, err = os.Stat(filepath.Join(p.step.Dir, ".git")); err != nil {
				t.Fatal(err)
			}
		})
	}
	if fleet.RoundTrips(t, "build") == 0 {
		t.Fatal("no node operations")
	}
	if !t.Failed() {
		f.checkPlacedReturn(t, s, e)
	}
}

func roleGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := hostexec.NewLocal().Git(t.Context(), hostexec.GitCall{Dir: dir, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func (f *checkFixture) checkPlacedReturn(t *testing.T, s *state, e *v1.Invocation) {
	t.Helper()
	ctx := t.Context()
	e.Host = "build"
	e.Workspace = f.roleDir(s, e)
	e.State = running
	if err := os.WriteFile(filepath.Join(e.Workspace, "file"), []byte("corrected"), 0600); err != nil {
		t.Fatal(err)
	}
	roleGit(t, e.Workspace, "add", "file")
	roleGit(
		t,
		e.Workspace,
		"-c",
		"user.name=Example",
		"-c",
		"user.email=test@example.test",
		"commit",
		"-m",
		"correction",
	)
	head := strings.TrimSpace(roleGit(t, e.Workspace, "rev-parse", "HEAD"))
	if err := s.delegate(
		ctx,
		e,
		&v1.Delegate{Id: "extra", Title: "Extra", Brief: "test", Owned: []string{"file"}},
	); err != nil {
		t.Fatal(err)
	}
	s.Reviews[0].Sealed = 1
	if err := s.submit(
		ctx,
		e,
		&v1.Submission{Id: "corrected"},
	); err != nil ||
		s.candidate("corrected").Revision != head {
		t.Fatal("remote submission", err)
	}
	if s.assignment("extra").Brief.Base != head {
		t.Fatal("delegate missed correction")
	}
	if _, err := s.archive(ctx, e, []string{"another"}); !errors.Is(err, workspace.ErrScope) {
		t.Fatalf("lost scope refusal %v", err)
	}
	if err := os.WriteFile(filepath.Join(e.Workspace, "scratch"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	row := store.StepRow{End: "stopped", Host: "build"}
	if err := s.recordReturn(ctx, e, row); err != nil {
		t.Fatal(err)
	}
	f.end(ctx, s, e, row)
	if !e.Uncommitted || e.Revision != head || s.Changes[0].Revision != head || len(e.Paths) != 1 {
		t.Fatal(e)
	}
	repo := s.agreement().Repository
	if roleGit(t, repo, "show", "refs/vada/retained/"+head+":file") != "corrected" ||
		strings.TrimSpace(roleGit(t, repo, "rev-parse", "HEAD")) != e.Base {
		t.Fatal("controller checkout changed or commit lost")
	}
	f.releaseWorkspace(ctx, s, e)
	if _, err := os.Stat(filepath.Join(e.Workspace, "scratch")); err != nil {
		t.Fatal("discarded scratch")
	}
}

type checkoutNode struct {
	hostexec.Host
	failure error
}

func (n *checkoutNode) RunCommand(ctx context.Context, q *wire.CommandWork) (*wire.CommandAnswer, error) {
	if n.failure != nil {
		return nil, n.failure
	}
	return NodeCommand(ctx, filepath.Dir(q.Directory), "", q)
}

func (f *checkFixture) checkoutNode() *checkoutNode {
	node := &checkoutNode{Host: hostexec.NewLocal()}
	f.steps = placementSteps(hostexec.Map{"build": node})
	return node
}

func TestPlacementPreparedReviewer(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	ctx := t.Context()
	f.checkoutNode()
	s.Placement = &v1.DesignPlacement{Host: "build"}
	f.discover(ctx, s)
	i := s.enqueue(reviewer, closure, s.agreement().Base, subject(candidateKind, "fixed"))
	i.EnvironmentVersion = s.Environment.Version
	attempt := &v1.CommandAttempt{
		Origin:    prepareRole,
		Execution: "placed",
		Host:      "build",
		Actor:     i.Id,
		Ended:     1,
		Status:    &v1.ExecutionStatus{Phase: passed},
		Manifest:  &v1.InputManifest{Environment: i.EnvironmentVersion, Revision: i.Base},
	}
	s.Attempts = append(s.Attempts, attempt)
	dir := f.preparedDir(attempt)
	if err := portable.Copy(
		ctx,
		localSource(s.agreement().Repository),
		localSource(dir+"-source"),
		i.Base,
	); err != nil {
		t.Fatal(err)
	}
	if err := workspace.Checkout(ctx, dir+"-source", dir, i.Base); err != nil {
		t.Fatal(err)
	}
	// Pre-upgrade preparations have no creation record.
	roleGit(t, s.agreement().Repository, "tag", "late", i.Base)
	start := enginehost.StepStart{Host: "build", ReadOnly: true}
	if err := f.placeRole(ctx, s, i, &start); err != nil || start.PreparedWorktree != dir {
		t.Fatal(err, start)
	}
	f.checkUnmappedHandoff(t, dir)
	i.State = ended
	i.Workspace = dir
	i.Host = "build"
	a := &v1.CommandAttempt{Origin: workspaceCapture, Actor: i.Id, Host: "build"}
	s.Attempts = append(s.Attempts, a)
	f.releaseWorkspace(ctx, s, i)
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("removed active capture")
	}
	a.Ended = 2
	f.releaseWorkspace(ctx, s, i)
	for _, path := range []string{dir, dir + "-source"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("left %s: %v", path, err)
		}
	}
}

func TestPlacementPreparedCorrectionTags(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	ctx := t.Context()
	node := f.checkoutNode()
	s.Placement = &v1.DesignPlacement{Host: "build"}
	f.discover(ctx, s)
	repo, base := s.agreement().Repository, s.agreement().Base
	roleGit(t, repo, "tag", "stable", base)
	roleGit(t, repo, "commit", "--allow-empty", "-qm", "reviewed")
	k := s.Candidates[0]
	k.Revision = strings.TrimSpace(roleGit(t, repo, "rev-parse", "HEAD"))
	roleGit(t, repo, "commit", "--allow-empty", "-qm", "pending return")
	roleGit(t, repo, "tag", "later")
	e := s.Invocations[0]
	e.Generation, e.State, e.Status = s.Generation, ended, ready
	e.Revision = strings.TrimSpace(roleGit(t, repo, "rev-parse", "HEAD"))
	ch := s.Changes[0]
	s.correctionBase(ch, k)
	if err := f.replaceEngineer(ctx, s, ch.Commission.Id); err != nil {
		t.Fatal(err)
	}
	i := s.invocation(ch.Engineer)
	i.EnvironmentVersion = s.Environment.Version
	a := &v1.CommandAttempt{
		Origin: prepareRole, Execution: "replacement", Host: "build", Actor: i.Id,
		Manifest: &v1.InputManifest{Environment: i.EnvironmentVersion, Revision: i.Base},
	}
	p, err := f.approvedProfile(i.EnvironmentVersion)
	if err != nil {
		t.Fatal(err)
	}
	j := &job{Repo: repo, Dir: f.preparedDir(a), Attempt: a, Prepare: true, Profile: p}
	if err := f.transfer(ctx, j, commandTarget{Host: node}, ""); err != nil {
		t.Fatal(err)
	}
	if err := j.checkoutProject(ctx, nil, &receipt{Manifest: a.Manifest}); err != nil {
		t.Fatal(err)
	}
	a.Ended, a.Status = 1, &v1.ExecutionStatus{Phase: passed}
	s.Attempts = append(s.Attempts, a)

	// Tags can arrive at the controller after preparation, before the handoff.
	roleGit(t, repo, "tag", "-am", "Release notes", "release/one", base)
	roleGit(t, repo, "tag", "candidate", k.Revision)
	roleGit(t, repo, "pack-refs", "--all")
	start := enginehost.StepStart{Host: "build"}
	if err := f.placeRole(ctx, s, i, &start); err != nil {
		t.Fatal(err)
	}
	dir := start.Workspace
	f.checkRoleMapping(t, dir)
	if roleGit(t, dir, "rev-parse", "HEAD", e.Revision+"^{commit}") != k.Revision+"\n"+e.Revision+"\n" {
		t.Fatal("lost the reviewed base or the pending return")
	}
	if got := roleGit(t, dir, "tag", "--sort=refname"); got != "candidate\nrelease/one\nstable\n" {
		t.Fatalf("replacement Engineer tags = %q", got)
	}
	// A new, clean registration shares the source refs. Reject it before
	// adding another tag, then restore the prepared one for the conflict case.
	source := dir + "-source"
	roleGit(t, source, "worktree", "move", dir, dir+"-old")
	roleGit(t, source, "worktree", "add", "--detach", dir, i.Base)
	roleGit(t, repo, "tag", "after-swap", i.Base)
	if err := f.placeRole(ctx, s, i, &start); err == nil || roleGit(t, source, "tag", "-l", "after-swap") != "" {
		t.Fatal("accepted or refreshed a new registration", err)
	}
	roleGit(t, source, "worktree", "remove", dir)
	roleGit(t, source, "worktree", "move", dir+"-old", dir)
	ref := "refs/tags/release/one"
	if roleGit(t, dir, "rev-parse", ref, "candidate") != roleGit(t, repo, "rev-parse", ref, "candidate") {
		t.Fatal("changed tag object or lightweight target")
	}
	roleGit(t, dir, "update-ref", ref, base)
	if err := f.placeRole(ctx, s, i, &start); err == nil || roleGit(t, dir, "rev-parse", ref) != base+"\n" {
		t.Fatal("accepted or overwrote a different tag object with the same peeled commit")
	}
}

func (f *checkFixture) checkRoleMapping(t *testing.T, dir string) string {
	t.Helper()
	id, err := identifyCheckout(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	name := "mapped-" + checkoutVersion("build", id)
	if !exists(filepath.Join(f.root, "profiles"), name) {
		t.Fatal("missing checkout mapping after tag handoff")
	}
	return name
}

func (f *checkFixture) checkUnmappedHandoff(t *testing.T, dir string) {
	t.Helper()
	id, err := identifyCheckout(t.Context(), dir)
	if err != nil || exists(filepath.Join(f.root, "profiles"), "mapped-"+checkoutVersion("build", id)) ||
		roleGit(t, dir, "tag", "-l", "late") != "late\n" {
		t.Fatal("legacy handoff should refresh tags without a mapping", err)
	}
}

func TestPlacementExistingReview(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	ctx := t.Context()
	node := f.checkoutNode()
	s.Placement = &v1.DesignPlacement{Host: "build"}
	f.discover(ctx, s)
	i := s.enqueue(reviewer, discovery, s.agreement().Base, subject(candidateKind, "fixed"))
	dir := f.snapshotDir(s, i)
	repo := s.agreement().Repository
	if err := portable.Copy(ctx, localSource(repo), localSource(dir), i.Base); err != nil {
		t.Fatal(err)
	}
	roleGit(t, repo, "tag", "late", i.Base)
	start := enginehost.StepStart{Host: "build", ReadOnly: true}
	if err := f.placeRole(ctx, s, i, &start); err != nil || start.Workspace != dir {
		t.Fatal(err, start)
	}
	f.checkUnmappedHandoff(t, dir)
	// A node that predates CHECKOUT must still run the original checks.
	node.failure = errors.New("node command: unknown command operation")
	f.checkDirtySnapshot(t, s, i, dir)
	roleGit(t, repo, "tag", "legacy-retry", i.Base)
	start = enginehost.StepStart{Host: "build", ReadOnly: true}
	if err := f.placeRole(ctx, s, i, &start); err != nil || start.Workspace != dir {
		t.Fatal(err, start)
	}
	f.checkUnmappedHandoff(t, dir)
	if roleGit(t, dir, "rev-parse", "refs/tags/legacy-retry") != i.Base+"\n" {
		t.Fatal("legacy handoff missed the new tag")
	}
}

func (f *checkFixture) checkDirtySnapshot(t *testing.T, s *state, i *v1.Invocation, dir string) {
	t.Helper()
	scratch := filepath.Join(dir, "scratch")
	if err := os.WriteFile(scratch, []byte("local work"), 0600); err != nil {
		t.Fatal(err)
	}
	err := f.placeRole(t.Context(), s, i, &enginehost.StepStart{Host: "build", ReadOnly: true})
	if err == nil || !strings.Contains(err.Error(), "changed source checkout") {
		t.Fatal("expected rejection of dirty snapshot", err)
	}
	if err := os.Remove(scratch); err != nil {
		t.Fatal(err)
	}
}

func TestPlacementSharedReview(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	ctx := t.Context()
	node := f.checkoutNode()
	s.Placement = &v1.DesignPlacement{Host: "build"}
	f.discover(ctx, s)
	base := s.agreement().Base
	roleGit(t, s.agreement().Repository, "tag", "v1", base)
	place := func(stage string) *v1.Invocation {
		t.Helper()
		r := s.Reviews[0]
		r.Stage = stage
		s.task(r, "scope", nil, nil)
		i := s.Invocations[len(s.Invocations)-1]
		start := enginehost.StepStart{Host: "build", ReadOnly: true}
		if err := f.placeRole(ctx, s, i, &start); err != nil {
			t.Fatal(err)
		}
		i.Host, i.Workspace, i.State = start.Host, start.PreparedWorktree, running
		return i
	}
	first := place(discovery)
	f.checkDirtySnapshot(t, s, first, first.Workspace)
	// A clean copy at the same HEAD must not receive tags meant for the tracked reader.
	dir := first.Workspace
	if err := os.Rename(dir, dir+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := portable.Copy(ctx, localSource(s.agreement().Repository), localSource(dir), base); err != nil {
		t.Fatal(err)
	}
	roleGit(t, s.agreement().Repository, "tag", "-am", "release", "v2", base)
	node.failure = errors.New("checkout changed during capture")
	if err := f.placeRole(ctx, s, first, &enginehost.StepStart{Host: "build", ReadOnly: true}); err == nil {
		t.Error("ignored checkout failure")
	}
	node.failure = nil
	err := f.placeRole(ctx, s, first, &enginehost.StepStart{Host: "build", ReadOnly: true})
	if err == nil || !strings.Contains(err.Error(), "identity changed during placement") {
		t.Fatal("expected rejection of replacement snapshot", err)
	}
	if got := roleGit(t, dir, "tag"); got != "v1\n" {
		t.Fatalf("refreshed a replacement snapshot: %q", got)
	}
	if err := discardSource(ctx, localSource(dir), base); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+"-original", dir); err != nil {
		t.Fatal(err)
	}
	second := place(discovery)
	mapping := f.checkRoleMapping(t, second.Workspace)
	if roleGit(t, second.Workspace, "tag", "--merged", "HEAD", "--sort=refname") != "v1\nv2\n" {
		t.Fatal("reused a snapshot missing a reachable tag")
	}
	if first.Workspace != second.Workspace {
		t.Fatalf("duplicated snapshot %s and %s", first.Workspace, second.Workspace)
	}
	if _, err := os.Stat(first.Workspace + "-source"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("static reader has a second source tree")
	}
	if strings.TrimSpace(roleGit(t, first.Workspace, "rev-parse", "v1")) != base {
		t.Fatal("missing original tag")
	}
	other := v1.Invocation{Role: reviewer, Host: "another", Base: base}
	if f.roleDir(s, &other) == first.Workspace {
		t.Fatal("shared across hosts")
	}
	other.Host, other.Base = first.Host, strings.Repeat("a", len(base))
	if f.roleDir(s, &other) == first.Workspace || place(experiment).Workspace == first.Workspace {
		t.Fatal("shared across revisions or with experimental execution")
	}
	// Only the durable step row tells the recovering controller about its peer.
	add := store.StepAdd{ID: second.Id, Host: second.Host, Agent: second.Profile, Prompt: "inspect", Revision: base,
		Workspace: second.Workspace, Worktree: second.Workspace, ReadOnly: true}
	if err := f.db.ApplyEngine(ctx, []store.EngineOp{add}, f.now()); err != nil {
		t.Fatal(err)
	}
	recovered := f.state(t)
	first.State = ended
	f.releaseWorkspace(ctx, recovered, first)
	if _, err := os.Stat(second.Workspace); err != nil {
		t.Fatal("removed peer checkout", err)
	}
	if err := f.db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.StepEnd{ID: second.Id, End: "stopped"}},
		f.now(),
	); err != nil {
		t.Fatal(err)
	}
	second.State = ended
	f.releaseWorkspace(ctx, recovered, second)
	if _, err := os.Stat(second.Workspace); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("last reader left checkout", err)
	}
	if exists(filepath.Join(f.root, "profiles"), mapping) ||
		exists(filepath.Join(f.root, "profiles"), filepath.Base(f.roleRecord("build", dir))) {
		t.Error("left tracking records after the last reader")
	}

	// A versionless first reader must still establish the copy identity.
	env := s.Environment
	s.Environment = nil
	first = place(discovery)
	s.Environment = env
	var tracked copiedRole
	if err := readPrivate(f.roleRecord("build", first.Workspace), &tracked); err != nil ||
		tracked.Common == "" || tracked.Admin != tracked.Common || tracked.Source != "" {
		t.Fatal("expected copy identity without scheduling authority", tracked, err)
	}
	if place(discovery).Workspace != first.Workspace {
		t.Fatal("did not join versionless reader")
	}
	id := projectIdentity(ctx, t, first.Workspace)
	if exists(filepath.Join(f.root, "profiles"), "mapped-"+checkoutVersion("build", id)) {
		t.Fatal("joining reader granted scheduling authority to a versionless copy")
	}
}

func TestPlacementTagCleanup(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	ctx := t.Context()
	repo, base := s.agreement().Repository, s.agreement().Base
	roleGit(t, repo, "-c", "user.name=Example", "-c", "user.email=a@example.org", "tag", "-am", "release", "v1", base)
	dir := filepath.Join(f.root, "writer")
	src := localSource(dir + "-source")
	if err := copyRole(ctx, src, repo, dir, base, roleTracking{}); err != nil {
		t.Fatal(err)
	}
	original := strings.TrimSpace(roleGit(t, src.Dir, "rev-parse", "v1"))
	roleGit(t, src.Dir, "worktree", "remove", dir)
	roleGit(t, src.Dir, "tag", "-f", "v1", base)
	if discardSource(ctx, src, base) == nil {
		t.Fatal("removed modified tag")
	}
	roleGit(t, src.Dir, "update-ref", "refs/tags/v1", original)
	roleGit(t, src.Dir, "tag", "extra", base)
	if discardSource(ctx, src, base) == nil {
		t.Fatal("removed additional tag")
	}
	roleGit(t, src.Dir, "tag", "-d", "extra")
	if err := discardSource(ctx, src, base); err != nil {
		t.Fatalf("original tags prevented cleanup: %v", err)
	}
}
