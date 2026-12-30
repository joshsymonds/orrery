package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/workspace"
	"github.com/joshsymonds/vada/internal/enginehost"
	"github.com/joshsymonds/vada/internal/fleettest"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	wire "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/store"
)

const projectTOML = `[environment]
activate = "host"
[scheduling]
hosts = ["builder"]
cpus = 2
memory_mib = 1024
`

func TestRemoteProjectScheduling(t *testing.T) {
	t.Parallel()
	y := newStoreYard(t)
	nodes := fleettest.StartWith(t, fleettest.Options{RunCommand: idleNode}, "desk", "builder")
	y.repo = nodes.Roots["desk"]
	y.git("init", "-q", "-b", "main")
	y.write("notes", "original")
	ctx := t.Context()
	y.write(".vada.toml", projectTOML)
	y.git("add", ".")
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qm", "project")
	y.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: y.host, Hosts: nodes.Hosts})
	h := &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192}
	if err := y.changeFleet(
		ctx,
		&v1.FleetRequest{OperationId: "enroll", Action: &v1.FleetRequest_Enroll{Enroll: h}},
	); err != nil {
		t.Fatal(err)
	}
	const words = "Use Scheduling for this project's tests."
	if err := y.db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "talk", Kind: store.KindEngine, Host: "desk", Dir: y.repo},
		store.EnginePrompt{
			ID:            "talk",
			PromptID:      "ask",
			Text:          words,
			OwnerVerified: true,
			Sender:        store.PromptSenderOwner,
		},
	}, y.now()); err != nil {
		t.Fatal(err)
	}
	q := &v1.RunCommandRequest{
		OperationId: "check",
		Schedule:    &v1.Schedule{},
		Argv:        []string{"git", "rev-parse", "HEAD"},
	}
	run := func() (*v1.RunCommandResponse, error) { return y.runCommand(ctx, "talk", "desk", y.repo, q) }
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "ownerInstruction") {
		t.Fatalf("first use: %v", err)
	}
	q.OwnerInstruction = "unverified"
	if _, err := run(); err == nil {
		t.Fatal("accepted fabricated owner message")
	}
	q.OwnerInstruction = words
	y.write("notes", "dirty")
	if _, err := run(); err == nil {
		t.Fatal("accepted undeclared edit")
	}
	y.write("notes", "original")
	q.OwnerInstruction = ""
	if _, err := run(); err == nil {
		t.Fatal("a failed snapshot granted permission")
	}
	q.OwnerInstruction = words
	var registrations atomic.Int32
	y.CommandPending = func(_ context.Context, actor, operation string) error {
		if actor != "talk" || operation != "third" {
			t.Errorf("unexpected command wake for %s/%s", actor, operation)
		}
		registrations.Add(1)
		return nil
	}
	worker, stop := context.WithCancel(ctx)
	y.Start(worker)
	t.Cleanup(func() { stop(); y.Wait() })
	q.Await = true
	got, err := run()
	if err != nil || got.Phase != passed || got.Host != "builder" || got.Output != y.git("rev-parse", "HEAD")+"\n" {
		t.Fatalf("first command %v: %v", got, err)
	}
	order, err := readRecord[order](y.flightDir(got.Execution), orderFile)
	if err != nil || order.Schedule.Cpus != 2 || order.Schedule.MemoryMib != 1024 {
		t.Fatalf("project defaults %v: %v", order, err)
	}
	again, err := run()
	if err != nil || again.Execution != got.Execution {
		t.Fatalf("replay %v: %v", again, err)
	}
	other := t.TempDir()
	y.git("worktree", "add", "--detach", other, "HEAD")
	q.OperationId = "elsewhere"
	if _, err = y.runCommand(
		ctx,
		"talk",
		"desk",
		other,
		q,
	); err == nil ||
		!strings.Contains(err.Error(), "fresh owner") {
		t.Fatalf("used the same instruction in another checkout: %v", err)
	}
	q.OwnerInstruction = ""
	q.OperationId = "second"
	q.Schedule = &v1.Schedule{Cpus: 1, MemoryMib: 512}
	if next, failure := run(); failure != nil || next.Phase != passed {
		t.Fatalf("later command %v: %v", next, failure)
	}
	if ids, failure := y.db.OpenDeliveryIDs(ctx); failure != nil || len(ids) != 0 {
		t.Fatalf("unexpected Design %v: %v", ids, failure)
	}
	y.write(".vada.toml", strings.Replace(projectTOML, `"builder"`, `"builder","desk"`, 1))
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qam", "more hosts")
	q.OperationId = "third"
	if _, err = run(); err == nil {
		t.Fatal("checkout expanded its own grant")
	}
	q.OwnerInstruction = words
	if _, err = run(); err == nil {
		t.Fatal("previous decision authorized expansion")
	}
	const expansion = "Schedule on desk too."
	if err = y.db.ApplyEngine(ctx, []store.EngineOp{store.EnginePrompt{
		ID: "talk", PromptID: "expand", Text: expansion, OwnerVerified: true, Sender: store.PromptSenderOwner,
	}}, y.now()); err != nil {
		t.Fatal(err)
	}
	q.OwnerInstruction = expansion
	q.Host = "builder"
	q.Schedule = &v1.Schedule{}
	q.Await = false
	if n := registrations.Load(); n != 0 {
		t.Fatalf("got %d wake registrations before async submission, want 0", n)
	}
	if _, failure := run(); failure != nil {
		t.Fatal(failure)
	}
	if n := registrations.Load(); n != 1 {
		t.Fatalf("got %d wake registrations on async return, want 1", n)
	}
	q.Await = true
	if next, failure := run(); failure != nil || next.Phase != passed {
		t.Fatalf("authorized expansion %v: %v", next, failure)
	}
	if n := registrations.Load(); n != 1 {
		t.Fatalf("got %d wake registrations after awaited replay, want 1", n)
	}
	if !exists(y.planDir(sessionCommandID("talk", "third")), registeredFile) {
		t.Fatal("missing async command wake after replay with project defaults")
	}
	if y.currentProject(order) {
		t.Fatal("superseded grant still current")
	}
}

