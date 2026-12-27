// Package selection says which accepted work should ship next to one destination of one repository, and when.
//
// It reads the released records of every Design, the project's policy, the owner's instructions and what the responsible
// models named, and it writes nothing. The same Input always gives the same answer. A caller persists the State that
// Decide returns before it acts on the Decision, and calls Validate again immediately before each external effect.
//
// A Decision is about timing and membership. It is never authority to publish, and it is not acceptance of an assembly.
package selection

import (
	"errors"
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ErrInvalid reports an Input that cannot be decided, such as a policy without a version or an unknown time zone.
var ErrInvalid = errors.New("selection: invalid input")

// ErrBatch reports a batch that is not the one frozen in the State.
var ErrBatch = errors.New("selection: not the frozen batch")

// Target is one destination of one repository. Each Target has its own State.
type Target struct {
	Repository  string `json:"repository"`
	Destination string `json:"destination"`
}

// ChangeRef names a Change of a Design.
type ChangeRef struct {
	Design string `json:"design"`
	Change string `json:"change"`
}

// Scope limits a policy or an instruction. An empty field matches anything. A Change needs its Design.
type Scope struct {
	Repository  string `json:"repository,omitempty"`
	Destination string `json:"destination,omitempty"`
	Design      string `json:"design,omitempty"`
	Change      string `json:"change,omitempty"`
}

// Window is a daily interval in which effects may start. An End at or before Start is on the following day.
type Window struct {
	// Days are the days on which the window opens, as "mon" to "sun". None means every day.
	Days []string `json:"days,omitempty"`
	// Start and End are wall times, as "09:00".
	Start string `json:"start"`
	End   string `json:"end"`
	// Zone is an IANA time zone. Empty means UTC.
	Zone string `json:"zone,omitempty"`
}

// Policy is the project's versioned settings for the targets in its scope. The most specific applicable policy is used
// whole. Without one, work never waits, batches have no limit, every hour is open and no publisher is defined.
type Policy struct {
	Version string `json:"version"`
	// Scope may name a repository and a destination.
	Scope Scope `json:"scope,omitzero"`
	// Publisher names how the project publishes to the target. Empty means undefined, which blocks effects.
	Publisher string `json:"publisher,omitempty"`
	// WaitSeconds is the longest that ready work waits for a companion named for it. Zero never waits.
	WaitSeconds int64 `json:"waitSeconds,omitempty"`
	// Limit is the most entries in one batch. Zero means no limit.
	Limit int `json:"limit,omitempty"`
	// Ceiling bounds every limit, including an instruction's, by what the project can establish. Zero is none.
	Ceiling int      `json:"ceiling,omitempty"`
	Windows []Window `json:"windows,omitempty"`
}

// Instruction is one owner instruction, as the responsible model interpreted it and the controller recorded it. For each
// setting the most specific scope wins, and then the latest instruction. Every hold in force applies.
type Instruction struct {
	ID string `json:"id"`
	// Authority refers to the owner's decision. Without it a hold still applies and nothing else does.
	Authority string    `json:"authority,omitempty"`
	Text      string    `json:"text,omitempty"`
	At        time.Time `json:"at"`
	// From and Until bound the instruction. Zero is unbounded. Until is the first instant it no longer applies.
	From  time.Time `json:"from,omitzero"`
	Until time.Time `json:"until,omitzero"`
	Scope Scope     `json:"scope,omitzero"`

	Hold        bool     `json:"hold,omitempty"`
	WaitSeconds *int64   `json:"waitSeconds,omitempty"`
	Limit       *int     `json:"limit,omitempty"`
	Windows     []Window `json:"windows,omitempty"`
	// IgnoreWindows is an exception that lets work ship outside the windows.
	IgnoreWindows bool `json:"ignoreWindows,omitempty"`
}

// Grant bounds the publication authority of a Design at a destination. The latest applicable Grant replaces what the
// Design's records grant there, so an expired or revoked one blocks even a destination that the agreement names.
type Grant struct {
	ID     string `json:"id"`
	Design string `json:"design"`
	// Candidate limits the grant to one Candidate. Empty covers the Design.
	Candidate   string    `json:"candidate,omitempty"`
	Destination string    `json:"destination"`
	At          time.Time `json:"at"`
	// Expires is the first instant without authority. Zero never expires.
	Expires time.Time `json:"expires,omitzero"`
	Revoked bool      `json:"revoked,omitempty"`
}

// RelationKind says how one Change bears on another.
type RelationKind string

const (
	// Requires means Of ships only with With or after it. It never times out. Record both directions for work that must
	// ship together.
	Requires RelationKind = "requires"
	// Companion means Of may wait for With until Of's own deadline.
	Companion RelationKind = "companion"
	// Conflicts means that the two cannot share a batch, in either direction.
	Conflicts RelationKind = "conflicts"
)

// Relation is an attributed judgement about two Changes. Selection never infers one.
type Relation struct {
	Kind RelationKind `json:"kind"`
	Of   ChangeRef    `json:"of"`
	With ChangeRef    `json:"with"`
	// Source refers to the record of the judgement.
	Source string `json:"source"`
	Reason string `json:"reason,omitempty"`
	// Expected is when a companion should be ready. Zero means unknown.
	Expected time.Time `json:"expected,omitzero"`
}

// Input is everything a decision depends on.
type Input struct {
	// Delegated identifies Designs whose Shipper can choose a method at this target.
	Delegated []string
	Now       time.Time
	Target    Target
	// Designs are full records, with their history, of every Design that may share the target. A closed Design still
	// shows what it published.
	Designs      []*v1.Design
	Policies     []Policy
	Instructions []Instruction
	Grants       []Grant
	Relations    []Relation
	// Met are required Changes that the caller found published, by a closed Design or at another destination.
	Met []ChangeRef
	// Excused are members of the frozen batch that await nothing at this target. They are in it for its other
	// destinations.
	Excused []Covered
	// State is what the last Decide or Finish for this target returned. It is zero the first time.
	State State
}

// State is what a target must remember. It survives a JSON round trip.
type State struct {
	Target Target `json:"target"`
	// Sequence numbers the batches of the target.
	Sequence int64       `json:"sequence"`
	Ready    []Readiness `json:"ready,omitempty"`
	// Batch is the frozen batch, until Finish.
	Batch   *Batch    `json:"batch,omitempty"`
	Shipped []Shipped `json:"shipped,omitempty"`
}

// Readiness is when a Design's revision was first ready, and the deadline fixed then. A deadline only moves earlier.
type Readiness struct {
	Design   string    `json:"design"`
	Revision string    `json:"revision"`
	At       time.Time `json:"at"`
	Deadline time.Time `json:"deadline"`
}

// Shipped is a Change that a finished batch released to the target.
type Shipped struct {
	Design   string `json:"design"`
	Change   string `json:"change"`
	Revision string `json:"revision"`
}

// Batch is a frozen selection. Its membership never changes.
type Batch struct {
	ID       string    `json:"id"`
	FrozenAt time.Time `json:"frozenAt"`
	Members  []Member  `json:"members"`
	Why      string    `json:"why"`
}

// Member is one accepted revision, with every Candidate it satisfies.
type Member struct {
	Revision string    `json:"revision"`
	Covers   []Covered `json:"covers"`
	ReadyAt  time.Time `json:"readyAt"`
	Deadline time.Time `json:"deadline"`
}

// Covered is a Candidate and the Changes it contains. Candidate is empty before submission.
type Covered struct {
	Design    string   `json:"design"`
	Candidate string   `json:"candidate,omitempty"`
	Changes   []string `json:"changes"`
}

// Action is what the timing rules call for now.
type Action string

const (
	// Idle means that nothing is ready.
	Idle Action = "idle"
	// Waiting means that ready work waits for a named companion until Wake at the latest.
	Waiting Action = "waiting"
	// Blocked means that ready or frozen work cannot proceed. Wake is zero unless time alone can change that.
	Blocked Action = "blocked"
	// Scheduled means that a batch is frozen and its effects may start at Wake.
	Scheduled Action = "scheduled"
	// Proceed means that a batch is frozen and timing permits its effects now.
	Proceed Action = "proceed"
)

// Decision explains what to do for the target.
type Decision struct {
	Target Target    `json:"target"`
	At     time.Time `json:"at"`
	Action Action    `json:"action"`
	Why    string    `json:"why"`
	// Wake is when time alone may next change the decision. Zero means that only a new record can.
	Wake  time.Time `json:"wake,omitzero"`
	Batch *Batch    `json:"batch,omitempty"`
	// Rules are the settings in force for the batch, or for the oldest eligible work.
	Rules      []Rule              `json:"rules,omitempty"`
	Companions []CompanionDecision `json:"companions,omitempty"`
	Queue
}

// Rule is one resolved setting and where it came from.
type Rule struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

// CompanionDecision says whether a named companion holds back the oldest eligible work.
type CompanionDecision struct {
	Relation Relation `json:"relation"`
	Waiting  bool     `json:"waiting"`
	Why      string   `json:"why"`
}

// Queue is the work of every Design for one target.
type Queue struct {
	// Ready is independently accepted work with its mandatory checks passed, oldest first. Its blockers can still
	// prevent selection.
	Ready []Entry `json:"ready,omitempty"`
	// Coming is authorized work that is not ready.
	Coming []Entry `json:"coming,omitempty"`
	// Obligations is what each open Design of the repository still owes, at any destination.
	Obligations []Obligation `json:"obligations,omitempty"`
}

// Entry is one piece of work in the queue.
type Entry struct {
	Covers   []Covered `json:"covers"`
	Revision string    `json:"revision,omitempty"`
	// Phase is the phase the controller recorded for the Change.
	Phase    string    `json:"phase,omitempty"`
	ReadyAt  time.Time `json:"readyAt,omitzero"`
	Deadline time.Time `json:"deadline,omitzero"`
	// Expected is the arrival a relation named. Uncertain says why the arrival or a past publication is not known.
	Expected     time.Time    `json:"expected,omitzero"`
	Uncertain    string       `json:"uncertain,omitempty"`
	Dependencies []Dependency `json:"dependencies,omitempty"`
	Blockers     []Blocker    `json:"blockers,omitempty"`
}

// Dependency is a required Change and whether this target already has it.
type Dependency struct {
	On     ChangeRef `json:"on"`
	Met    bool      `json:"met"`
	Source string    `json:"source"`
	Reason string    `json:"reason,omitempty"`
}

// BlockerKind names what kind of record can remove a Blocker.
type BlockerKind string

const (
	// BlockedWork is unfinished engineering.
	BlockedWork BlockerKind = "work"
	// BlockedReview is a missing, negative or inconclusive Review.
	BlockedReview BlockerKind = "review"
	// BlockedCheck is a pending or failed mandatory check.
	BlockedCheck BlockerKind = "check"
	// BlockedAgreement is work not assessed against the current agreement, or not the current work of its Changes.
	BlockedAgreement BlockerKind = "agreement"
	// BlockedScope is a Candidate that contains a Change agreed only through acceptance.
	BlockedScope BlockerKind = "scope"
	// BlockedExecution is a paused or closed Design.
	BlockedExecution BlockerKind = "execution"
	// BlockedAuthority is a missing, revoked or expired publication grant.
	BlockedAuthority BlockerKind = "authority"
	// BlockedPublisher is a target for which the policy defines no publisher.
	BlockedPublisher BlockerKind = "publisher"
	// BlockedHold is an owner hold.
	BlockedHold BlockerKind = "hold"
	// BlockedWindow is a closed window.
	BlockedWindow BlockerKind = "window"
	// BlockedDependency is a required Change that is neither eligible nor published.
	BlockedDependency BlockerKind = "dependency"
	// BlockedConflict is work that cannot share a batch.
	BlockedConflict BlockerKind = "conflict"
	// BlockedLimit is work that must ship together and exceeds the batch limit.
	BlockedLimit BlockerKind = "limit"
	// BlockedMember is a member of a frozen batch that is no longer the accepted work it froze.
	BlockedMember BlockerKind = "member"
	// BlockedBase is a target that moved after the assembly was accepted.
	BlockedBase BlockerKind = "base"
)

// Blocker is one reason that work cannot be selected or published.
type Blocker struct {
	Kind   BlockerKind `json:"kind"`
	Detail string      `json:"detail"`
}

// revoked ends the detail of a grant that its owner took back.
const revoked = " is revoked"

// Needs is what only a decision supplies to end the blocker, or nothing when it can end by itself or an owner set it on
// purpose, as a hold or a revoked grant is.
func (b Blocker) Needs() string {
	switch {
	case b.Kind == BlockedPublisher:
		return string(b.Kind)
	case b.Kind == BlockedAuthority && !strings.HasSuffix(b.Detail, revoked):
		return "grant"
	}
	return ""
}

// Owed is what an Obligation asks for.
type Owed string

const (
	// OwedAcceptance is acceptance of a Change agreed only that far.
	OwedAcceptance Owed = "acceptance"
	// OwedRelease is publication of a Change to a destination, which is empty until one is granted.
	OwedRelease Owed = "release"
	// OwedFulfillment is the Director's own decision on the Design, which no batch makes.
	OwedFulfillment Owed = "fulfillment"
)

// Obligation is one thing a Design still owes.
type Obligation struct {
	Design      string `json:"design"`
	Change      string `json:"change,omitempty"`
	Owed        Owed   `json:"owed"`
	Destination string `json:"destination,omitempty"`
	// Batch is the frozen batch that would settle it.
	Batch string `json:"batch,omitempty"`
}

// Effect is an external effect about to start.
type Effect struct {
	Batch string
	// AcceptedBase is the target revision that the accepted assembly was built on, and ObservedBase is the one just read
	// back. Leave both empty for a target without a base.
	AcceptedBase string
	ObservedBase string
}

// RefusedError reports that an effect must not start now.
type RefusedError struct {
	Blockers []Blocker
	// Wake is when time alone may remove the blockers. Zero means that only a new record can.
	Wake time.Time
}

func (e *RefusedError) Error() string {
	why := make([]string, 0, len(e.Blockers))
	for _, b := range e.Blockers {
		why = append(why, string(b.Kind)+": "+b.Detail)
	}
	text := "selection: effect refused: " + strings.Join(why, "; ")
	if !e.Wake.IsZero() {
		text += "; next opening " + e.Wake.Format(time.RFC3339)
	}
	return text
}

// Outcome is how a frozen batch ended.
type Outcome string

const (
	// Released means that publication of the whole batch to the target was confirmed.
	Released Outcome = "released"
	// Dissolved gives up the batch, for a conflict or a superseded member. Its members keep their first readiness and
	// their deadlines.
	Dissolved Outcome = "dissolved"
)
