// Package delivery models the evidence behind a delivery independently of
// workflow stages. This experiment has no authority to release a change.
package delivery

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Errors distinguish incomplete input, a stale revision and absent evidence.
var (
	ErrInvalid = errors.New("incomplete delivery evidence")
	ErrStale   = errors.New("delivery evidence changed")
	ErrMissing = errors.New("delivery evidence unavailable")
	ErrStarted = errors.New("reconcile the recorded attempt before further work")
	ErrCorrupt = errors.New("delivery capture differs from its digest")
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
// supports a particular assertion. Artifact is the SHA-256 digest of the retained capture bytes.
type Observation struct {
	Measurement
	Attempt  string
	Producer string
	Artifact string
}

// Claim names the exact accepted assertion and its intended target. Include
// the target in Inputs too when the measurement depends on it.
type Claim struct {
	// The controller pins the complete sets of writers and independent reviewers.
	Authors   []string
	Reviewers []string
	Measurement
	ID        string
	Agreement string
	Assertion string
	Target    string
}

// Clone gives an external reviewer a private assignment.
func (c Claim) Clone() Claim {
	c.Authors = slices.Clone(c.Authors)
	c.Reviewers = slices.Clone(c.Reviewers)
	return c
}

// Equal compares the complete claim. Assignments are sets.
func (c Claim) Equal(other Claim) bool {
	return c.Measurement == other.Measurement && c.ID == other.ID && c.Agreement == other.Agreement &&
		c.Assertion == other.Assertion && c.Target == other.Target &&
		samePeople(c.Authors, other.Authors) && samePeople(c.Reviewers, other.Reviewers)
}

func samePeople(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if slices.Equal(a, b) {
		return true
	}
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// ValidAssignment refuses ambiguous principals and self-review by any author.
func (c Claim) ValidAssignment() bool {
	if len(c.Authors) == 0 || len(c.Reviewers) == 0 {
		return false
	}
	seen := make(map[string]bool, len(c.Authors)+len(c.Reviewers))
	for _, group := range [][]string{c.Authors, c.Reviewers} {
		for _, person := range group {
			if person == "" || strings.TrimSpace(person) != person || seen[person] {
				return false
			}
			seen[person] = true
		}
	}
	return true
}

// Assigned checks the reviewer against this revision's independent assignments.
func (c Claim) Assigned(reviewer string) bool {
	return c.ValidAssignment() && slices.Contains(c.Reviewers, reviewer)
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
	Attempt  string  `json:"attempt"`
	Reviewer string  `json:"reviewer"`
	Verdict  Verdict `json:"verdict"`
	Reason   string  `json:"reason"`
}

// Edit identifies the controller-authorized change of claim. Previous is zero
// for a new claim, otherwise the exact revision being replaced.
type Edit struct {
	Previous int64
	Actor    string
	Reason   string
}

// Finding is one reviewer's immutable judgment with the original filing time.
type Finding struct {
	Decision
	DecidedAt time.Time `json:"decidedAt"`
}

// Assessment binds an independently revisable claim to its evidence.
// A start without an observation needs reconciliation, never an implicit
// retry. Each missing reviewer still owes a judgment.
// Withdrawal retains the previous revision for inspection.
type Assessment struct {
	Claim            Claim
	Revision         int64
	Withdrawn        bool
	ChangedBy        string
	Reason           string
	ChangedAt        time.Time
	ObservedAt       *time.Time
	DecisionRevision int64
	Started          *Attempt
	Observation      *Observation
	Decisions        map[string]Finding
}

// Ledger is internal to an authorized controller. Revision zero on Read
// selects current state. Revisions start at one and advance on every change
// of claim or withdrawal. Decisions can only be added to the current revision.
type Ledger interface {
	Bind(ctx context.Context, claim Claim, edit Edit) error
	Withdraw(ctx context.Context, delivery, id string, edit Edit) error
	Record(ctx context.Context, observation Observation) error
	Read(ctx context.Context, delivery, id string, revision int64) (Assessment, error)
	Decide(ctx context.Context, delivery, id string, revision int64, decision Decision) error
}
