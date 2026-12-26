package rollout

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/publication"
)

// Action is what an effect is for.
type Action string

// The actions of a Release.
const (
	Publish  Action = "publish"
	Rollback Action = "rollback"
)

// Step is one kind of external write within an effect.
type Step string

// The steps of an effect.
const (
	Install  Step = "install"
	Activate Step = "activate"
)

// Outcome is what is known of an attempt or a verification.
type Outcome string

// The outcomes. Intended is recorded before an attempt acts, and is all that a crash leaves.
const (
	Intended   Outcome = "intended"
	Confirmed  Outcome = "confirmed"
	NotApplied Outcome = "not applied"
	Pending    Outcome = "pending"
	Healthy    Outcome = "healthy"
	Failed     Outcome = "failed"
	Unknown    Outcome = "unknown"
)

// State is everything a rollout has recorded. It survives a round trip through JSON.
type State struct {
	// Version counts the saved revisions of this State.
	Version int64 `json:"version"`
	Plan    Plan  `json:"plan"`
	// Effects holds one entry per destination for the publication, then one per requested rollback.
	Effects []Effect `json:"effects"`
	// Decisions are the retries and rollbacks that were requested, in order.
	Decisions []Decision `json:"decisions,omitempty"`
	// ReleasedAt is when every required destination was first confirmed to hold the artifact. Nothing clears it.
	ReleasedAt time.Time `json:"releasedAt,omitzero"`
	// Stop is set when the rollout must not go on without a Decision.
	Stop *Stop `json:"stop,omitempty"`
	// Waits are what the last Advance found that can change without a Decision.
	Waits []Wait `json:"waits,omitempty"`
	// Dropped are the destinations that nobody wants this Release at any more. Nothing is attempted there, and the
	// Release is complete without them.
	Dropped []string `json:"dropped,omitempty"`
	// Unreported are the events that Hooks.Report has not accepted yet.
	Unreported []Event `json:"unreported,omitempty"`
}

// Effect is the publication or rollback of one destination.
type Effect struct {
	// ID identifies the effect and its receipt. It is the same for every Design and after every restart.
	ID          string `json:"id"`
	Action      Action `json:"action"`
	Destination string `json:"destination"`
	// Digest is the content to install over Expect.
	Digest string `json:"digest"`
	Expect string `json:"expect"`
	// Attempts, Activations and Verifications are never removed.
	Attempts      []Attempt `json:"attempts,omitempty"`
	Receipt       *Receipt  `json:"receipt,omitempty"`
	Activations   []Attempt `json:"activations,omitempty"`
	Verifications []Result  `json:"verifications,omitempty"`
}

// Attempt is one recorded intent to write, and what became of it.
type Attempt struct {
	At        time.Time `json:"at"`
	Approvals []string  `json:"approvals,omitempty"`
	// Before is what the destination held when the attempt was made.
	Before  string    `json:"before,omitempty"`
	Outcome Outcome   `json:"outcome"`
	Detail  string    `json:"detail,omitempty"`
	EndedAt time.Time `json:"endedAt,omitzero"`
}

// Receipt is the confirmed content of one destination. It is written once.
type Receipt struct {
	ID          string `json:"id"`
	Release     string `json:"release"`
	Action      Action `json:"action"`
	Destination string `json:"destination"`
	Path        string `json:"path"`
	Host        string `json:"host"`
	Digest      string `json:"digest"`
	// Before is the content this Release replaced.
	Before string `json:"before"`
	// Changed is false when the destination already held the content.
	Changed bool `json:"changed"`
	// Reconciled is true when the write was confirmed by a later read, its own reply having been lost.
	Reconciled bool      `json:"reconciled,omitempty"`
	At         time.Time `json:"at"`
}

// Result is one verification of a destination.
type Result struct {
	StartedAt time.Time `json:"startedAt"`
	Deadline  time.Time `json:"deadline"`
	// Tries counts the looks that Running and Checks summarize with the latest one.
	Tries   int     `json:"tries"`
	Outcome Outcome `json:"outcome"`
	Detail  string  `json:"detail,omitempty"`
	// Verdict is what a Ledger found while the host of the command could not yet be told to stop judging. Outcome stays
	// Pending until that is done.
	Verdict Outcome         `json:"verdict,omitempty"`
	Running RunningIdentity `json:"running"`
	Checks  []CheckResult   `json:"checks,omitempty"`
	// Next is when a pending verification looks again.
	Next    time.Time `json:"next,omitzero"`
	EndedAt time.Time `json:"endedAt,omitzero"`
}

