package enginehost

import (
	"context"
	"slices"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// setRecorder is the scheduler seam: it records every offered set and reserves nothing. Offers
// arrive concurrently, so the record is guarded.
type setRecorder struct {
	proof.UnavailableRuns
	mu   sync.Mutex
	sets []proof.MemberSet
}

func (r *setRecorder) Offer(_ context.Context, _ proof.RunAuthority, sets []proof.MemberSet) ([]proof.RunWork, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sets = append(r.sets, sets...)
	return make([]proof.RunWork, len(sets)), nil
}

// cleanSharedMember is a newly selectable sibling whose measured manifest is the one manifest every
// sibling shares. Its own witness member is the only member it executes. In a task gate it carries
// the task identity that siblings must share to join one execution.
func cleanSharedMember(
	id, member string,
	p *proofReplay,
	manifest *v1.ProofRecord_Manifest,
	taskGate bool,
) StageMember {
	c := proto.CloneOf(p.work.Owners[0].Receiver)
	c.ConsumerId = id
	c.Obligation = id
	c.Phase = "green"
	if taskGate {
		c.Task, c.TaskVersion, c.TaskTry, c.Requirement = "lint-task", 1, 1, "lint-requirement"
	}
	exp := &proof.Record{
		Id: id + "-exp",
		Payload: &v1.ProofRecord_Expectation_{Expectation: &v1.ProofRecord_Expectation{
			Consumer: c, Witness: id + "-witness", Member: member, Assertion: id,
		}},
	}
	ob := &v1.ProofRecord_Obligation{Consumer: c, ExpectationIds: []string{exp.Id}}
	obligation := &proof.Record{Id: id, Payload: &v1.ProofRecord_Obligation_{Obligation: ob}}
	ex := &v1.ProofRecord_Execution{
		ManifestId: id + "/manifest",
		Members:    []string{member},
		Consumers:  []*v1.ProofRecord_Consumer{c},
		Generation: 1,
	}
	set := proof.MemberSet{
		RequestID: id,
		Inputs: proof.ResolvedInputs{
			InputRequest: proof.InputRequest{Receiver: c, Requested: proto.CloneOf(manifest)},
			Actual:       proto.CloneOf(manifest),
		},
		Execution: ex,
	}
	return StageMember{Set: set, Obligation: obligation, Expectation: exp}
}

// siblingCase describes two newly selected siblings, alpha and beta, whose measured manifests are first and
// second. stage is where they are judged: only TaskGate gives siblings a task identity. When unmeasuredFirst
// is set, alpha also has an unresolved input. edit, when set, changes beta before the drive.
type siblingCase struct {
	stage           string
	first, second   *v1.ProofRecord_Manifest
	unmeasuredFirst bool
	edit            func(*StageMember)
}

// editConsumer applies edit to a copy of the member's one consumer and installs the copy in every place the
// member names it: its execution, its receiver, its obligation and its expectation.
func editConsumer(m *StageMember, edit func(*v1.ProofRecord_Consumer)) {
	c := proto.CloneOf(m.Set.Execution.Consumers[0])
	edit(c)
	m.Set.Execution.Consumers = []*v1.ProofRecord_Consumer{c}
	m.Set.Inputs.Receiver = c
	m.Obligation.GetObligation().Consumer = c
	m.Expectation.GetExpectation().Consumer = c
}

// driveSiblings drives the siblings of sc. Each decides to run with its own reason. It returns every set
// offered to the scheduler.
func driveSiblings(t *testing.T, sc siblingCase) *setRecorder {
	t.Helper()
	taskGate := sc.stage == TaskGate
	replay := newProofReplay()
	probe := &inventoryProbe{stageProbe: &stageProbe{offers: map[string]proof.RunAuthority{}}}
	probe.answerJSON = `{"status":"done","reason":"reviewed inventory","uncertainties":[],"choices":[` +
		`{"index":1,"action":"run","reason":"alpha reason","uncertainties":[],"basis":"","observation":""},` +
		`{"index":2,"action":"run","reason":"beta reason","uncertainties":[],"basis":"","observation":""}]}`
	replay.host.Services.Model = ProofModel{
		Steps:  probe,
		Reader: probe,
		Access: replay.auth.Access,
		Start:  StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
	}
	activation, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "yes", Node: "sync", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	key := proof.StageKey{Activation: activation, Stage: sc.stage}
	if taskGate {
		key.Gate = "lint"
	}
	alpha := cleanSharedMember("alpha", "alpha-member", replay, sc.first, taskGate)
	if sc.unmeasuredFirst {
		alpha.Set.Inputs.Unknowns = []string{"unmeasured toolchain"}
	}
	beta := cleanSharedMember("beta", "beta-member", replay, sc.second, taskGate)
	if sc.edit != nil {
		sc.edit(&beta)
	}
	in := StageInventory{
		Binding: proof.StageBinding{
			Stage: key.Stage, Gate: key.Gate, Scope: proof.Scope{Phases: []string{"green", "red"}},
		},
		Members: []StageMember{alpha, beta},
	}
	rec := &setRecorder{}
	driver := ProofStageDriver{Runs: replay.host, Scheduler: rec}
	out, err := driver.Drive(t.Context(), replay.auth, key, in)
	if err != nil {
		t.Fatalf("drive: %v", err)
	}
	if out[0].Choice.GetReason() != "alpha reason" || out[1].Choice.GetReason() != "beta reason" {
		t.Fatalf("siblings lost their own decisions: %v", out)
	}
	return rec
}

func sharedManifest(digest string) *v1.ProofRecord_Manifest {
	return &v1.ProofRecord_Manifest{
		Digest: digest,
		Tree:   "shared-tree",
		Coverage: &v1.ProofRecord_Coverage{
			Kind:    "green",
			Basis:   "base",
			Members: []string{"alpha-member", "beta-member"},
		},
	}
}

// assertSingletons fails unless every offer carries one member and one consumer.
func assertSingletons(t *testing.T, sets []proof.MemberSet) {
	t.Helper()
	for _, set := range sets {
		if len(set.Execution.GetMembers()) != 1 || len(set.Execution.GetConsumers()) != 1 {
			t.Fatalf("offer must carry one member and one consumer: %v", set.Execution)
		}
	}
}

// TestCleanSiblingsWithIdenticalManifestsShareOneExecution is the positive guard for sharing: two newly
// selected clean task-gate siblings with the same measured manifest and distinct members share one execution.
func TestCleanSiblingsWithIdenticalManifestsShareOneExecution(t *testing.T) {
	t.Parallel()
	manifest := sharedManifest("shared-digest")
	rec := driveSiblings(t, siblingCase{stage: TaskGate, first: manifest, second: manifest})
	if len(rec.sets) != 1 {
		t.Fatalf("want one shared execution for identical manifests, got %d offers", len(rec.sets))
	}
	ex := rec.sets[0].Execution
	if len(ex.GetMembers()) != 2 || len(ex.GetConsumers()) != 2 {
		t.Fatalf("shared execution must carry both members and both consumers: %v", ex)
	}
}

// TestIdenticalNonTaskSiblingsShareOneExecution is the positive guard for plain stages: identical clean siblings
// judged in one integration, take_main or other non-task stage invocation share one execution, as task-gate
// siblings do. Each keeps its own witness member and its own consumer.
func TestIdenticalNonTaskSiblingsShareOneExecution(t *testing.T) {
	t.Parallel()
	manifest := sharedManifest("shared-digest")
	for _, stage := range []string{"integration", "take_main", "sync"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			rec := driveSiblings(t, siblingCase{stage: stage, first: manifest, second: manifest})
			if len(rec.sets) != 1 {
				t.Fatalf("want one shared execution for identical %s siblings, got %d offers", stage, len(rec.sets))
			}
			ex := rec.sets[0].Execution
			if len(ex.GetMembers()) != 2 || len(ex.GetConsumers()) != 2 {
				t.Fatalf("shared execution must carry both members and both consumers: %v", ex)
			}
		})
	}
}

