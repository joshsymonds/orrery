package fleetproof

import (
	"context"
	"io"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Operator uses authenticated controller context, not caller-supplied identity.
// Resolve checks operator authority and absence of a held grant before lookup.
type Operator interface {
	Resolve(context.Context, *v1.ExerciseFleetRequest) (Scenario, error)
}

// Admission is the ordinary Warden queue. Preflight all occurrences before
// submission. Submit returns on enqueue, not grant or completion. Reconcile
// only reads; a lost reply is not permission to call Submit again.
type Admission interface {
	Preflight(context.Context, Occurrence, fleet.Binding, *fleetv1.FleetRequest) error
	Submit(context.Context, Occurrence, fleet.Binding, *fleetv1.FleetRequest) error
	Reconcile(context.Context, Occurrence) (*fleetv1.FleetRequest, error)
}

// Observer reads the normal journal and independent sources. The exercise ID
// scopes even observations (e.g. provider lists) without a request. Observe
// returns a snapshot, not a grant, decision or substitute for history.
type Observer interface {
	ReadFleetHistory(context.Context, string) (fleet.History, error)
	Observe(ctx context.Context, exerciseID string) ([]*v1.ProofObservation, error)
}

// Disposable is the only intervention boundary. Interrupt must authorize,
// recheck fresh ownership, isolation and disposability and act under one fence.
// An ambiguous outcome requires read-only reconciliation, never replay.
type Disposable interface {
	Interrupt(context.Context, Intervention) (*v1.ProofObservation, error)
	LookupIntervention(context.Context, Intervention) (*v1.ProofObservation, error)
}

// Sealer publishes one immutable, validated redacted object per exercise.
// Origin protection is external to the bytes. Only publication advances latest.
type Sealer interface {
	Seal(context.Context, *v1.FleetExercise) (Receipt, error)
}

// Reader is local, credential-free and read-only. Latest resolves once;
// ByID never follows latest. Both check integrity before returning bytes.
type Reader interface {
	Latest(context.Context) (Receipt, error)
	ByID(ctx context.Context, receiptID string) (Receipt, error)
}

// Deployment reads protected current release, installation and deployment
// facts, not a tuple supplied by the scenario caller or copied from a receipt.
type Deployment interface {
	Current(context.Context, *v1.FleetScenarioRef) (*v1.ProofTuple, error)
}

// Driver is composed behind the private control handler, never a step tool.
type Driver interface {
	Exercise(context.Context, *v1.ExerciseFleetRequest) (*v1.ExerciseFleetResponse, error)
}

// TraceChecks compare trusted pins and check the common timeline without I/O.
type TraceChecks interface {
	Compare(exercised, current *v1.ProofTuple) Verdict
	Common(Trace) Verdict
}

// ProjectChecks run in addition to Compare and Common, never instead of them.
type ProjectChecks interface {
	Contribution(trace Trace, requirement string) Verdict
}

// Reporter writes only safe evidence and findings, never adapter errors.
type Reporter interface {
	Report(io.Writer, Trace, Verdict) error
}