func TestRemoteProjectShipping(t *testing.T) {
	t.Parallel()
	y := newStoreYard(t)
	nodes := fleettest.StartWith(t, fleettest.Options{RunCommand: idleNode}, "desk")
	y.repo = nodes.Roots["desk"]
	y.git("init", "-q", "-b", "main")
	y.write("notes", "original")
	ctx := t.Context()
	y.write(projectFile, projectTOML)
	y.write(policyFile, `{"limit":2,"base":"refs/remotes/release/main"}`)
	y.git("add", ".")
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qm", "project")
	y.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: y.host, Hosts: nodes.Hosts})
	const words = "Start the change for this project and deliver to the online services."
	if err := y.db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "talk", Kind: store.KindEngine, Host: "desk", Dir: y.repo},
		store.EnginePrompt{
			ID:            "talk",
			PromptID:      "ask",
			Text:          words,
			OwnerVerified: true,
			Sender:        store.PromptSenderOwner,
		},
	}, y.now()); err != nil {
		t.Fatal(err)
	}
	base := y.git("rev-parse", "HEAD")
	y.git("update-ref", "refs/remotes/release/main", base)
	start := func(id, revision string) error {
		m := &v1.DesignSubmission{
			DesignId:         id,
			OperationId:      "start",
			Repository:       ".",
			Base:             revision,
			OwnerInstruction: words,
			Decision:         startDecision,
			Publication:      publicationRequired,
			Audience:         "online services",
			Intent:           "Deliver the change",
			Blueprints:       []*v1.Blueprint{{Id: "list", Expected: "show the list"}},
		}
		if id == "refused" {
			m.Blueprints = nil
		}
		if id == "first" && revision != base {
			m.ExpectedGeneration = 1
			m.OperationId = "amend"
		}
		out := new(v1.DesignReceipt)
		return y.Controller.write(ctx, "talk", m, out, func(s *state) error { return y.submit(ctx, s, "talk", m, out) })
	}
	q := &v1.RunCommandRequest{
		OperationId:      "pending",
		Argv:             []string{"true"},
		Schedule:         &v1.Schedule{},
		OwnerInstruction: words,
	}
	plan, failure := y.planSession(ctx, "@run-pending", "talk", "desk", y.repo, q)
	if failure != nil {
		t.Fatal(failure)
	}
	order, failure := readRecord[order](y.flightDir(plan.Attempts[0].Execution), orderFile)
	if failure != nil || !y.currentProject(order) {
		t.Fatalf("initial grant: %v", failure)
	}
	if err := start("first", base); err != nil {
		t.Fatal(err)
	}
	s := y.state("first")
	repo := s.agreement().Repository
	if repo == y.repo || s.Environment.GetVersion() == "" || !s.delegated() ||
		len(s.Environment.Recipe.GetScheduling().GetHosts()) != 1 {
		t.Fatalf("unexpected configuration %v %v", s.agreement(), s.Environment)
	}
	policy, err := readPolicy(ctx, repo, base)
	if err != nil || policy == nil || policy.Limit != 2 || policy.base() != base {
		t.Fatalf("missing policy %v %v", policy, err)
	}
	report := func(id string) {
		data, failure := proto.Marshal(
			&wire.Heartbeat{Checkouts: map[string]string{y.repo: y.repo}, CheckoutIds: map[string]string{y.repo: id}},
		)
		if failure != nil {
			t.Fatal(failure)
		}
		if failure = y.db.SaveHostReport(ctx, "desk", y.now(), data); failure != nil {
			t.Fatal(failure)
		}
	}
	report(workspace.CheckoutID(y.repo))
	d, err := y.directory(ctx)
	if err != nil || d.resolve(y.location("desk", y.repo)) != localProject(repo) {
		t.Fatalf("missing Shipper mapping %v %v", d, err)
	}
	report("replacement")
	d, err = y.directory(ctx)
	if err != nil || d.resolve(y.location("desk", y.repo)) == localProject(repo) {
		t.Fatal("replacement inherited the old Shipper")
	}
	y.write("notes", "later")
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qam", "update")
	if err = start("first", base); err != nil {
		t.Fatal(err)
	}
	if err = start("second", y.git("rev-parse", "HEAD")); err != nil {
		t.Fatal(err)
	}
	if next := y.state(
		"second",
	); next.agreement().Repository != repo ||
		next.Environment.Version != s.Environment.Version {
		t.Fatal("lost the project across Designs")
	}
	y.write(projectFile, strings.Replace(projectTOML, "builder", "desk", 1))
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qam", "change hosts")
	y.git("update-ref", "refs/remotes/release/main", "HEAD")
	head := y.git("rev-parse", "HEAD")
	if err = start("refused", head); err == nil {
		t.Fatal("missing Blueprints accepted")
	}
	if policy, err = readPolicy(ctx, repo, base); err != nil || policy.base() != base {
		t.Fatalf("refusal changed the branch: %v %v", policy, err)
	}
	if err = y.db.ApplyEngine(
		ctx,
		[]store.EngineOp{
			store.EnginePrompt{
				ID:            "talk",
				PromptID:      "amend",
				Text:          words,
				OwnerVerified: true,
				Sender:        store.PromptSenderOwner,
			},
		},
		y.now(),
	); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(repo, ".git", "refs", "remotes", "release", "main.lock")
	if err = os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var changes int
	y.DesignChanged = func() { changes++ }
	if err = start("first", head); !errors.Is(err, store.ErrCommitUnknown) {
		t.Fatalf("locked publication was not recoverable: %v", err)
	}
	if err = os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err = start("first", head); err != nil {
		t.Fatal(err)
	}
	if changes != 1 {
		t.Fatalf("committed amendment and branch recovery signaled %d Design changes", changes)
	}
	if env := y.state("first").Environment; env.Recipe.Scheduling.Hosts[0].Host != "desk" {
		t.Fatalf("amendment retained old environment %v", env)
	}
	if err = start("third", head); err != nil {
		t.Fatal(err)
	}
	next := y.state("third")
	if hosts := next.Environment.Recipe.GetScheduling().GetHosts(); len(hosts) != 1 || hosts[0].Host != "desk" {
		t.Fatalf("obsolete automatic grants: %v", hosts)
	}
	if policy, err = readPolicy(ctx, repo, head); err != nil || policy.base() != head {
		t.Fatalf("stale branch: %v %v", policy, err)
	}
	if order.Request.Project != projectOf(next.Environment) || order.Request.Project == policyKey(order.Request) {
		t.Fatal("retaining the checkout changed placement policy or merged spending accounts")
	}
	if name := y.schedulerProjects(ctx)[order.Request.Project].name; name != filepath.Base(y.repo) {
		t.Errorf("Scheduler lost the original project name after retention: %q", name)
	}
	pending := y.sourceProfile(policyKey(order.Request))
	const worker = "new-worker"
	if err = y.checkScheduledGrant(worker, pending); err != nil {
		t.Fatal(err)
	}
	if err = y.configure(ctx, next, &v1.ProjectRecipe{Activate: hostTools}, ""); err != nil {
		t.Fatal(err)
	}
	if err = y.save(ctx, next); err != nil {
		t.Fatal(err)
	}
	if y.currentProject(order) {
		t.Fatal("prior automatic grant survived an explicit policy")
	}
	if err = y.checkScheduledGrant(worker, pending); err == nil {
		t.Fatal("transfer still permitted after revocation")
	}
	y.write(projectFile, "invalid")
	y.commitCheckout()
	q.Schedule = &v1.Schedule{Cpus: 1, MemoryMib: 512}
	env, _, err := y.sessionProject(ctx, "talk", "desk", y.repo, q)
	if err != nil || env.Version != next.Environment.Version || env.CheckoutId != "" {
		t.Fatalf("explicit empty policy fell back to project file: %v %v", env, err)
	}
	if err = os.Remove(profilePath(y.root, sourceKey(next.Environment))); err != nil {
		t.Fatal(err)
	}
	if y.currentProject(order) || y.checkScheduledGrant(worker, pending) == nil {
		t.Fatal("losing the explicit approval revived a superseded order")
	}
	if _, _, err = y.sessionProject(ctx, "", "desk", y.repo, q); err == nil {
		t.Fatal("missing retained approval silently reverted to the checkout recipe")
	}
}

