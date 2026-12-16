package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProofServicePorts is assembled once per controller lifetime after ordinary
// services open. The daemon owns all resources and closes them with those
// services. Plans and stable alias material come from private installation
// storage. Access joins authenticated session lineage to live steps, holders,
// children and detached work. Deployment and Approve independently reopen
// verified release and exact occurrence policy on every call.
type ProofServicePorts struct {
	// The private operation store publishes only committed cut identifiers
	// and explicit completion. It never receives the writer or raw alias key.
	ValidUntil func() time.Time
	Subscribe  func(context.Context, func(context.Context, fleetproof.CollectionCut) error, func(string) error) error

	Plans      []enginehost.ProofPlan
	AliasKey   [32]byte
	Access     func(context.Context, []enginehost.ProofProcess, []store.GrantRow) (enginehost.ProofAccess, error)
	Deployment fleetproof.Deployment
	Approve    func(context.Context, fleetproof.Occurrence, *fv.FleetRequest) (enginehost.ProofApproval, error)
	Collection fleetproof.Collection
	Provider   *ProofProviderSources
	Producers  map[v1.ProofSource]fleetproof.ObservationProducer

	// Operator is the authenticated installation fence for production. It
	// excludes the separate transaction/effect pair used by injected services.
	Operator enginehost.ProofOperatorFence
	// Decision is the controller's own operator decision for each destination
	// lease. It is distinct from Operator and is never derived from readiness,
	// a lease or a target. A nil Decision refuses the exercise fence.
	Decision fleettransport.ActivityDecisionSource

	// Transaction owns the durable intent, final ownership check and exact
	// read-only lookup. Only the fenced first attempt may call Effect. An
	// uncertain reply requires reconciliation, never a second effect.
	Transaction func(ProofEffect) enginehost.ProofLossOperator
	Effect      ProofEffect

	// Deliver attaches only the protected read side to an already authorized
	// verification channel. The controller retains the writer and alias key.
	Verifier fleetproof.PublicationSink
	Deliver  func(context.Context, fleetproof.Publications, fleetproof.PublicationSink) error
}

// ProofEffect invokes the existing private operator on one exact attempt.
type ProofEffect func(context.Context, fleetproof.Intervention) (*v1.ProofObservation, error)

// installProof is optional. An explicitly requested but incomplete composition
// cannot fall back to an unrelated installation or disable ordinary services.
// A composition without exercise ports is refused in Unavailable with the
// inputs it lacks, so the refusal is visible without blocking ordinary work.
func installProof(
	ctx context.Context,
	state ControllerState,
	out *ControllerServices,
	connections ProductionConnections,
) {
	gap := proofCompositionGap(connections)
	if connections.Exercise == nil {
		out.Unavailable["proof"] = gap
		return
	}
	out.Proof = nil
	var err error
	out.Proof, err = productionProof(ctx, state, out.InstalledServices, connections)
	if err != nil {
		cause := fleetproof.ErrUnavailable
		if gap != nil {
			cause = gap
		}
		out.Unavailable["proof"] = cause
	}
}

