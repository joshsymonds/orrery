package store

import (
	"context"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// RulingJournal is separate from the R1 Journal. The transaction boundary is
// here because only the controller knows GrantRow and operator HoldRow.
// Implementations compare all supplied heads and commit everything or nothing.
type RulingJournal interface {
	CommitFleet(context.Context, FleetCommit) error
	RestoreFleet(context.Context) (FleetRestore, error)
	ReadFleetSnapshot(context.Context, string) (fleet.BoardPage, error)
}

// FleetCommit is a single writer transaction, not a sequence of public
// Journal/AddGrant calls. ExpectedGeneration is required for reservation or
// exclusion changes; nil permits independent inbox appends. Snapshot is the
// complete redacted board, persisted before invoking the judge.
type FleetCommit struct {
	ExpectedGeneration *int64
	Intakes            []fleet.Intake
	Snapshot           *fleet.BoardPage
	Decision           *FleetDecision
	Changes            []FleetChange
	Appends            []fleet.Append
	Reserve            []GrantRow
	Release            []fleet.AttemptFence
	Reasons            []fleet.Reason
	Holds              []fleet.WardenHold
	LiftIDs            []string
	Claims             []fleet.AttemptClaim
	Finishes           []FleetFinish
	Reoffers           []FleetReoffer
}

// FleetChange advances one revision, including for cancellation and reoffer.
// PreviousAttemptID links a new offer to its predecessor without replacing R1.
type FleetChange struct {
	Expected                 fleet.RequestVersion
	State, PreviousAttemptID string
}

// FleetDecision binds the ordered actions and acknowledgements to one board.
// Each affected revision appears once even if multiple actions name it.
type FleetDecision struct {
	ID      string
	Decided time.Time
	Batch   fleet.Batch
	Targets []FleetTarget
}

// FleetTarget records the revision the decision saw and the time it spent waiting.
type FleetTarget struct {
	Version  fleet.RequestVersion
	RulingID string // R1 link, absent for diagnostic intake
	Latency  time.Duration
}

// FleetFinish points at a result appended in the same transaction. A claim
// without a result is unresolved, not an invitation to repeat the stop.
type FleetFinish struct {
	AttemptID, ClaimID, ResultID string
}

// FleetReoffer links one completed attempt to its next waiting revision.
type FleetReoffer struct {
	AttemptID, ResultID string
	Revision            int64
}

// FleetRestore is one consistent read, including reservations predating R1.
// No callback, launch, release or notification runs as part of restoration.
type FleetRestore struct {
	Generation    int64
	Queue         []FleetQueueEntry
	Histories     []fleet.History
	Grants        []GrantRow
	OperatorHolds []HoldRow
	Holds         []fleet.WardenHold
	Pending       []fleet.Reason
	Decisions     []FleetDecision
	Claims        []fleet.AttemptClaim
	Finishes      []FleetFinish
	Reoffers      []FleetReoffer
}

// FleetQueueEntry restores a queue revision alongside its R1 history or diagnostic.
type FleetQueueEntry struct {
	Version                  fleet.RequestVersion
	State, PreviousAttemptID string
	Arrived                  time.Time
	Diagnostic               *fleet.DiagnosticIntake
}

var _ RulingJournal = (*Store)(nil)

// CommitFleet refuses even a partial write until atomic reservation is installed.
func (*Store) CommitFleet(context.Context, FleetCommit) error {
	return fleet.ErrRulingsUnavailable
}

// RestoreFleet must never report an empty fleet on an unavailable read.
func (*Store) RestoreFleet(context.Context) (FleetRestore, error) {
	return FleetRestore{}, fleet.ErrRulingsUnavailable
}

// ReadFleetSnapshot must not substitute the current board for a missing one.
func (*Store) ReadFleetSnapshot(context.Context, string) (fleet.BoardPage, error) {
	return fleet.BoardPage{}, fleet.ErrRulingsUnavailable
}