func TestLocalProjectFlake(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	commit := func() {
		y.git("add", ".")
		y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qm", "project")
	}
	config := strings.Replace(projectTOML, `"host"`, "\"flake\"\nshell = \"default\"", 1)
	y.write(projectFile, config)
	y.write("flake.nix", "{}")
	commit()
	if _, err := nodeProject(ctx, y.repo); err == nil || !strings.Contains(err.Error(), "flake.lock") {
		t.Fatalf("missing lock: %v", err)
	}
	y.write("flake.lock", "original")
	commit()
	use := func(actor string) (*v1.ProjectEnvironment, error) {
		env, _, err := y.sessionProject(
			ctx,
			actor,
			y.host,
			y.repo,
			&v1.RunCommandRequest{Schedule: &v1.Schedule{}},
		)
		return env, err
	}
	plan, err := y.planSession(ctx, "@run-local", "", y.host, y.repo, &v1.RunCommandRequest{
		OperationId: "local", Argv: []string{"true"}, Schedule: &v1.Schedule{},
	})
	if err != nil {
		t.Fatal(err)
	}
	env := plan.Environment
	if env.Recipe.Shell != "default" || env.Provenance != ownerCommand {
		t.Fatalf("direct owner request: %v %v", env, err)
	}
	if verifyCheckout(ctx, y.repo, "another") == nil || verifyCheckout(ctx, y.repo, env.CheckoutId) != nil {
		t.Fatal("checkout identity mismatch")
	}
	y.write(projectFile, strings.Replace(config, "1024", "2048", 1))
	if _, err = nodeProject(ctx, y.repo); err == nil {
		t.Fatal("accepted uncommitted configuration")
	}
	commit()
	if next, failure := use("talk"); failure != nil || next.Version != env.Version {
		t.Fatalf("resource change: %v %v", next, failure)
	}
	y.write("flake.lock", "changed")
	commit()
	if _, err = use("talk"); err == nil {
		t.Fatal("trusted a different flake lock")
	}
}