// proofCompositionGap names every production input the proof installation
// lacks, or returns nil when none is missing. Each error wraps ErrUnavailable.
func proofCompositionGap(connections ProductionConnections) error {
	var missing []string
	if connections.Exercise == nil {
		missing = append(
			missing,
			"Exercise (ProofServicePorts: the private exercise selection, operation journal, operator fence, plans and alias key)",
		)
	}
	in := connections.Authority
	if in.Session == nil {
		missing = append(missing, "Authority.Session (authenticated operator session lineage)")
	}
	if in.Installed == nil {
		missing = append(missing, "Authority.Installed (deployment generation custody)")
	}
	if in.Safety == nil {
		missing = append(missing, "Authority.Safety (live price and permission for each occurrence)")
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf(
		"%w: production connections do not supply %s",
		fleetproof.ErrUnavailable,
		strings.Join(missing, "; "),
	)
}

func (p ProofServicePorts) install(ctx context.Context, state ControllerState) (*enginehost.ProofInstallation, error) {
	if ctx.Err() != nil || fleetinstall.Missing(state.Clock) || state.StateDir == "" {
		return nil, fleetproof.ErrUnavailable
	}
	if fleetinstall.Missing(p.Collection) ||
		p.Deliver == nil || fleetinstall.Missing(p.Verifier) {
		return nil, fleetproof.ErrUnavailable
	}
	p.Plans = snapshotPlans(p.Plans)
	producers := p.snapshotProducers()
	if producers == nil {
		return nil, fleetproof.ErrUnavailable
	}
	installation := enginehost.ProofInstallation{
		Plans: p.Plans, AliasKey: p.AliasKey, Access: p.Access, Approve: p.Approve, Deployment: p.Deployment,
		Open: func(ctx context.Context, id string) (enginehost.ProofCursor, error) {
			if !slices.ContainsFunc(p.Plans, func(plan enginehost.ProofPlan) bool { return plan.ExerciseID == id }) {
				return enginehost.ProofCursor{}, fleetproof.ErrUnavailable
			}
			cursor := &serviceCursor{clock: state.Clock, id: id, collection: p.Collection, producers: producers}
			return cursor.open(ctx)
		},
	}
	p.bindObservers(&installation)
	p.bindLoss(&installation)
	if !installation.Valid() {
		return nil, fleetproof.ErrUnavailable
	}
	if err := p.Deliver(
		ctx,
		proofPublications{fleetproof.ReceiptReader{StateDir: filepath.Join(state.StateDir, "fleet-proof")}},
		p.Verifier,
	); err != nil {
		return nil, fleetproof.ErrUnavailable
	}
	return &installation, nil
}

func (p ProofServicePorts) bindObservers(installation *enginehost.ProofInstallation) {
	if publisher, ok := p.Deployment.(*receiptPublisher); ok {
		installation.Sealer = publisher
	}
	if collection, ok := p.Collection.(*ProofCollection); ok {
		installation.Work = make(fleettransport.WorkObserver)
		for request := range collection.requests {
			installation.Work[request] = collection.recordWork
		}
		installation.Refusal = collection.observeRefusal
	}
}

func (p ProofServicePorts) snapshotProducers() map[v1.ProofSource]fleetproof.ObservationProducer {
	producers := make(map[v1.ProofSource]fleetproof.ObservationProducer)
	for _, source := range []v1.ProofSource{
		v1.ProofSource_PROOF_SOURCE_DESTINATION, v1.ProofSource_PROOF_SOURCE_TEST_REPORT,
		v1.ProofSource_PROOF_SOURCE_PROVIDER, v1.ProofSource_PROOF_SOURCE_BILLING,
		v1.ProofSource_PROOF_SOURCE_COLLECTOR, v1.ProofSource_PROOF_SOURCE_ORIGIN, v1.ProofSource_PROOF_SOURCE_POLICY,
	} {
		if p.Provider != nil && (source == providerSource || source == billingSource) {
			if p.Provider.Read == nil || p.Provider.Class == "" {
				return nil
			}
			producers[source] = p.Provider.producer(source)
			continue
		}
		if p.Producers[source] == nil {
			return nil
		}
		producers[source] = p.Producers[source]
	}
	if p.Provider != nil {
		policy := producers[policySource]
		budget := p.Provider.producer(policySource)
		producers[policySource] = func(ctx context.Context, cut fleetproof.CollectionCut) (fleetproof.ObservationBatch, error) {
			batch, err := policy(ctx, cut)
			costs, readErr := budget(ctx, cut)
			if costs.Cut != cut || readErr != nil {
				return batch, fleetproof.ErrUnavailable
			}
			batch.Facts = slices.Concat(batch.Facts, costs.Facts)
			slices.SortStableFunc(batch.Facts, func(a, b *v1.ProofObservation) int {
				return a.GetObserved().AsTime().Compare(b.GetObserved().AsTime())
			})
			return batch, err
		}
	}
	return producers
}

// Hide even the controller filesystem selector from the delivery adapter.
type proofPublications struct{ fleetproof.Publications }

func snapshotPlans(plans []enginehost.ProofPlan) []enginehost.ProofPlan {
	result := slices.Clone(plans)
	for i, plan := range plans {
		scenario := &result[i].Scenario
		scenario.Ref = proto.CloneOf(scenario.Ref)
		scenario.Tuple = proto.CloneOf(scenario.Tuple)
		scenario.Bindings = make(map[string]fleet.Binding, len(plan.Scenario.Bindings))
		for name, binding := range plan.Scenario.Bindings {
			binding.Submitted = proto.CloneOf(binding.Submitted)
			binding.Provenance = proto.CloneOf(binding.Provenance)
			binding.Prior = slices.Clone(binding.Prior)
			for j, item := range binding.Prior {
				binding.Prior[j] = proto.CloneOf(item)
			}
			binding.Selection.Edits = slices.Clone(binding.Selection.Edits)
			binding.Keys = slices.Clone(binding.Keys)
			for j, key := range binding.Keys {
				binding.Keys[j] = proto.CloneOf(key)
			}
			binding.Reproduces = proto.CloneOf(binding.Reproduces)
			binding.Argv = slices.Clone(binding.Argv)
			binding.Files = slices.Clone(binding.Files)
			minimum := binding.Minimum.Wire()
			binding.Minimum = fleet.Dimensions{
				CPUCores:  minimum.CpuCores,
				RAMBytes:  minimum.RamBytes,
				GPUCount:  minimum.GpuCount,
				VRAMBytes: minimum.VramBytes,
			}
			binding.Origin = proto.CloneOf(binding.Origin)
			binding.Runner = proto.CloneOf(binding.Runner)
			binding.Capabilities = proto.CloneOf(binding.Capabilities)
			binding.Policy = proto.CloneOf(binding.Policy)
			scenario.Bindings[name] = binding
		}
	}
	return result
}

// The exercise driver consumes each cut before calling Next. Serialize
// reads and notification handling so a producer cannot straddle two cuts.
type serviceCursor struct {
	mu         sync.Mutex
	clock      clock.Clock
	id         string
	collection fleetproof.Collection
	producers  map[v1.ProofSource]fleetproof.ObservationProducer
	cut        fleetproof.CollectionCut
	fresh      fleet.Freshness
}

func (c *serviceCursor) current(cut fleetproof.CollectionCut, f fleet.Freshness) bool {
	now := c.clock.Now()
	return cut.ExerciseID == c.id && cut.Generation != 0 && f.Authenticated && !f.ObservedAt.IsZero() &&
		!now.Before(f.ObservedAt) && now.Before(f.ValidUntil)
}

func (c *serviceCursor) open(ctx context.Context) (enginehost.ProofCursor, error) {
	cut, fresh, err := c.collection.Open(ctx, c.id)
	if err != nil || !c.current(cut, fresh) {
		return enginehost.ProofCursor{}, fleetproof.ErrUnavailable
	}
	c.cut, c.fresh = cut, fresh
	var order enginehost.ProofOrder
	if log, ok := c.collection.(*ProofCollection); ok {
		order = func(facts []*v1.ProofObservation) error {
			c.mu.Lock()
			defer c.mu.Unlock()
			if log.Order(c.cut, facts) != nil {
				return fleetproof.ErrUnavailable
			}
			return nil
		}
	}
	return enginehost.ProofCursor{
		Order:      order,
		ExerciseID: c.id, Freshness: fresh, Next: c.next,
		Sources: enginehost.ProofSources{
			Destination: c.read(v1.ProofSource_PROOF_SOURCE_DESTINATION),
			Tests:       c.read(v1.ProofSource_PROOF_SOURCE_TEST_REPORT),
			Provider:    c.read(v1.ProofSource_PROOF_SOURCE_PROVIDER),
			Billing:     c.read(v1.ProofSource_PROOF_SOURCE_BILLING),
			Collector:   c.read(v1.ProofSource_PROOF_SOURCE_COLLECTOR),
			Origin:      c.read(v1.ProofSource_PROOF_SOURCE_ORIGIN),
			Policy:      c.read(v1.ProofSource_PROOF_SOURCE_POLICY),
		},
	}, nil
}

func (c *serviceCursor) read(source v1.ProofSource) enginehost.ProofRead {
	return func(ctx context.Context, exercise string) ([]*v1.ProofObservation, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.id != exercise || !c.current(c.cut, c.fresh) {
			return nil, fleetproof.ErrUnavailable
		}
		batch, err := c.producers[source](ctx, c.cut)
		if batch.Cut != c.cut || !c.current(c.cut, c.fresh) {
			return nil, fleetproof.ErrUnavailable
		}
		for _, fact := range batch.Facts {
			if fact.GetSource() != source {
				return nil, fleetproof.ErrUnavailable
			}
		}
		if errors.Is(err, fleetproof.ErrSourceGap) && c.cut.Generation > 1 {
			return batch.Facts, fleetproof.ErrSourceGap
		}
		if err != nil {
			return batch.Facts, fleetproof.ErrUnpublished
		}
		return batch.Facts, nil
	}
}

func (c *serviceCursor) next(ctx context.Context, exercise string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if exercise != c.id {
		return false, fleetproof.ErrUnavailable
	}
	next, fresh, more, err := c.collection.Next(ctx, c.cut)
	if err != nil {
		return false, fleetproof.ErrUnavailable
	}
	if !more {
		return false, nil
	}
	if !c.current(next, fresh) || next.Generation <= c.cut.Generation {
		return false, fleetproof.ErrUnavailable
	}
	c.cut, c.fresh = next, fresh
	return true, nil
}
