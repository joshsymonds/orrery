package interpret

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type stageReader struct {
	proof.UnavailableStages
	records  map[string]*proof.Record
	prepared int
}

func (s *stageReader) PrepareStage(
	_ context.Context,
	_ proof.RunAuthority,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
) (proof.StageKey, error) {
	s.prepared++
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		return proof.StageKey{}, err
	}
	return proof.StageKey{Activation: activation, Stage: binding.Stage, Gate: binding.Gate}, nil
}

func (s *stageReader) ReadProofs(
	_ context.Context,
	access proof.Access,
	q *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	if access.Principal.ID != "actor" {
		return nil, proof.ErrForbidden
	}
	page := &v1.ProofsGetResponse{
		Version:  proof.Version,
		Snapshot: "snap",
		Context:  new(v1.ProofsGetResponse_ContextPage),
	}
	if q.GetRecordId() != "" {
		if q.Snapshot != "snap" {
			return nil, proof.ErrStale
		}
		if rec := s.records[q.GetRecordId()]; rec != nil {
			page.Records = []*proof.Record{rec}
		}
	}
	return page, nil
}

func TestProofStageDecisions(t *testing.T) {
	policy := []byte("version=1\n[[bindings]]\nstage='integration'\ngate='suite'\n[bindings.scope]\nphases=['green']")
	scope := &v1.ProofRecord_Scope{Change: "A", Candidate: "tip"}
	plan := ProofStagePlan{
		Activation: proof.ActivationSpec{
			Actor:        "actor",
			Authority:    "plan",
			Change:       "A",
			Candidate:    "tip",
			Node:         "node",
			PolicyDigest: fmt.Sprintf("%x", sha256.Sum256(policy)),
		},
		Stage:     "integration",
		Gate:      "suite",
		Scope:     scope,
		Policy:    policy,
		Receivers: []ProofStageReceiver{{Obligation: "required", Manifest: "manifest"}},
	}
	auth := proof.RunAuthority{Access: proof.Access{Principal: proof.Principal{ID: "actor"}}}
	reader := &stageReader{records: map[string]*proof.Record{
		"required": {
			Id:    "required",
			Scope: scope,
			Payload: &v1.ProofRecord_Obligation_{
				Obligation: &v1.ProofRecord_Obligation{
					Required:       true,
					ExpectationIds: []string{"missing"},
					Consumer:       &v1.ProofRecord_Consumer{Slot: proto.Uint32(0)},
				},
			},
		},
		"manifest": {
			Id:      "manifest",
			Scope:   scope,
			Payload: &v1.ProofRecord_Manifest_{Manifest: new(v1.ProofRecord_Manifest)},
		},
	}}
	driver := enginehost.ProofStageDriver{StageService: reader}
	if outcomes, err := plan.DriveProofStage(
		t.Context(),
		auth,
		reader,
		driver,
	); len(outcomes) != 0 || !errors.Is(err, proof.ErrStale) ||
		reader.prepared != 1 {
		t.Fatal("omitted mandatory expectation", err)
	}
	plan.Policy = append(plan.Policy, ' ')
	if outcomes, err := plan.DriveProofStage(
		t.Context(),
		auth,
		reader,
		driver,
	); len(outcomes) != 0 || !errors.Is(err, proof.ErrStale) ||
		reader.prepared != 1 {
		t.Fatal("policy drift reached preparation", err)
	}
}