func TestInvalidProjectSettings(t *testing.T) {
	t.Parallel()
	for _, data := range []string{
		projectTOML + "budget_micros = 123",
		strings.Replace(projectTOML, "1024", "0", 1),
		strings.Replace(projectTOML, `"builder"`, "", 1),
		strings.Replace(projectTOML, `"builder"`, `"builder","builder"`, 1),
	} {
		if _, err := parseProject(data); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
}

func TestExistingProjectSchedule(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	s := f.state(t)
	policy := &v1.SchedulingPolicy{BudgetMicros: new(int64(1000)), Hosts: []*v1.HostGrant{{Host: "existing"}}}
	if err := f.configure(ctx, s, &v1.ProjectRecipe{Activate: hostTools, Scheduling: policy}, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	f.shell(t, "echo invalid > .vada.toml")
	q := &v1.RunCommandRequest{
		OperationId: "pin",
		Argv:        []string{"true"},
		Host:        "builder",
		Schedule:    &v1.Schedule{Cpus: 1, MemoryMib: 512, Selected: true},
	}
	plan, err := f.planSession(ctx, "@run-pin", "talk", f.host, f.repo, q)
	if err != nil {
		t.Fatal(err)
	}
	o, err := readRecord[order](f.flightDir(plan.Attempts[0].Execution), orderFile)
	if err != nil || len(o.Request.Hosts) != 1 || o.Request.Hosts[0] != "builder" ||
		o.Request.Budget != budgetOf(
			sourceKey(s.Environment),
			plan.id,
		) || !proto.Equal(plan.Environment, s.Environment) ||
		plan.Environment.Recipe.Scheduling.GetBudgetMicros() != 1000 {
		t.Fatal("unlisted host pin changed explicit profile or budget", o, err)
	}
}

func TestLocalProjectReplacement(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	remoteThreadRows(t, y, store.EngineAdd{ID: "talk", Kind: store.KindEngine, Host: y.host, Dir: y.repo})
	prepare := func(id, data string) *state {
		y.write(projectFile, data)
		y.git("add", ".")
		y.git(
			"-c",
			"user.name=Example",
			"-c",
			"user.email=a@example.test",
			"commit",
			"--allow-empty",
			"-qm",
			"configure",
		)
		s := y.state(id)
		a := &v1.AgreeRequest{DesignId: id, Base: y.git("rev-parse", "HEAD")}
		if err := y.selectCheckout(t.Context(), s, "talk", a); err != nil {
			t.Fatal(err)
		}
		s.Agreements = []*v1.AgreeRequest{a}
		s.Generation, s.Execution = 1, active
		y.discover(t.Context(), s)
		return s
	}
	// A prior plain Design installed only the automatic host default.
	y.commitCheckout()
	y.base = y.git("rev-parse", "HEAD")
	y.design("plain", y.base, nil)
	first := prepare("one", projectTOML)
	if len(first.Environment.GetRecipe().GetScheduling().GetHosts()) == 0 {
		t.Fatal("host default masked scheduling from the agreed .vada.toml")
	}
	concurrent := prepare("two", strings.Replace(projectTOML, "builder", "other", 1))
	if err := y.save(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := y.save(ctx, concurrent); err == nil {
		t.Fatal("concurrent agreement inherited another base's policy")
	}
	reused := prepare("reused", projectTOML)
	if reused.observedSource == nil {
		t.Fatal("missing automatic profile read")
	}
	y.write("project.env", "APP_MODE=fixture\n")
	recipe := &v1.ProjectRecipe{
		Activate: hostTools,
		Files:    []*v1.ProjectFile{{Source: "project.env", Names: []string{"APP_MODE"}}},
	}
	if err := y.configure(ctx, first, recipe, ""); err != nil {
		t.Fatal(err)
	}
	if first.Environment.Recipe.ApprovedRevision != y.git("rev-parse", "HEAD") ||
		first.publishProfile.Values["APP_MODE"] != "fixture" {
		t.Fatal("approval did not use current local inputs")
	}
	if err := os.Remove(filepath.Join(y.repo, "project.env")); err != nil {
		t.Fatal(err)
	}
	if err := y.save(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := y.save(ctx, reused); err == nil {
		t.Fatal("committed a superseded automatic profile")
	}
	explicit := prepare("explicit", projectTOML)
	if explicit.Environment.Version != first.Environment.Version ||
		len(explicit.Environment.Recipe.GetScheduling().GetHosts()) != 0 {
		t.Fatal("retention bypassed the original checkout policy")
	}
	first.Invocations = append(first.Invocations, &v1.Invocation{Host: "builder", Workspace: "/role"})
	if err := y.save(ctx, first); err != nil {
		t.Fatal(err)
	}
	role := projectIdentity(ctx, t, y.repo)
	if err := persist(
		profilePath(y.root, "mapped-"+checkoutVersion("builder", role)),
		mappedSource{Workspace: "/role", Source: sourceKey(first.Environment)},
	); err != nil {
		t.Fatal(err)
	}
	public, err := y.sessionEnvironment(ctx, "builder", "/role", role)
	if err != nil || public.Version != "public-"+first.Environment.Version {
		t.Fatal("lost mapped public inputs", public, err)
	}
	old := first.agreement().Repository
	d, err := y.directory(ctx)
	if err != nil || d.resolve(localProject(y.repo)) != localProject(old) {
		t.Fatalf("local association: %v", err)
	}
	if err = os.Rename(y.repo, y.repo+"-old"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(y.repo, 0o700); err != nil {
		t.Fatal(err)
	}
	y.git("init", "-q", "-b", "main")
	replacement := prepare("three", projectTOML)
	if replacement.agreement().Repository == old {
		t.Fatal("replacement reused a repository mandate")
	}
	d, err = y.directory(ctx)
	if err != nil || d.resolve(localProject(y.repo)) == localProject(old) {
		t.Fatalf("reused old local Shipper: %v", err)
	}
}

func projectIdentity(ctx context.Context, t *testing.T, dir string) *wire.CheckoutIdentity {
	t.Helper()
	id, err := identifyCheckout(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestScheduledProjectTransition(t *testing.T) {
	y := newYard(t)
	y.git("add", ".")
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qm", "initial")
	ctx := t.Context()
	plan := func(id string) *state {
		t.Helper()
		q := &v1.RunCommandRequest{
			OperationId: id, Argv: []string{"true"}, Host: "new-worker",
			Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512},
		}
		s, err := y.planSession(ctx, "@run-"+id, "", y.host, y.repo, q)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := plan("before")
	old, err := y.approvedProfile(before.Environment.Version)
	if err != nil || y.checkScheduledGrant("new-worker", old) != nil {
		t.Fatal("bare checkout was ineligible", err)
	}
	y.write(projectFile, strings.Replace(projectTOML, "hosts = [\"builder\"]\n", "", 1))
	y.git("add", projectFile)
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qm", "add project")
	after := plan("after")
	if projectOf(before.Environment) != projectOf(after.Environment) || after.Environment.CheckoutId == "" {
		t.Fatal("adding configuration split the project or ignored its approval")
	}
	if y.checkScheduledGrant("new-worker", old) == nil {
		t.Fatal("pending host tools order survived setup")
	}
	y.git("rm", projectFile)
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qm", "remove project")
	if _, _, failure := y.sessionProject(
		ctx,
		"",
		y.host,
		y.repo,
		&v1.RunCommandRequest{
			Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512},
		},
	); failure == nil {
		t.Fatal("missing configuration fell back to host tools")
	}
}

func TestUnconfiguredSeparateGitDirectory(t *testing.T) {
	y := newYard(t)
	y.git("add", ".")
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qm", "initial")
	y.git("init", "--separate-git-dir", filepath.Join(t.TempDir(), "project.git"))
	_, err := y.planSession(t.Context(), "@run-separate", "", y.host, y.repo, &v1.RunCommandRequest{
		OperationId: "separate", Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512},
	})
	if err != nil {
		t.Fatal(err)
	}
}
