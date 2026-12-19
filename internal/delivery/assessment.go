// Package delivery models the evidence behind a delivery independently of
// workflow stages. This experiment has no authority to release a change.
package delivery

import (
	"context"
	"errors"
)

// Errors distinguish incomplete input, a stale revision and absent evidence.
var (
	ErrInvalid = errors.New("incomplete delivery evidence")
	ErrStale   = errors.New("delivery evidence changed")
	ErrMissing = errors.New("delivery evidence unavailable")
)

// Measurement names one compatible sample within a delivery. The controller
// pins the recipe, candidate, complete input manifest (including toolchain and
// environment), and sample identity. An independent sample has a distinct ID.
// Unknown identities are ineligible for sharing.
type Measurement struct {
	Delivery  string
	Candidate string
	Recipe    string
	Inputs    string
	Sample    string
}

// Observation records a completed measurement, regardless of whether it
// supports a particular assertion. Artifact identifies the retained capture.
type Observation struct {
	Measurement
	Attempt  string
	Producer string
	Artifact string
}

// Claim names the exact accepted assertion and its intended target. Include
// the target in Inputs too when the measurement depends on it.
type Claim struct {
	Measurement
	ID        string
	Agreement string
	Assertion string
	Target    string
}

// Verdict keeps missing or conflicting evidence distinct from a failed assertion.
type Verdict string

// Outcomes of a judgment about one assertion.
const (
	Supported     Verdict = "supported"
	Refuted       Verdict = "refuted"
	Missing       Verdict = "missing"
	Contradictory Verdict = "contradictory"
)

// Decision cites the observed attempt and names the independent reviewer.
// Both supported and unsupported conclusions must have a reason.
type Decision struct {
	Attempt  string
	Reviewer string
	Verdict  Verdict
	Reason   string
}

// Assessment binds an independently revisable claim to its evidence.
// A nil observation needs measurement. A nil decision awaits judgment.
// Withdrawal retains the previous revision for inspection.
type Assessment struct {
	Claim       Claim
	Revision    int64
	Withdrawn   string
	Observation *Observation
	Decision    *Decision
}

// Ledger is internal to an authorized controller. Revision zero on Read
// selects current state. Revisions start at one and advance on every change
// of claim or withdrawal. Decisions can only be added to the current revision.
type Ledger interface {
	Bind(ctx context.Context, claim Claim, previous int64) error
	Withdraw(ctx context.Context, delivery, id string, previous int64, reason string) error
	Record(ctx context.Context, observation Observation) error
	Read(ctx context.Context, delivery, id string, revision int64) (Assessment, error)
	Decide(ctx context.Context, delivery, id string, revision int64, decision Decision) error
}