// RunningIdentity is the software seen in use.
type RunningIdentity struct {
	Digest string    `json:"digest,omitempty"`
	PID    int       `json:"pid,omitempty"`
	Start  string    `json:"start,omitempty"`
	At     time.Time `json:"at,omitzero"`
}

// CheckResult is one health criterion as last observed.
type CheckResult struct {
	Name     string    `json:"name"`
	Outcome  Outcome   `json:"outcome"`
	ExitCode int32     `json:"exitCode"`
	Output   string    `json:"output,omitempty"`
	At       time.Time `json:"at"`
}

// Stop is why the rollout may not go on.
type Stop struct {
	Effect      string  `json:"effect"`
	Destination string  `json:"destination"`
	Outcome     Outcome `json:"outcome"`
	// Reason is one line. What a command printed follows it on lines of its own.
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
	// Changed is set when the destination held something else than expected. A Retry of a file publication then expects
	// what it holds. A Transition needs a replacement for that.
	Changed bool `json:"changed,omitempty"`
	// Expired is set when a Transition ended before its command could start, or start again. Only a replacement goes on.
	Expired bool `json:"expired,omitempty"`
}

// Wait is something that can change without a Decision.
type Wait struct {
	Destination string `json:"destination"`
	Reason      string `json:"reason"`
	// Offline is set when the destination could not be reached.
	Offline bool `json:"offline,omitempty"`
	// Refused is set when Hooks.Permit refused the write. A decision can then end the wait before Until.
	Refused bool `json:"refused,omitempty"`
	// Until is when to advance again, if that is known.
	Until time.Time `json:"until,omitzero"`
	// Needs names the approvals that are missing. Only a decision ends such a wait.
	Needs []string `json:"needs,omitempty"`
	// Obsolete is that of the refusal.
	Obsolete bool `json:"obsolete,omitempty"`
}

// Decision is one authorized request to go on after a Stop, or to restore earlier software.
type Decision struct {
	// ID makes a repeated request harmless.
	ID     string `json:"id"`
	Actor  string `json:"actor"`
	Reason string `json:"reason"`
	// Rollback lists the destinations to restore. A retry leaves it empty.
	Rollback []string `json:"rollback,omitempty"`
	// Verify examines the health of a confirmed effect again. It leads to no write and no activation there.
	Verify bool `json:"verify,omitempty"`
	// Settled names the evidence that a command with an unknown result can have no further effect.
	Settled string `json:"settled,omitempty"`
	// Cleared is the Stop this decision answered. The Engine fills it in.
	Cleared *Stop     `json:"cleared,omitempty"`
	At      time.Time `json:"at,omitzero"`
}

// EventKind is what an Event tells.
type EventKind string

// The kinds of event.
const (
	ReceiptEvent  EventKind = "receipt"
	HealthEvent   EventKind = "health"
	ReleasedEvent EventKind = "released"
	StoppedEvent  EventKind = "stopped"
)

// Event is one fact to pass on. Its ID stays the same when it is reported again.
type Event struct {
	ID          string    `json:"id"`
	Kind        EventKind `json:"kind"`
	Release     string    `json:"release"`
	Action      Action    `json:"action,omitempty"`
	Destination string    `json:"destination,omitempty"`
	Outcome     Outcome   `json:"outcome,omitempty"`
	Detail      string    `json:"detail,omitempty"`
	Receipt     *Receipt  `json:"receipt,omitempty"`
	// Transition and Change are set for an event of a Ledger.
	Transition string         `json:"transition,omitempty"`
	Change     *ChangeReceipt `json:"change,omitempty"`
	At         time.Time      `json:"at"`
}

// Status is the owner's view of a State. Publication and health are separate facts, and neither is fulfillment.
type Status struct {
	Released bool `json:"released"`
	// Health covers the publication of the required destinations, and any other that was published.
	Health Outcome `json:"health"`
	// Outstanding are the required destinations that are not confirmed to hold the artifact.
	Outstanding []string `json:"outstanding,omitempty"`
	Offline     []string `json:"offline,omitempty"`
	// Restored are the destinations whose rollback was verified. Restoring are those still under way.
	Restored  []string `json:"restored,omitempty"`
	Restoring []string `json:"restoring,omitempty"`
	Stop      *Stop    `json:"stop,omitempty"`
	Waits     []Wait   `json:"waits,omitempty"`
}

