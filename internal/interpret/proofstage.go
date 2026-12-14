package interpret

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
)

// ProofStagePlan comes from trusted preparation. Receivers includes every plan
// slot, even if discovery did not find its member in a report.
type ProofStagePlan struct {
	Activation  proof.ActivationSpec
	Stage, Gate string
	Policy      []byte
	Scope       *v1.ProofRecord_Scope
	Floor       kinds.SelectionFloor
	Receivers   []ProofStageReceiver
}

// ProofStageReceiver identifies immutable inputs at the receiving snapshot.
type ProofStageReceiver struct {
	Obligation, Manifest, RequestID, Supersedes string
	Prior                                       []proof.RecordedObservation
}

// DriveProofStage resolves reviewed policy and the full authorized inventory
// before selection. Missing records cannot silently reduce the due set.
func (p ProofStagePlan) DriveProofStage(
	ctx context.Context,
	auth proof.RunAuthority,
	reader proof.Reader,
	driver enginehost.ProofStageDriver,
) ([]enginehost.StageOutcome, error) {
	if driver.StageService == nil || reader == nil {
		return nil, proof.ErrUnavailable
	}
	binding, err := p.binding(auth)
	if err != nil {
		return nil, err
	}
	key, err := driver.PrepareStage(ctx, auth, p.Activation, binding)
	if err != nil {
		return nil, fmt.Errorf("prepare proof stage: %w", err)
	}
	expected, err := proof.FreezeActivation(p.Activation)
	if err != nil || key.Activation != expected || key.Stage != p.Stage || key.Gate != p.Gate {
		return nil, proof.ErrStale
	}
	role, err := proof.BuildContext(
		ctx,
		reader,
		auth.Access,
		"stage selection",
		&v1.ProofsGetRequest{Version: proof.Version, Root: &v1.ProofsGetRequest_Change{Change: p.Scope.Change}},
	)
	if err != nil {
		return nil, fmt.Errorf("stage index: %w", err)
	}
	inventory := enginehost.StageInventory{Binding: binding, Floor: p.Floor}
	seen := map[string]bool{}
	for _, receiver := range p.Receivers {
		if seen[receiver.Obligation] {
			return nil, proof.ErrConflict
		}
		seen[receiver.Obligation] = true
		member, readErr := p.resolve(ctx, reader, auth, role, driver, key, receiver)
		if readErr != nil {
			return nil, fmt.Errorf("stage obligation %s: %w", receiver.Obligation, readErr)
		}
		inventory.Members = append(inventory.Members, member)
	}
	out, err := driver.Drive(ctx, auth, key, inventory)
	if err != nil {
		return out, fmt.Errorf("drive stage: %w", err)
	}
	return out, nil
}

func (p ProofStagePlan) binding(auth proof.RunAuthority) (proof.StageBinding, error) {
	var found proof.StageBinding
	if auth.Access.Principal.ID != p.Activation.Actor || p.Scope.GetChange() != p.Activation.Change ||
		p.Scope.GetCandidate() != p.Activation.Candidate || fmt.Sprintf("%x", sha256.Sum256(p.Policy)) != p.Activation.PolicyDigest {
		return found, proof.ErrStale
	}
	policy, err := proof.ParseStagePolicy(p.Policy)
	if err != nil {
		return found, fmt.Errorf("approved policy: %w", err)
	}
	for _, binding := range policy.Bindings {
		if binding.Stage == p.Stage && binding.Gate == p.Gate {
			if found.Stage != "" {
				return found, proof.ErrConflict
			}
			found = binding
		}
	}
	if found.Stage == "" {
		return found, proof.ErrNotFound
	}
	return found, nil
}

func (p ProofStagePlan) resolve(
	ctx context.Context,
	reader proof.Reader,
	auth proof.RunAuthority,
	role *proof.RoleContext,
	driver enginehost.ProofStageDriver,
	key proof.StageKey,
	receiver ProofStageReceiver,
) (enginehost.StageMember, error) {
	var entry enginehost.StageMember
	read := func(ids ...string) ([]*proof.Record, error) {
		return selectionRecords(ctx, reader, auth.Access, role, p.Scope, ids)
	}
	records, err := read(receiver.Obligation, receiver.Manifest)
	if err != nil {
		return entry, err
	}
	ob, manifest := records[0].GetObligation(), records[1].GetManifest()
	if len(ob.GetExpectationIds()) != 1 || manifest == nil || ob.Recipe != manifest.Recipe {
		return entry, proof.ErrInvalid
	}
	exp, err := read(ob.ExpectationIds[0])
	if err != nil {
		return entry, err
	}
	inputs, err := driver.DiscoverStage(ctx, auth, key, proof.InputRequest{Receiver: ob.Consumer, Requested: manifest})
	if err != nil {
		return entry, fmt.Errorf("discover: %w", err)
	}
	if !proto.Equal(inputs.Receiver, ob.Consumer) || !proto.Equal(inputs.Requested, manifest) {
		return entry, proof.ErrStale
	}
	recipe, err := driver.Materialize(ctx, auth, key, ob.Recipe, inputs)
	if err != nil {
		return entry, fmt.Errorf("materialize: %w", err)
	}
	member := exp[0].GetExpectation().GetMember()
	if recipe.ID != ob.Recipe ||
		!slices.ContainsFunc(recipe.Members, func(item proof.Member) bool { return item.ID == member }) {
		return entry, proof.ErrInvalid
	}
	entry.Obligation, entry.Expectation, entry.Prior, entry.Supersedes = records[0], exp[0], receiver.Prior, receiver.Supersedes
	entry.Set = proof.MemberSet{RequestID: receiver.RequestID, Inputs: inputs, Execution: &v1.ProofRecord_Execution{
		ManifestId: receiver.Manifest,
		Consumers:  []*v1.ProofRecord_Consumer{ob.Consumer},
		Members:    []string{member},
		Generation: 1,
	}}
	return entry, nil
}
