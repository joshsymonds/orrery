package main

import (
	"context"
	"database/sql"
	"errors"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The installation supplies independent reads and exclusion only. Build all
// executable adapters here, including the writer and its one authorized peer.
func productionProof(
	ctx context.Context,
	state ControllerState,
	services InstalledServices,
	connections ProductionConnections,
) (*enginehost.ProofInstallation, error) {
	ports, err := connections.Exercise(ctx, state, services)
	if err != nil || !ports.privateSources(services) {
		return nil, fleetproof.ErrUnavailable
	}
	// Template approvals exist before admission. Do not replace the ordinary
	// journal-backed reader used by execution and grant recovery.
	services.Records.Approval = services.proofApproval
	if connections.Authority.bind(ctx, state, services, &ports) != nil ||
		!state.Clock.Now().Before(ports.ValidUntil()) {
		return nil, fleetproof.ErrUnavailable
	}
	provider := *ports.Provider
	provider.installed = true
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

// Private suppliers cannot override controller-owned execution or publication.
func (p ProofServicePorts) privateSources(s InstalledServices) bool {
	return p.Operator != nil && p.Subscribe != nil && p.ValidUntil != nil && p.Provider != nil &&
		p.Provider.Class == s.Provider.Class.Name && p.Provider.Provenance == v1.ProofProvenance_PROOF_PROVENANCE_LIVE &&
		s.proofApproval != nil && s.spotInputs().unavailable == "" && enginehost.OperationLauncher(s.Provider.Class) &&
		p.unbound()
}

func (p ProofServicePorts) unbound() bool {
	return p.Transaction == nil && p.Effect == nil && p.Verifier == nil && p.Deliver == nil && p.Collection == nil &&
		p.Producers == nil && p.Plans == nil && p.Access == nil && p.Deployment == nil && p.Approve == nil && p.AliasKey == [32]byte{}
}