// Status summarizes s.
func (s State) Status() Status {
	view := Status{Released: !s.ReleasedAt.IsZero(), Health: Healthy, Stop: s.Stop, Waits: s.Waits}
	for i := range s.Effects {
		e := &s.Effects[i]
		if e.Action == Rollback {
			if e.health() == Healthy {
				view.Restored = append(view.Restored, e.Destination)
			} else {
				view.Restoring = append(view.Restoring, e.Destination)
			}
			continue
		}
		if s.dropped(e) {
			continue
		}
		optional := s.destination(e.Destination).Optional
		if e.Receipt == nil && !optional {
			view.Outstanding = append(view.Outstanding, e.Destination)
		}
		if e.Receipt != nil || !optional {
			view.Health = Worse(view.Health, e.health())
		}
	}
	for _, w := range s.Waits {
		if w.Offline {
			view.Offline = append(view.Offline, w.Destination)
		}
	}
	return view
}

// Active reports whether Advance has anything left to do without a Decision.
func (s State) Active() bool {
	if len(s.Unreported) > 0 {
		return true
	}
	if s.Stop != nil {
		return false
	}
	restoring := s.Restoring()
	return slices.ContainsFunc(s.Effects, func(e Effect) bool {
		if e.Action == Publish && restoring {
			return e.uncertain() != nil
		}
		return e.health() != Healthy && !s.dropped(&e)
	})
}

// dropped reports an effect that will not happen. A receipt that came first counts like any other.
func (s State) dropped(e *Effect) bool {
	return e.Action == Publish && e.Receipt == nil && slices.Contains(s.Dropped, e.Destination)
}

// Droppable reports whether Drop would change anything. A destination that has the content, or may have it, stays.
func (s State) Droppable(destinations []string) bool {
	return slices.ContainsFunc(destinations, func(id string) bool {
		e := s.effect(Publish, id)
		return e != nil && e.Receipt == nil && e.uncertain() == nil && !s.dropped(e)
	})
}

// Restoring reports whether a rollback was requested, which ends all expansion.
func (s State) Restoring() bool {
	return slices.ContainsFunc(s.Effects, func(e Effect) bool { return e.Action == Rollback })
}

// Occurrence identifies a stop at an effect as the next one would be, in the StoppedEvent and in every alert about it.
// Each Stop is answered by one Decision before there can be another.
func (s State) Occurrence(effect string) string {
	return effect + "/" + string(StoppedEvent) + "/" + strconv.Itoa(len(s.Decisions))
}

// Holds reports whether a destination has this publication and was not verifiably restored since.
func (s State) Holds(destination string) bool {
	published, undone := s.effect(Publish, destination), s.effect(Rollback, destination)
	return published != nil && published.Receipt != nil && (undone == nil || undone.health() != Healthy)
}

// Recovered reports whether what stopped at an effect is over: every requested rollback was verified, or without one the
// effect itself was.
func (s State) Recovered(effect string) bool {
	if s.Restoring() {
		return !slices.ContainsFunc(
			s.Effects,
			func(e Effect) bool { return e.Action == Rollback && e.health() != Healthy },
		)
	}
	return slices.ContainsFunc(s.Effects, func(e Effect) bool { return e.ID == effect && e.health() == Healthy })
}

// touched reports whether an effect wrote to its destination, or may have.
func (e *Effect) touched() bool {
	return e.Receipt != nil || slices.ContainsFunc(e.Attempts, func(a Attempt) bool { return a.Outcome != NotApplied })
}

// Untouched are the destinations that this rollout never wrote to.
func (s State) Untouched() []string {
	var out []string
	for _, e := range s.Effects {
		if e.Action == Publish && !e.touched() {
			out = append(out, e.Destination)
		}
	}
	return out
}

// Evidence identifies the writes and the latest health results at each destination.
func (s State) Evidence() []string {
	var out []string
	for _, e := range s.Effects {
		if len(e.Attempts) > 0 {
			out = append(out, e.ID)
		}
		if n := len(e.Verifications); n > 0 {
			out = append(out, e.ID+"/"+string(HealthEvent)+"/"+strconv.Itoa(n))
		}
	}
	return out
}