// TestNonTaskSiblingsOnlyShareCompatibleSingleMembers guards the plain-stage rule: a candidate joins a shared
// execution only as a single-member, single-consumer run with no task, whose requirement and phase match. Anything
// else keeps its own singleton offer, so no two siblings merge.
func TestNonTaskSiblingsOnlyShareCompatibleSingleMembers(t *testing.T) {
	t.Parallel()
	manifest := sharedManifest("shared-digest")
	cases := map[string]func(*StageMember){
		"with task": func(m *StageMember) {
			editConsumer(m, func(c *v1.ProofRecord_Consumer) { c.Task, c.TaskVersion, c.TaskTry = "lint-task", 1, 1 })
		},
		"other requirement": func(m *StageMember) {
			editConsumer(m, func(c *v1.ProofRecord_Consumer) { c.Requirement = "other-requirement" })
		},
		"other phase": func(m *StageMember) {
			editConsumer(m, func(c *v1.ProofRecord_Consumer) { c.Phase = "red" })
		},
		"two members": func(m *StageMember) {
			m.Set.Execution.Members = append(m.Set.Execution.Members, "beta-extra")
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := driveSiblings(t, siblingCase{stage: "integration", first: manifest, second: manifest, edit: edit})
			if len(rec.sets) != 2 {
				t.Fatalf("want two offers that never merge alpha and beta, got %d", len(rec.sets))
			}
			for _, set := range rec.sets {
				if slices.Contains(set.Execution.GetMembers(), "alpha-member") &&
					slices.Contains(set.Execution.GetMembers(), "beta-member") {
					t.Fatalf("alpha and beta members share an execution: %v", set.Execution)
				}
			}
		})
	}
}

