package enginehost

import (
	"context"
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
// sibling shares. Its own witness member is the only member it executes.
func cleanSharedMember(id, member string, p *proofReplay, manifest *v1.ProofRecord_Manifest) StageMember {
	c := proto.CloneOf(p.work.Owners[0].Receiver)
	c.ConsumerId = id
	c.Phase = "green"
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

// driveSiblings drives two newly selected siblings, alpha and beta, whose measured manifests are first
// and second. Each decides to run with its own reason. When unmeasuredFirst is set, alpha also has an
// unresolved input and is no longer clean. It returns every set offered to the scheduler.
func driveSiblings(t *testing.T, first, second *v1.ProofRecord_Manifest, unmeasuredFirst bool) *setRecorder {
	t.Helper()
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
	key := proof.StageKey{Activation: activation, Stage: "sync"}
	alpha := cleanSharedMember("alpha", "alpha-member", replay, first)
	if unmeasuredFirst {
		alpha.Set.Inputs.Unknowns = []string{"unmeasured toolchain"}
	}
	in := StageInventory{
		Binding: proof.StageBinding{Stage: key.Stage, Scope: proof.Scope{Phases: []string{"green"}}},
		Members: []StageMember{alpha, cleanSharedMember("beta", "beta-member", replay, second)},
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

// TestCleanSiblingsWithIdenticalManifestsShareOneExecution is the red test for duplicate execution:
// two newly selected clean siblings with the same measured manifest and distinct members are offered
// as two singleton executions, so the same manifest runs once per member.
func TestCleanSiblingsWithIdenticalManifestsShareOneExecution(t *testing.T) {
	t.Parallel()
	manifest := sharedManifest("shared-digest")
	rec := driveSiblings(t, manifest, manifest, false)
	if len(rec.sets) != 1 {
		t.Fatalf("want one shared execution for identical manifests, got %d offers", len(rec.sets))
	}
	ex := rec.sets[0].Execution
	if len(ex.GetMembers()) != 2 || len(ex.GetConsumers()) != 2 {
		t.Fatalf("shared execution must carry both members and both consumers: %v", ex)
	}
}

// TestCleanSiblingsWithDifferentManifestsStaySeparate guards the other side: siblings that measured
// different manifests have nothing to share, so each keeps its own execution.
func TestCleanSiblingsWithDifferentManifestsStaySeparate(t *testing.T) {
	t.Parallel()
	rec := driveSiblings(t, sharedManifest("alpha-digest"), sharedManifest("beta-digest"), false)
	if len(rec.sets) != 2 {
		t.Fatalf("want separate executions for different manifests, got %d offers", len(rec.sets))
	}
	for _, set := range rec.sets {
		if len(set.Execution.GetMembers()) != 1 || len(set.Execution.GetConsumers()) != 1 {
			t.Fatalf("separate execution must carry one member and one consumer: %v", set.Execution)
		}
	}
}

// TestUnmeasuredSiblingNeverJoinsACleanExecution guards the clean gate: an unmeasured sibling runs
// alone even when it comes first and shares its manifest with a clean sibling that follows it.
func TestUnmeasuredSiblingNeverJoinsACleanExecution(t *testing.T) {
	t.Parallel()
	manifest := sharedManifest("shared-digest")
	rec := driveSiblings(t, manifest, manifest, true)
	if len(rec.sets) != 2 {
		t.Fatalf("want the unmeasured sibling alone, got %d offers", len(rec.sets))
	}
	for _, set := range rec.sets {
		if len(set.Execution.GetMembers()) != 1 || len(set.Execution.GetConsumers()) != 1 {
			t.Fatalf("unmeasured sibling must not share an execution: %v", set.Execution)
		}
	}
}
