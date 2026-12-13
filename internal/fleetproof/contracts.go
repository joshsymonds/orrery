// Package fleetproof defines the controller-private exercise and receipt boundaries.
// Nothing in an exercise is authority to dispatch, collect or interrupt work.
package fleetproof

import (
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Version identifies the sealed FleetExercise encoding, not the fleet protocol.
const Version = 1

// Scenario is private to the operator and normal work adapters. Bindings are
// keyed by the tuple's workload IDs; they never belong to FleetExercise.
type Scenario struct {
	Ref      *v1.FleetScenarioRef
	Tuple    *v1.ProofTuple
	Bindings map[string]fleet.Binding `json:"-"`
}

// Occurrence identifies a durable submission, including across lost replies.
// A resubmission is a distinct occurrence, not a retry of Submit.
type Occurrence struct {
	ExerciseID string
	WorkloadID string
	RequestID  string
}

// Intervention identifies one operation on one exact attempt. FenceID names
// the ownership snapshot to recheck atomically, not an authorization token.
type Intervention struct {
	Occurrence
	InterventionID string
	FenceID        string
	LeaseID        string
	GrantID        string
	HolderID       string
	AttemptID      string
	Machine        *fleetv1.FleetMachine
	InstanceID     string
}

// Receipt carries the exact deterministic protobuf bytes of a redacted
// FleetExercise. Ref.Sha256 is lowercase hex over Bytes, never over a rendering.
type Receipt struct {
	Ref   *v1.FleetReceiptRef
	Bytes []byte
}

// ErrAbsent is only for genuine absence, never a dangling latest, incomplete
// publication, access failure, integrity error or an inapplicable receipt.
var ErrAbsent = errors.New("no fleet proof receipt")

// Trace is the read-side join after integrity and origin checks. Current must
// be obtained independently of the exercise, even for a contribution check.
type Trace struct {
	Ref      *v1.FleetReceiptRef
	Exercise *v1.FleetExercise
	Current  *v1.ProofTuple
}

// Outcome distinguishes missing evidence from contradictions. Contradictions
// dominate missing evidence. The zero value cannot certify a trace.
type Outcome uint8

// Only Proven satisfies an obligation.
const (
	Incomplete Outcome = iota
	Contradictory
	Proven
)

// Finding points to safe, inspectable evidence instead of embedding raw errors.
type Finding struct {
	Outcome       Outcome
	Code          string
	WorkloadID    string
	RequestID     string
	RecordID      string
	ObservationID string
}

// Verdict combines findings for one check or the whole trace.
type Verdict struct {
	Outcome  Outcome
	Findings []Finding
}

// ValidateLinks applies the journal's link rules without constructing an
// executable request from the projection. It does not check completeness,
// provenance, uniqueness across requests or independent observations.
func ValidateLinks(history *v1.ProofHistory) error {
	if history.GetRequestId() == "" {
		return errors.New("missing proof request identity")
	}
	journal := fleet.History{
		Request: &fleetv1.FleetRequest{RequestId: history.RequestId},
		Records: history.Records,
	}
	if err := journal.ValidateLinks(); err != nil {
		return fmt.Errorf("proof history: %w", err)
	}
	return nil
}