// TestTaskGateSiblingsOnlyShareCompatibleSingleMembers guards the store's grouping rule: a candidate joins a
// shared execution only as a single-member, single-consumer task-gate run with a task, and only when its gate
// matches. Anything else keeps its own singleton offer, so no two siblings merge.
func TestTaskGateSiblingsOnlyShareCompatibleSingleMembers(t *testing.T) {
	t.Parallel()
	manifest := sharedManifest("shared-digest")
	cases := map[string]func(*StageMember){
		"without task": func(m *StageMember) {
			editConsumer(m, func(c *v1.ProofRecord_Consumer) { c.Task = "" })
		},
		"other task": func(m *StageMember) {
			editConsumer(m, func(c *v1.ProofRecord_Consumer) { c.Task = "other-task" })
		},
		"other try": func(m *StageMember) {
			editConsumer(m, func(c *v1.ProofRecord_Consumer) { c.TaskTry = 2 })
		},
		"other version": func(m *StageMember) {
			editConsumer(m, func(c *v1.ProofRecord_Consumer) { c.TaskVersion = 2 })
		},
		"other requirement": func(m *StageMember) {
			editConsumer(m, func(c *v1.ProofRecord_Consumer) { c.Requirement = "other-requirement" })
		},
		"other phase": func(m *StageMember) {
			editConsumer(m, func(c *v1.ProofRecord_Consumer) { c.Phase = "red" })
		},
		"two members": func(m *StageMember) {
			m.Set.Execution.Members = append(m.Set.Execution.Members, "beta-extra")
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := driveSiblings(t, siblingCase{stage: TaskGate, first: manifest, second: manifest, edit: edit})
			if len(rec.sets) != 2 {
				t.Fatalf("want two offers that never merge alpha and beta, got %d", len(rec.sets))
			}
			for _, set := range rec.sets {
				if slices.Contains(set.Execution.GetMembers(), "alpha-member") &&
					slices.Contains(set.Execution.GetMembers(), "beta-member") {
					t.Fatalf("alpha and beta members share an execution: %v", set.Execution)
				}
			}
		})
	}
}

