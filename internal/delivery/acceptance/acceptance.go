// Package acceptance decides whether one exact subject is accepted, names the work it still lacks and integrates
// accepted Candidates from one or several Designs for publication. It reads the controller's records and never writes
// them. A Ledger holds everything it must remember between calls, as plain JSON the controller stores with its own
// state. Nothing here starts a process other than Git, asks a model or publishes. Every decision is derived again from
// the records on each call, so a caller holds no authority by keeping an earlier Report.
package acceptance

import (
	"errors"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

var (
	// ErrInput means a required input is missing, malformed or contradicts the records. Nothing was changed.
	ErrInput = errors.New("acceptance input missing or invalid")
	// ErrStale means the subject is no longer the one that was named. Inspect it again.
	ErrStale = errors.New("acceptance subject changed")
	// ErrHeld means a Design involved is paused, withdrawn or Delivered, so no work or effect may start for it.
	ErrHeld = errors.New("execution not authorized")
	// ErrNotAccepted means the subject, or a source of it, lacks acceptance.
	ErrNotAccepted = errors.New("not accepted")
	// ErrUnfinished means a completion was reported before its result was recorded.
	ErrUnfinished = errors.New("result not recorded")
)

// Ref names a Candidate of a Design. An empty Design names a merge in the Ledger.
type Ref struct {
	Design    string `json:"design,omitempty"`
	Candidate string `json:"candidate"`
}

// Record is a Design as the controller loaded it, history included, with its store version.
type Record struct {
	Design  *v1.Design
	Version int64
}

// Evidence is what the controller recorded about Merges, which belong to no single Design. A check's attempt
// carries its Work ID. A Review and its subject carry the merge ID.
type Evidence struct {
	Attempts     []*v1.CommandAttempt
	Observations []*v1.Observation
	Reviews      []*v1.Review
	Invocations  []*v1.Invocation
}

// Inputs are the current records a decision reads. They are never modified.
type Inputs struct {
	Designs  []Record
	Evidence Evidence
}

// Environment pins the approved project environment. A new approval gets a new version.
type Environment struct {
	Host       string `json:"host"`
	Repository string `json:"repository"`
	Version    string `json:"version"`
	// preserved are earlier versions whose checks the owner kept when approving this one.
	preserved []string
}

// Policy pins the Review contract. Only historical merges have their own bounded Review.
type Policy struct {
	Bounded bool `json:"bounded"`
}

// Source pins one Candidate as its Design records it.
type Source struct {
	Ref

	Generation  int64       `json:"generation"`
	Changes     []string    `json:"changes"`
	Base        string      `json:"base"`
	Revision    string      `json:"revision"`
	Environment Environment `json:"environment"`
	Policy      Policy      `json:"policy"`
	// Version is the store version that was read. It lets a caller commit a decision only if the Design has not been
	// written since. It is not part of the subject, because an unrelated note also advances it.
	Version int64 `json:"version"`
}

// Slot is the position of a local release check in the agreement that owes it.
type Slot struct {
	Design     string `json:"design"`
	Generation int64  `json:"generation"`
	Index      int    `json:"index"`
}

// Obligation is one occurrence of a check in one environment. Designs that owe the same occurrence share it.
type Obligation struct {
	ID         string `json:"id"`
	Kind       Kind   `json:"kind"`
	Occurrence int    `json:"occurrence"`
	// Command is redacted for display. Ledger.Command resolves the original.
	Command     string `json:"command"`
	Assertion   string `json:"assertion,omitempty"`
	Host        string `json:"host"`
	Environment string `json:"environment"`
	Owed        []Slot `json:"owed,omitempty"`
	// Interface is the ID of the InterfaceCheck.
	Interface string `json:"interface,omitempty"`
	// TimeoutSeconds is the shortest limit agreed. It can change without changing what the check establishes.
	TimeoutSeconds uint32 `json:"timeoutSeconds,omitempty"`
	// Signature identifies the command occurrence without its environment.
	Signature string `json:"signature"`
}

// Subject is everything an acceptance is about.
type Subject struct {
	Ref

	Repository  string       `json:"repository"`
	Base        string       `json:"base"`
	Revision    string       `json:"revision"`
	Sources     []Source     `json:"sources"`
	Obligations []Obligation `json:"obligations"`
	Policy      Policy       `json:"policy"`
}

// Kind is what an Item establishes.
type Kind string

// The kinds of Item.
const (
	KindSubmission Kind = "submission"
	KindSource     Kind = "source"
	KindReview     Kind = "review"
	KindCheck      Kind = "check"
	KindInterface  Kind = "interface"
	KindConflict   Kind = "conflict"
)

// Standing is how an Item stands now.
type Standing string

// The standings of an Item. Only Satisfied counts toward acceptance.
const (
	Satisfied  Standing = "satisfied"
	Missing    Standing = "missing"
	Pending    Standing = "pending"
	Failed     Standing = "failed"
	Superseded Standing = "superseded"
)

// Applicability is why recorded evidence counts for a subject.
type Applicability string

// Exact evidence counts because every pinned input is the same.
const Exact Applicability = "exact"

// Proof points to recorded evidence and says what it actually examined.
type Proof struct {
	Subject     Ref    `json:"subject"`
	Observation string `json:"observation,omitempty"`
	Execution   string `json:"execution,omitempty"`
	Revision    string `json:"revision"`
	Environment string `json:"environment,omitempty"`
}

// Item is one thing acceptance requires.
type Item struct {
	Kind          Kind          `json:"kind"`
	Obligation    Obligation    `json:"obligation,omitzero"`
	Source        Ref           `json:"source,omitzero"`
	Standing      Standing      `json:"standing"`
	Applicability Applicability `json:"applicability,omitempty"`
	Proof         Proof         `json:"proof,omitzero"`
	Work          string        `json:"work,omitempty"`
	Reason        string        `json:"reason"`
}

// Report is the acceptance of one subject. It is the same for every reader.
type Report struct {
	// Key identifies the exact subject. Authorize requires it.
	Key      string  `json:"key"`
	Subject  Subject `json:"subject"`
	Accepted bool    `json:"accepted"`
	Items    []Item  `json:"items"`
}

// Work is one missing result the controller owes. Its ID is the identity to dispatch under.
type Work struct {
	ID          string     `json:"id"`
	Subject     Ref        `json:"subject"`
	Key         string     `json:"key"`
	Kind        Kind       `json:"kind"`
	Obligation  Obligation `json:"obligation,omitzero"`
	Repository  string     `json:"repository"`
	Base        string     `json:"base"`
	Revision    string     `json:"revision"`
	RequestedBy []string   `json:"requestedBy"`
	Requested   int64      `json:"requested"`
	Settled     int64      `json:"settled,omitempty"`
}

// Receipt answers a request for missing work.
type Receipt struct {
	Report  Report `json:"report"`
	Started []Work `json:"started"`
	Joined  []Work `json:"joined"`
}

// InterfaceCheck exercises an interaction that exists only in a combination.
type InterfaceCheck struct {
	ID        string `json:"id"`
	Command   string `json:"command"`
	Assertion string `json:"assertion"`
}

// Plan asks for a combination of accepted Candidates.
type Plan struct {
	ID string `json:"id"`
	// ContinueReview preserves an outstanding pre-upgrade Review through correction.
	ContinueReview bool `json:"continueReview,omitempty"`
	// Previous is the merge this one replaces.
	Previous string `json:"previous,omitempty"`
	Sources  []Ref  `json:"sources"`
	// Base is the target revision observed now.
	Base string `json:"base"`
	// Directory is where to check the result out, alone.
	Directory string           `json:"directory"`
	Interface []InterfaceCheck `json:"interface,omitempty"`
	// Resolution is a commit in which the owner already integrated Base and every source.
	Resolution string `json:"resolution,omitempty"`
	// Prepared is the commit to publish when it was made elsewhere, such as a signed one. Propose says what it must hold.
	Prepared string `json:"prepared,omitempty"`
}

// Proposal is what a plan makes of its sources, before a commit of it exists that can be published. A prepared commit
// holds Base, every source and any Resolution, and has exactly the Tree.
type Proposal struct {
	ID         string   `json:"id"`
	Repository string   `json:"repository"`
	Base       string   `json:"base"`
	Sources    []string `json:"sources"`
	// Revision is a retained, unsigned commit with the Tree.
	Revision string `json:"revision"`
	Tree     string `json:"tree"`
	// Conflict is set instead of a revision when the sources do not merge.
	Conflict *Conflict `json:"conflict,omitempty"`
}

// Merge is a combination and where it came from. Its sources keep their own acceptance.
type Merge struct {
	Plan    Plan    `json:"plan"`
	Subject Subject `json:"subject"`
	Key     string  `json:"key"`
	Created int64   `json:"created"`
	// Conflict is set instead of a revision when the sources did not merge.
	Conflict *Conflict `json:"conflict,omitempty"`
	// Successor is the merge that replaced this one.
	Successor string `json:"successor,omitempty"`
}

// Conflict says which source did not merge onto which commit.
type Conflict struct {
	Onto   string   `json:"onto"`
	Source Ref      `json:"source"`
	Paths  []string `json:"paths"`
}

// Ledger is the durable state. Its zero value is ready to use, and it survives a JSON round trip. The caller
// serializes access and stores it before dispatching what a call returned.
type Ledger struct {
	Merges []Merge `json:"assemblies,omitempty"`
	Work   []Work  `json:"work,omitempty"`
}