// Restorable are the destinations that a Rollback can be requested for now.
func (s State) Restorable() []string {
	var out []string
	for _, e := range s.Effects {
		if e.Action == Publish && e.Receipt != nil && e.Receipt.Changed && e.Receipt.Before != publication.Absent &&
			s.destination(e.Destination).Rollback != nil && s.effect(Rollback, e.Destination) == nil {
			out = append(out, e.Destination)
		}
	}
	return out
}

// RollbackApprovals are what restoring a destination needs.
func (s State) RollbackApprovals(destination string) []string {
	if back := s.destination(destination).Rollback; back != nil {
		return back.Approvals
	}
	return nil
}

// At is the destination of an effect, or empty.
func (s State) At(effect string) string {
	for _, e := range s.Effects {
		if e.ID == effect {
			return e.Destination
		}
	}
	return ""
}

// Verifying reports whether a Retry at an effect only looks again at the health of what is confirmed there.
func (s State) Verifying(effect string) bool {
	return slices.ContainsFunc(s.Effects, func(e Effect) bool {
		last := latest(e.Activations)
		return e.ID == effect && e.Receipt != nil &&
			(last != nil && last.Outcome == Confirmed || len(s.destination(e.Destination).Activate) == 0)
	})
}

// Exposures are the resources that can still pick up a publication that did not complete, by the destination that
// offers it to them. One whose write has no known result may offer it.
func (s State) Exposures() map[string][]Exposure {
	out := map[string][]Exposure{}
	if !s.Restoring() && s.Status().Health == Healthy {
		return out
	}
	for _, stage := range s.Plan.Stages {
		for _, d := range stage.Destinations {
			published, undone := s.effect(Publish, d.ID), s.effect(Rollback, d.ID)
			if published == nil || !published.touched() || undone != nil && undone.health() == Healthy {
				continue
			}
			for _, e := range d.Exposes {
				if !s.Holds(e.Resource) {
					out[d.ID] = append(out[d.ID], e)
				}
			}
		}
	}
	return out
}

// Uncertain reports whether the result of a write is unknown.
func (s State) Uncertain() bool {
	return slices.ContainsFunc(s.Effects, func(e Effect) bool { return e.uncertain() != nil })
}

// Receipts returns the confirmed effects so far.
func (s State) Receipts() []Receipt {
	var receipts []Receipt
	for _, e := range s.Effects {
		if e.Receipt != nil {
			receipts = append(receipts, *e.Receipt)
		}
	}
	return receipts
}

// Worse returns the outcome that says more against going on.
func Worse(a, b Outcome) Outcome {
	order := []Outcome{Healthy, Pending, Unknown, Failed}
	return order[max(slices.Index(order, a), slices.Index(order, b))]
}

// health is the outcome of the latest verification.
func (e *Effect) health() Outcome {
	if e.Receipt == nil || len(e.Verifications) == 0 {
		return Pending
	}
	return e.Verifications[len(e.Verifications)-1].Outcome
}

func (s State) destination(id string) Destination {
	for _, stage := range s.Plan.Stages {
		for _, d := range stage.Destinations {
			if d.ID == id {
				return d
			}
		}
	}
	return Destination{}
}

// effect returns the recorded effect, or nil.
func (s State) effect(action Action, destination string) *Effect {
	for i := range s.Effects {
		if s.Effects[i].Action == action && s.Effects[i].Destination == destination {
			return &s.Effects[i]
		}
	}
	return nil
}

func newEffect(release string, action Action, destination, digest, expect string) Effect {
	// Quoting keeps the parts apart whatever they contain.
	sum := sha256.Sum256(fmt.Appendf(nil, "%q", []string{release, string(action), destination, digest}))
	return Effect{
		ID: "effect-" + hex.EncodeToString(sum[:16]), Action: action, Destination: destination, Digest: digest,
		Expect: expect,
	}
}

// clone copies s so that the copy shares nothing with it.
func (s State) clone() (State, error) {
	data, err := json.Marshal(s)
	if err != nil {
		return State{}, fmt.Errorf("rollout: encode state: %w", err)
	}
	var copied State
	if err = json.Unmarshal(data, &copied); err != nil {
		return State{}, fmt.Errorf("rollout: decode state: %w", err)
	}
	return copied, nil
}