// TestTaskGateSiblingsWithDifferentManifestsStaySeparate guards the other side: siblings that measured
// different manifests have nothing to share, so each keeps its own execution.
func TestTaskGateSiblingsWithDifferentManifestsStaySeparate(t *testing.T) {
	t.Parallel()
	rec := driveSiblings(t, siblingCase{
		stage: TaskGate, first: sharedManifest("alpha-digest"), second: sharedManifest("beta-digest"),
	})
	if len(rec.sets) != 2 {
		t.Fatalf("want separate executions for different manifests, got %d offers", len(rec.sets))
	}
	assertSingletons(t, rec.sets)
}

// TestUnmeasuredSiblingNeverJoinsACleanExecution guards the clean gate: an unmeasured sibling runs
// alone even when it comes first and shares its manifest with a clean sibling that follows it.
func TestUnmeasuredSiblingNeverJoinsACleanExecution(t *testing.T) {
	t.Parallel()
	manifest := sharedManifest("shared-digest")
	rec := driveSiblings(t, siblingCase{stage: TaskGate, first: manifest, second: manifest, unmeasuredFirst: true})
	if len(rec.sets) != 2 {
		t.Fatalf("want the unmeasured sibling alone, got %d offers", len(rec.sets))
	}
	assertSingletons(t, rec.sets)
}

func TestWaitingPeerUncertainty(t *testing.T) {
	p := newProofReplay()
	m := cleanSharedMember("receiver", "sample", p, sharedManifest("digest"), false)
	m.producer.Stage = "other"
	o := offers{in: StageInventory{Members: []StageMember{m}}, out: make([]StageOutcome, 1), errs: make([]error, 1)}
	o.d.choose(t.Context(), nil, o.in.Floor, m, nil, proof.ErrUnavailable, &o.out[0], false, false)
	o.queue(0)
	if o.out[0].waiting || len(o.batch) != 1 || len(o.out[0].Choice.Uncertainties) == 0 ||
		!o.in.authority(o.auth, o.key, m, o.out[0].Choice).Independent {
		t.Fatal("missing verifier answer must retain the uncertainty and request a separate admission")
	}
}

type peerCompletedDuringSelection struct{ ProofRunLedger }

func (peerCompletedDuringSelection) StagePriors(
	context.Context,
	proof.RunAuthority,
	map[string]proof.ResolvedInputs,
	[]proof.StageProgress,
	map[string]proof.CheckProducer,
) (map[string][]proof.RecordedObservation, error) {
	return map[string][]proof.RecordedObservation{}, nil
}

func TestPeerSettlementDuringSelection(t *testing.T) {
	p := newProofReplay()
	m := cleanSharedMember("receiver", "sample", p, sharedManifest("digest"), false)
	m.watchable = true
	m.producer = proof.CheckProducer{Stage: "other", Run: p.work.Fence}
	in := StageInventory{
		Members: []StageMember{m},
		Binding: proof.StageBinding{Checks: []proof.BoundCheck{{Phase: "green"}}},
	}
	p.host.Ledger = peerCompletedDuringSelection{p}
	var woke []string
	p.host.WakeChecks = func(ids []string) { woke = append(woke, ids...) }
	d := ProofStageDriver{Runs: p.host}
	p.host.finishCheck(p.work.Fence)
	if err := d.watchRecovery(t.Context(), p.auth, in, nil, []StageOutcome{{waiting: true}}, "receiver"); err != nil {
		t.Fatal(err)
	}
	p.host.finishCheck(p.work.Fence)
	if !slices.Equal(woke, []string{"receiver"}) || len(p.host.subscriptions.recovering) != 0 {
		t.Fatalf("lost or repeated completion: %v", woke)
	}
}
