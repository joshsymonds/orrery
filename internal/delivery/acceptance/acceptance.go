// Package acceptance decides whether one exact subject is accepted, names the work it still lacks and integrates
// accepted Candidates from one or several Designs into new ones. It reads the controller's records and never writes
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

// Ref names a Candidate of a Design. An empty Design names an Assembly in the Ledger.
type Ref struct {
	Design    string `json:"design,omitempty"`
	Candidate string `json:"candidate"`
}

// Record is a Design as the controller loaded it, history included, with its store version.
type Record struct {
	Design  *v1.Design
	Version int64
}

// Evidence is what the controller recorded about Assemblies, which belong to no single Design. A check's attempt
// carries its Work ID. A Review and its subject carry the Assembly ID.
type Evidence struct {
	Attempts     []*v1.CommandAttempt
	Observations []*v1.Observation
	Reviews      []*v1.Review
	Invocations  []*v1.Invocation
	Findings     []*v1.Finding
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

// Policy pins the agreed Review contract. For an Assembly it is the tightest of its sources'.
type Policy struct {
	Bounded        bool   `json:"bounded"`
	Capacity       uint32 `json:"capacity,omitempty"`
	Starts         uint32 `json:"starts,omitempty"`
	Seconds        uint32 `json:"seconds,omitempty"`
	OverlapPercent uint32 `json:"overlapPercent"`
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

// Slot is the position of a mandatory check in the agreement that owes it.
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
	KindHosted     Kind = "hosted"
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

// Evidence counts because every pinned input is the same, or because of a recorded Equivalence.
const (
	Exact      Applicability = "exact"
	Equivalent Applicability = "equivalent"
)

// Proof points to recorded evidence and says what it actually examined, which an Equivalence never changes.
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
	Equivalence   string        `json:"equivalence,omitempty"`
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
	// Advisories are results that never decide acceptance, such as hosted CI.
	Advisories []Advisory `json:"advisories,omitempty"`
}

// Bounds limit the Review of an Assembly to what remains of its sources' allowances.
type Bounds struct {
	Capacity       uint32 `json:"capacity"`
	Starts         uint32 `json:"starts"`
	WindowMillis   int64  `json:"windowMillis"`
	OverlapPercent uint32 `json:"overlapPercent"`
}

// Work is one missing result the controller owes. Its ID is the identity to dispatch under.
type Work struct {
	ID         string     `json:"id"`
	Subject    Ref        `json:"subject"`
	Key        string     `json:"key"`
	Kind       Kind       `json:"kind"`
	Obligation Obligation `json:"obligation,omitzero"`
	Repository string     `json:"repository"`
	Base       string     `json:"base"`
	Revision   string     `json:"revision"`
	// Bounds and Policy apply to a Review.
	Bounds Bounds `json:"bounds,omitzero"`
	Policy Policy `json:"policy,omitzero"`
	// Previous is the failed Observation a retry replaces.
	Previous    string   `json:"previous,omitempty"`
	RequestedBy []string `json:"requestedBy"`
	Requested   int64    `json:"requested"`
	Settled     int64    `json:"settled,omitempty"`
	Outcome     Standing `json:"outcome,omitempty"`
	// Stale says why the result arrived too late to count.
	Stale string `json:"stale,omitempty"`
}

// Receipt answers a request for missing work.
type Receipt struct {
	Report  Report `json:"report"`
	Started []Work `json:"started"`
	Joined  []Work `json:"joined"`
}

// Settlement is the consequence of one completed Work.
type Settlement struct {
	Work   Work   `json:"work"`
	Report Report `json:"report"`
	// Correction is the ID of the correction the result opened or joined.
	Correction string `json:"correction,omitempty"`
}

// Claim is one assertion of a check and why it still holds for another subject.
type Claim struct {
	Assertion   string `json:"assertion"`
	Explanation string `json:"explanation"`
}

// Equivalence is an attributed judgment that a check's result on another revision also holds for this subject. It
// covers one occurrence and the original Observation keeps its own subject.
type Equivalence struct {
	Subject     Ref     `json:"subject"`
	Key         string  `json:"key"`
	Obligation  string  `json:"obligation"`
	Observation string  `json:"observation"`
	Revision    string  `json:"revision"`
	Claims      []Claim `json:"claims"`
	Author      string  `json:"author"`
	UnixMillis  int64   `json:"unixMillis"`
}

// InterfaceCheck exercises an interaction that exists only in a combination.
type InterfaceCheck struct {
	ID        string `json:"id"`
	Command   string `json:"command"`
	Assertion string `json:"assertion"`
}

// Owner is the Change whose current Engineer answers for an Assembly.
type Owner struct {
	Design string `json:"design"`
	Change string `json:"change"`
}

// Plan asks for a combination of accepted Candidates.
type Plan struct {
	ID string `json:"id"`
	// Previous is the Assembly this one replaces.
	Previous string `json:"previous,omitempty"`
	Sources  []Ref  `json:"sources"`
	// Base is the target revision observed now.
	Base string `json:"base"`
	// Directory is where to check the result out, alone.
	Directory string `json:"directory"`
	// Owner defaults to the assembling Change of the last source.
	Owner     Owner            `json:"owner,omitzero"`
	Interface []InterfaceCheck `json:"interface,omitempty"`
	// Resolution is a commit in which the owner already integrated Base and every source.
	Resolution string `json:"resolution,omitempty"`
}

// Assembly is a combination and where it came from. Its sources keep their own acceptance.
type Assembly struct {
	Plan    Plan    `json:"plan"`
	Subject Subject `json:"subject"`
	Key     string  `json:"key"`
	Created int64   `json:"created"`
	// Conflict is set instead of a revision when the sources did not merge.
	Conflict *Conflict `json:"conflict,omitempty"`
	// Successor is the Assembly that replaced this one.
	Successor string `json:"successor,omitempty"`
}

// Conflict says which source did not merge onto which commit.
type Conflict struct {
	Onto   string   `json:"onto"`
	Source Ref      `json:"source"`
	Paths  []string `json:"paths"`
}

// Reproducer is a command to run in a clean checkout of Revision.
type Reproducer struct {
	Repository string   `json:"repository"`
	Revision   string   `json:"revision"`
	Argv       []string `json:"argv"`
}

// Cause is one failure within a Correction.
type Cause struct {
	Kind        Kind       `json:"kind"`
	Observation string     `json:"observation,omitempty"`
	Execution   string     `json:"execution,omitempty"`
	Findings    []string   `json:"findings,omitempty"`
	Paths       []string   `json:"paths,omitempty"`
	Reproducer  Reproducer `json:"reproducer,omitzero"`
	Detail      string     `json:"detail"`
	Obligation  string     `json:"obligation,omitempty"`
	// Cleared names the Observation of a later pass on the same subject.
	Cleared string `json:"cleared,omitempty"`
}

// Correction gives every failure of one subject to one Engineer.
type Correction struct {
	ID       string  `json:"id"`
	Subject  Ref     `json:"subject"`
	Owner    Owner   `json:"owner"`
	Revision string  `json:"revision"`
	Causes   []Cause `json:"causes"`
	Opened   int64   `json:"opened"`
	// Successor is the Assembly submitted in answer. It needs its own acceptance.
	Successor string `json:"successor,omitempty"`
}

// Advisory is a recorded result outside the acceptance obligations.
type Advisory struct {
	Subject     Ref    `json:"subject"`
	Observation string `json:"observation"`
	Revision    string `json:"revision"`
	Passed      bool   `json:"passed"`
	UnixMillis  int64  `json:"unixMillis"`
}

// Ledger is the durable state. Its zero value is ready to use, and it survives a JSON round trip. The caller
// serializes access and stores it before dispatching what a call returned.
type Ledger struct {
	Assemblies   []Assembly    `json:"assemblies,omitempty"`
	Work         []Work        `json:"work,omitempty"`
	Equivalences []Equivalence `json:"equivalences,omitempty"`
	Corrections  []Correction  `json:"corrections,omitempty"`
	Advisories   []Advisory    `json:"advisories,omitempty"`
}
