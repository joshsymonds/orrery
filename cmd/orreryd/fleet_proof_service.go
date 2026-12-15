package main

import (
	"context"
	"database/sql"
	"errors"
	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The installation supplies independent reads and exclusion only. Build all
// executable adapters here, including the writer and its one authorized peer.
func productionProof(ctx context.Context, state ControllerState, services InstalledServices, connections ProductionConnections) (*enginehost.ProofInstallation, error) {
	ports, err := connections.Exercise(ctx, state, services)
	if err != nil || ports.Operator == nil || ports.Transaction != nil || ports.Effect != nil ||
		ports.Verifier != nil || ports.Deliver != nil || ports.Collection != nil || ports.Producers != nil ||
		ports.Plans != nil || ports.Access != nil || ports.Deployment != nil || ports.Approve != nil || ports.AliasKey != [32]byte{} ||
		ports.Subscribe == nil || ports.ValidUntil == nil || ports.Provider == nil || ports.Provider.Class != services.Provider.Class.Name ||
		ports.Provider.Provenance != v1.ProofProvenance_PROOF_PROVENANCE_LIVE || services.proofApproval == nil ||
		services.spotInputs().unavailable != "" || !enginehost.OperationLauncher(services.Provider.Class) {
		return nil, fleetproof.ErrUnavailable
	}
	// Template approvals exist before admission. Do not replace the ordinary
	// journal-backed reader used by execution and grant recovery.
	services.Records.Approval = services.proofApproval
	if connections.Authority.bind(ctx, state, services, &ports) != nil || !state.Clock.Now().Before(ports.ValidUntil()) {
		return nil, fleetproof.ErrUnavailable
	}
	provider := *ports.Provider
	ports.Provider = &provider
	collection, err := BindProofCollection(&ports, state, ports.ValidUntil)
	if err != nil || bindReceiptView(&ports, state, services) != nil {
		return nil, fleetproof.ErrUnavailable
	}
	ids := make(map[string]bool)
	for _, plan := range ports.Plans {
		ids[plan.ExerciseID] = true
	}
	notify := func(call context.Context, cut fleetproof.CollectionCut) error {
		if !ids[cut.ExerciseID] {
			return fleetproof.ErrUnavailable
		}
		return collection.Notify(call, providerSource, cut)
	}
	end := func(id string) error {
		if !ids[id] {
			return fleetproof.ErrUnavailable
		}
		return collection.End(id)
	}
	if ports.Subscribe(ctx, notify, end) != nil {
		return nil, fleetproof.ErrUnavailable
	}
	return ports.install(ctx, state)
}

// Only passive inventory can use a prepared request. Never synthesize journal
// records, a grant or an owner for transport or recovery.
func inventoryRequest(ctx context.Context, st *store.Store, id string) (*fv.FleetRequest, error) {
	history, err := st.ReadFleetHistory(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		if req := enginehost.ProofInventoryRequest(ctx, id); req != nil {
			return req, nil
		}
	}
	if err != nil {
		return nil, fleet.ErrStaleRuling
	}
	return history.Request, nil
}

// An approved template precedes the durable wave stamp. Match all other
// request fields before re-opening its independent private approval.
func (s InstalledServices) templateApproval(ctx context.Context, req *fv.FleetRequest) (approvedOccurrence, error) {
	if s.Proof == nil || s.proofApproval == nil {
		return approvedOccurrence{}, fleet.ErrStaleRuling
	}
	for _, plan := range s.Proof.Plans {
		for _, binding := range plan.Scenario.Bindings {
			if binding.RequestID == req.RequestId {
				template := proto.CloneOf(req)
				template.Arrived = timestamppb.New(binding.Arrived)
				return s.proofApproval(ctx, template)
			}
		}
	}
	return approvedOccurrence{}, fleet.ErrStaleRuling
}
