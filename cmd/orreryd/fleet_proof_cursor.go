package main

import (
	"context"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ProofCollection belongs to one installation. The provider and billing
// adapters notify it with the immutable cut from their own operation store.
// Their cut numbers need not coincide with transport generations.
type ProofCollection struct {
	*fleetproof.ObservationLog
	sharedPrefix bool
	external     map[v1.ProofSource]fleetproof.ObservationProducer
	requests     map[string]string
}

// BindProofCollection installs the seven readers and their common durable log.
func BindProofCollection(ports *ProofServicePorts,
	state ControllerState,
	validUntil func() time.Time,
) (*ProofCollection, error) {
	if validUntil == nil || state.Clock == nil || state.StateDir == "" || ports.AliasKey == [32]byte{} ||
		ports.Collection != nil {
		return nil, fleetproof.ErrUnavailable
	}
	collection := &ProofCollection{
		ObservationLog: &fleetproof.ObservationLog{
			StateDir:   state.StateDir,
			Key:        ports.AliasKey,
			Now:        state.Clock.Now,
			ValidUntil: validUntil,
		},
		requests: map[string]string{},
		external: make(map[v1.ProofSource]fleetproof.ObservationProducer),
	}
	for _, plan := range ports.Plans {
		for _, binding := range plan.Scenario.Bindings {
			if binding.RequestID == "" || plan.ExerciseID == "" || collection.requests[binding.RequestID] != "" {
				return nil, fleetproof.ErrUnavailable
			}
			collection.requests[binding.RequestID] = plan.ExerciseID
		}
	}
	if err := collection.bindExternal(ports); err != nil {
		return nil, err
	}
	ports.Producers = make(map[v1.ProofSource]fleetproof.ObservationProducer)
	for _, src := range []v1.ProofSource{proofDestination, proofTests, proofCollector, proofOrigin, proofPolicy, v1.ProofSource_PROOF_SOURCE_PROVIDER, v1.ProofSource_PROOF_SOURCE_BILLING} {
		ports.Producers[src] = collection.Producer(src)
	}
	ports.Collection = collection
	return collection, nil
}

func (c *ProofCollection) bindExternal(ports *ProofServicePorts) error {
	if provider := ports.Provider; provider != nil {
		if provider.Read == nil || provider.Class == "" {
			return fleetproof.ErrUnavailable
		}
		// One immutable prefix interleaves lists, budgets, operations and bills.
		// Freeze it in acquisition order before projecting the separate readers.
		c.sharedPrefix = true
		read := provider.producer(providerSource, policySource, billingSource)
		c.external[providerSource], c.external[billingSource] = read, read
		ports.Provider = nil
		return nil
	}
	for _, src := range []v1.ProofSource{providerSource, billingSource} {
		if ports.Producers[src] == nil {
			return fleetproof.ErrUnavailable
		}
		c.external[src] = ports.Producers[src]
	}
	return nil
}

// Open verifies the private readers on the initial empty cut before admission.
func (c *ProofCollection) Open(ctx context.Context, id string) (fleetproof.CollectionCut, fleet.Freshness, error) {
	cut, fresh, err := c.ObservationLog.Open(ctx, id)
	if err != nil {
		return cut, fresh, fleetproof.ErrUnavailable
	}
	if cut.Generation == 1 {
		for _, read := range c.external {
			batch, readErr := read(ctx, cut)
			if readErr != nil || batch.Cut != cut || len(batch.Facts) != 0 {
				return cut, fresh, fleetproof.ErrUnavailable
			}
		}
	}
	return cut, fresh, nil
}

// Notify imports a committed provider or billing snapshot.
func (c *ProofCollection) Notify(ctx context.Context, source v1.ProofSource, cut fleetproof.CollectionCut) error {
	read := c.external[source]
	if read == nil || cut.Generation == 0 {
		return fleetproof.ErrUnavailable
	}
	batch, err := read(ctx, cut)
	if batch.Cut != cut {
		return fleetproof.ErrUnavailable
	}
	for _, fact := range batch.Facts {
		if fact.GetProvenance() != v1.ProofProvenance_PROOF_PROVENANCE_LIVE ||
			(fact.RequestId != "" && c.requests[fact.RequestId] != cut.ExerciseID) {
			return fleetproof.ErrUnavailable
		}
	}
	var gap v1.ProofSource
	if err != nil {
		gap = source
	}
	var writeErr error
	if c.sharedPrefix {
		writeErr = c.ImportProviderPrefix(gap, batch)
	} else {
		writeErr = c.Import(source, gap, batch)
	}
	if writeErr != nil {
		return fleetproof.ErrUnavailable
	}
	if err != nil {
		return fleetproof.ErrUnpublished
	}
	return nil
}
