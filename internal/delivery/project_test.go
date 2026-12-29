package delivery

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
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
	y.write(".orrery.toml", projectTOML)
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
	q.OwnerInstruction = ""
	q.OperationId = "second"
	q.Schedule = &v1.Schedule{Cpus: 1, MemoryMib: 512}
	if next, failure := run(); failure != nil || next.Phase != passed {
		t.Fatalf("later command %v: %v", next, failure)
	}
	if ids, failure := y.db.OpenDeliveryIDs(ctx); failure != nil || len(ids) != 0 {
		t.Fatalf("unexpected Design %v: %v", ids, failure)
	}
	y.write(".orrery.toml", strings.Replace(projectTOML, `"builder"`, `"builder","desk"`, 1))
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qam", "more hosts")
	q.OperationId = "third"
	if _, err = run(); err == nil {
		t.Fatal("checkout expanded its own grant")
	}
	q.OwnerInstruction = words
	if _, err = run(); err == nil {
		t.Fatal("previous decision authorized expansion")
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
	y.write(policyFile, `{"limit":2}`)
	y.git("add", ".")
	y.git("-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qm", "project")
	y.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: y.host, Hosts: nodes.Hosts})
	const words = "Start the change for this project."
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
	start := func(id, revision string) error {
		m := &v1.DesignSubmission{
			DesignId:         id,
			OperationId:      "start",
			Repository:       ".",
			Base:             revision,
			OwnerInstruction: words,
			Decision:         startDecision,
			Publication:      publicationRequired,
			Intent:           "Deliver the change",
			Blueprints:       []*v1.Blueprint{{Id: "list", Expected: "show the list"}},
		}
		out := new(v1.DesignReceipt)
		return y.Controller.write(ctx, "talk", m, out, func(s *state) error { return y.submit(ctx, s, "talk", m, out) })
	}
	if err := start("first", base); err != nil {
		t.Fatal(err)
	}
	s := y.state("first")
	repo := s.agreement().Repository
	if repo == y.repo || s.Environment.GetVersion() == "" || s.delegated() ||
		len(s.Environment.Recipe.GetScheduling().GetHosts()) != 1 {
		t.Fatalf("unexpected configuration %v %v", s.agreement(), s.Environment)
	}
	policy, err := readPolicy(ctx, repo, base)
	if err != nil || policy == nil || policy.Limit != 2 {
		t.Fatalf("missing policy %v %v", policy, err)
	}
	d, err := y.directory(ctx)
	if err != nil || d.resolve(y.location("desk", y.repo)) != localProject(repo) {
		t.Fatalf("missing Shipper mapping %v %v", d, err)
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
}
