package enginehost

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// setRecorder is the scheduler seam: it records every offered set and reserves nothing.
type setRecorder struct {
	proof.UnavailableRuns
	sets []proof.MemberSet
}

func (r *setRecorder) Offer(_ context.Context, _ proof.RunAuthority, sets []proof.MemberSet) ([]proof.RunWork, error) {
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

// TestCleanSiblingsWithIdenticalManifestsShareOneExecution is the red test for duplicate execution:
// two newly selected clean siblings with the same measured manifest and distinct members are offered
// as two singleton executions, so the same manifest runs once per member.
func TestCleanSiblingsWithIdenticalManifestsShareOneExecution(t *testing.T) {
	t.Parallel()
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
	manifest := &v1.ProofRecord_Manifest{
		Digest: "shared-digest",
		Tree:   "shared-tree",
		Coverage: &v1.ProofRecord_Coverage{
			Kind:    "green",
			Basis:   "base",
			Members: []string{"alpha-member", "beta-member"},
		},
	}
	in := StageInventory{
		Binding: proof.StageBinding{Stage: key.Stage, Scope: proof.Scope{Phases: []string{"green"}}},
		Members: []StageMember{
			cleanSharedMember("alpha", "alpha-member", replay, manifest),
			cleanSharedMember("beta", "beta-member", replay, manifest),
		},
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
	if len(rec.sets) != 1 {
		t.Fatalf("want one shared execution for identical manifests, got %d offers", len(rec.sets))
	}
	ex := rec.sets[0].Execution
	if len(ex.GetMembers()) != 2 || len(ex.GetConsumers()) != 2 {
		t.Fatalf("shared execution must carry both members and both consumers: %v", ex)
	}
}
