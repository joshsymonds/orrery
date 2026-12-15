package fleetproof

import (
	"context"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// CollectionCut is a durable controller high-water mark. Generation increases
// within one exercise, including across restarts. All producers read the same
// immutable cut until the controller consumes a change notification.
type CollectionCut struct {
	ExerciseID string
	Generation uint64
}

// Collection owns durable cut selection and notifications. Next waits for a
// committed successor to after, or returns false at terminal collection.
// Neither operation may cause a submission or replay a provider action.
type Collection interface {
	Open(context.Context, string) (CollectionCut, fleet.Freshness, error)
	Next(ctx context.Context, after CollectionCut) (CollectionCut, fleet.Freshness, bool, error)
}

// ObservationBatch is attributed by the authenticated service adapter, never
// by the exercise. The adapter binds its existing restricted channel to the
// expected peer and occurrence before admitting even an empty snapshot.
type ObservationBatch struct {
	Cut   CollectionCut
	Facts []*v1.ProofObservation
}

// ObservationProducer reads only its service's private evidence. The controller
// keeps raw observations local. No journal or intervention authority travels
// over this port.
type ObservationProducer func(context.Context, CollectionCut) (ObservationBatch, error)

// Publications is the entire read capability for the authorized verifier.
// Current reads independently projected deployment pins. Delivery must bind
// the existing authenticated channel to the approved host, preserve protected
// origin and immutable bytes, and advance latest only after durable import.
type Publications interface {
	Reader
	Deployment
}

// PublicationSink is pre-bound to the authorized verifier on the established
// authenticated service connection. Only the controller's delivery adapter
// holds this capability. The receiver fences stale generations, verifies
// origin and digest, and commits in sequence before acknowledging. Invalidate
// retires pins before a deployment changes, preserving historical receipts.
type PublicationSink interface {
	Invalidate(ctx context.Context, generation uint64, scenario *v1.FleetScenarioRef) error
	Project(ctx context.Context, generation uint64, scenario *v1.FleetScenarioRef, projected *v1.ProofTuple) error
	Publish(ctx context.Context, generation, sequence uint64, sealed Receipt) error
}
