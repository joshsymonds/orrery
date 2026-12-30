package rollout

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"
)

// Ledger is everything recorded about the transitions of one Release. It survives a round trip through JSON.
type Ledger struct {
	// Version counts the saved revisions.
	Version int64  `json:"version"`
	Release string `json:"release"`
	// Series tells this record from another one that the same Release identity has or had. It keeps the operations apart.
	Series string `json:"series,omitempty"`
	// Transitions are kept in the order in which they were proposed. None is ever removed.
	Transitions []Progress `json:"transitions"`
	Unreported  []Event    `json:"unreported,omitempty"`
}

// Unsettled is the exit code by which a command says that its result is unknown and that its writes may go on without it,
// as after a lost connection to a supervisor. A Synchronous binding does not outweigh it.
const Unsettled = 75

// RestorationPending means a host restoration can still write after the original command returned.
const RestorationPending Outcome = "restoration_pending"

func (a *Dispatch) supervisorPending() bool {
	return a.Settled == "" && a.ExitCode == Unsettled || a.restorationPending()
}

func (a *Dispatch) restorationPending() bool {
	return a != nil && a.Settled == "" && a.Recovered != nil && a.Recovered.Outcome == RestorationPending
}

// Progress is one frozen Transition and what became of it.
type Progress struct {
	Transition Transition `json:"transition"`
	// Operation identifies it to the external system and in every receipt.
	Operation string `json:"operation"`
	// ClaimGeneration advances only after the previous claim is released.
	// Releasing is saved with the result that allows that claim to end.
	ClaimGeneration uint64 `json:"claimGeneration,omitempty"`
	Releasing       bool   `json:"releasing,omitempty"`
	// Attempts are the recorded intents to run the command.
	Attempts []Dispatch `json:"attempts,omitempty"`
	// Observed is the latest reading of each resource.
	Observed      []Reading       `json:"observed,omitempty"`
	Receipts      []ChangeReceipt `json:"receipts,omitempty"`
	Verifications []Result        `json:"verifications,omitempty"`
	Decisions     []Decision      `json:"decisions,omitempty"`
	Stop          *Stop           `json:"stop,omitempty"`
	Wait          *Wait           `json:"wait,omitempty"`
	ReplacedBy    []string        `json:"replacedBy,omitempty"`
	// Doubts keeps the start of each predecessor's own retry window.
	Doubts map[string]time.Time `json:"doubts,omitempty"`
}

// Dispatch is one recorded intent to run a command, and what became of it.
type Dispatch struct {
	Attempt

	// Execution is the durable identity of the command. A lost reply is recovered by it.
	Execution string `json:"execution"`
	// Grants are the owner instructions that permitted it.
	Grants []string `json:"grants,omitempty"`
	// Prior is what each resource held immediately before.
	Prior []Reading `json:"prior,omitempty"`
	// Returned is set once the end of the command is known, or that it cannot be known.
	Returned bool   `json:"returned,omitempty"`
	ExitCode int32  `json:"exitCode,omitempty"`
	Output   string `json:"output,omitempty"`
	// ReadBy ends the wait for the effects.
	ReadBy time.Time `json:"readBy,omitzero"`
	// Settled names the evidence that no write of this command can still happen, when the command does not tell.
	Settled string `json:"settled,omitempty"`
	// Unattended says why the host may not restore by itself, when a recovery is planned and lacks a permit.
	Unattended string     `json:"unattended,omitempty"`
	Recovered  *Recovered `json:"recovered,omitempty"`
	// Judged is set once a Decision answered what the host of the command could not tell. Fresh looks then decide.
	Judged bool `json:"judged,omitempty"`
	// Answered is set once a Decision answered the Stop that this command led to. Only then can the command run again.
	Answered bool `json:"answered,omitempty"`
	// Detached means the original claim ended. A later look can establish
	// presence but cannot attribute a new change to this dispatch.
	Detached bool `json:"detached,omitempty"`
	// Unstarted is set when the host could not start the command, and Detail says why.
	Unstarted bool `json:"unstarted,omitempty"`
}

// Recovered is what a host did while the controller was away.
type Recovered struct {
	// Outcome is Healthy when nothing was wrong, NotApplied when the earlier state was restored, Failed when the
	// restoration failed, RestorationPending while a supervisor may still write, and Unknown for other doubts.
	Outcome Outcome   `json:"outcome"`
	Detail  string    `json:"detail"`
	At      time.Time `json:"at"`
}

// Reading is one fresh observation of a resource.
type Reading struct {
	Resource

	// Identity is empty when it could not be established. Detail then says why.
	Identity string `json:"identity,omitempty"`
	Detail   string `json:"detail,omitempty"`
	// Execution is the durable command that made the observation.
	Execution string    `json:"execution,omitempty"`
	At        time.Time `json:"at"`
}

// ChangeReceipt is one confirmed effect. It is written once.
type ChangeReceipt struct {
	Resource Resource `json:"resource"`
	// ID is the operation and the resource.
	ID         string `json:"id"`
	Operation  string `json:"operation"`
	Release    string `json:"release"`
	Transition string `json:"transition"`
	Action     string `json:"action"`
	Subject    string `json:"subject"`
	Before     string `json:"before"`
	Identity   string `json:"identity"`
	Indirect   bool   `json:"indirect,omitempty"`
	// Changed requires evidence under the uninterrupted claim of the dispatch.
	Changed bool `json:"changed"`
	// Reconciled is true when the reply of the command was lost or was a failure, and the reading alone decided.
	Reconciled bool `json:"reconciled,omitempty"`
	// Evidence is the durable command that read the identity.
	Evidence string    `json:"evidence,omitempty"`
	At       time.Time `json:"at"`
}

// Find returns the progress of a transition, or nil.
func (l *Ledger) Find(id string) *Progress {
	for n := range l.Transitions {
		if l.Transitions[n].Transition.ID == id {
			return &l.Transitions[n]
		}
	}
	return nil
}

// Receipts lists every confirmed effect.
func (l *Ledger) Receipts() []ChangeReceipt {
	var out []ChangeReceipt
	for n := range l.Transitions {
		out = append(out, l.Transitions[n].Receipts...)
	}
	return out
}

// Standing reports whether something that this release changed is still in place.
func (l *Ledger) Standing() bool {
	return slices.ContainsFunc(l.Receipts(), func(r ChangeReceipt) bool {
		p, _ := l.standing(r.Resource.Key())
		return p != nil
	})
}

// confirmed reports whether a resource has a standing receipt. A later transition of it counts instead of an earlier one.
func (l *Ledger) confirmed(r Resource) bool {
	for _, p := range slices.Backward(l.Transitions) {
		if p.Transition.Restores != "" || p.Transition.change(r) == nil {
			continue
		}
		if p.Transition.Reverses != "" {
			if p.Receipt(r) != nil {
				return false
			}
			continue
		}
		return p.Receipt(r) != nil && !p.reverted(r)
	}
	return false
}

// standing is the latest confirmed effect at a resource, unless it took an earlier one back.
func (l *Ledger) standing(resource string) (*Progress, *ChangeReceipt) {
	for n := range slices.Backward(l.Transitions) {
		p := &l.Transitions[n]
		for m := range p.Receipts {
			if p.Receipts[m].Resource.Key() != resource {
				continue
			}
			if p.Transition.Undoes() || p.reverted(p.Receipts[m].Resource) {
				return nil, nil
			}
			return p, &p.Receipts[m]
		}
	}
	return nil, nil
}

// Exposures are the resources that can still pick up what a Release that is not complete and healthy left at a
// resource, by the resource that offers it. What this Release established by itself is not at risk. owed are the
// resources that the audience still lacks. They are at risk too when no transition has been planned for them.
func (l *Ledger) Exposures(owed ...string) map[string][]Exposure {
	out := map[string][]Exposure{}
	complete := l.complete()
	if complete && len(owed) == 0 {
		return out
	}
	for n := range l.Transitions {
		p := &l.Transitions[n]
		if p.Transition.Apply == nil || p.Transition.Undoes() {
			continue
		}
		for _, c := range p.Transition.Changes {
			by, _ := l.standing(c.Key())
			if by != p && (!p.Uncertain() || p.Receipt(c.Resource) != nil) {
				continue
			}
			open := l.exposed(p, c)
			if complete {
				open = slices.DeleteFunc(open, func(e Exposure) bool { return !slices.Contains(owed, e.Resource) })
			}
			if len(open) > 0 {
				out[c.Key()] = open
			}
		}
	}
	return out
}

// exposed are the resources that can pick up one change of a transition and have no receipt of their own.
func (l *Ledger) exposed(p *Progress, c Change) []Exposure {
	var out []Exposure
	for _, w := range p.Transition.Apply.Binding.Writes {
		if !w.covers(c) {
			continue
		}
		for _, e := range w.Exposes {
			if _, held := l.standing(e.Resource); held == nil {
				out = append(out, e)
			}
		}
	}
	return out
}

// Undone reports whether later operations took back everything that a transition changed, and are done.
func (l *Ledger) Undone(p *Progress) bool {
	changed := false
	for _, r := range p.Receipts {
		if !r.Changed {
			continue
		}
		changed = true
		last := p
		for n := range l.Transitions {
			if o := &l.Transitions[n]; o.wrote(r.Resource) || o.Transition.Undoes() && o.Receipt(r.Resource) != nil {
				last = o
			}
		}
		if !last.Transition.Undoes() || last == p || !last.Done() {
			return false
		}
	}
	return changed
}

// wrote reports whether a transition changed a resource. A receipt alone can also say that nothing had to change.
func (p *Progress) wrote(r Resource) bool {
	held := p.Receipt(r)
	return held != nil && held.Changed
}

// Corrected reports whether later operations have changed every resource of a transition since, and the last one at each
// is done. What it left is not there any more, so its health says nothing. Health that somebody examined is answered
// only by an operation that was examined too.
func (l *Ledger) Corrected(p *Progress) bool {
	for _, r := range p.Receipts {
		var last *Progress
		changed, later := false, false
		for n := range l.Transitions {
			o := &l.Transitions[n]
			if o.Operation == p.Operation {
				later = true
			} else if later && o.Receipt(r.Resource) != nil {
				last, changed = o, changed || o.wrote(r.Resource)
			}
		}
		if !changed || !last.Done() || len(p.Transition.Probes) > 0 && len(last.Transition.Probes) == 0 {
			return false
		}
	}
	return p.Confirmed()
}

// reverted reports whether the host put the earlier state of a resource back after the receipts were written.
func (p *Progress) reverted(r Resource) bool {
	return p.Reverted() != nil && p.Transition.restorable(r)
}

// Reverted is what the host did when it put the earlier state back after the receipts were written, or nil.
func (p *Progress) Reverted() *Recovered {
	if a := p.latest(); a != nil && p.Confirmed() && a.Recovered != nil && a.Recovered.Outcome == NotApplied {
		return a.Recovered
	}
	return nil
}

// complete reports whether every transition that was not replaced is done, and none took anything back.
func (l *Ledger) complete() bool {
	return !slices.ContainsFunc(l.Transitions, func(p Progress) bool {
		return len(p.ReplacedBy) == 0 && !l.Corrected(&p) && (!p.Done() || p.Transition.Undoes())
	})
}

// Occurrence identifies the Stop of a transition, in the StoppedEvent and in every alert about it. What was recorded
// about the same Stop since does not make it another one.
func (p *Progress) Occurrence() string {
	n := len(p.Decisions)
	// A partial settlement keeps the same stop. Once confirmed, any
	// subsequent probe failure is a new occurrence.
	for n > 0 && !p.Confirmed() && p.Decisions[n-1].Settled != "" {
		n--
	}
	return p.Operation + "/" + string(StoppedEvent) + "/" + strconv.Itoa(n)
}

// Health is the worst outcome among the transitions that stand. A transition without probes says nothing about it, and
// with none examined it is empty.
func (l *Ledger) Health() Outcome {
	return l.HealthWithout(func(*Progress) bool { return false })
}

// HealthWithout is Health without the transitions that ignored selects.
func (l *Ledger) HealthWithout(ignored func(*Progress) bool) Outcome {
	var out Outcome
	for n := range l.Transitions {
		p := &l.Transitions[n]
		if len(p.Transition.Probes)+len(p.Verifications) == 0 || len(p.ReplacedBy) > 0 || l.Undone(p) ||
			l.Corrected(p) ||
			ignored(p) {
			continue
		}
		if h := p.Health(); out == "" {
			out = h
		} else {
			out = Worse(out, h)
		}
	}
	return out
}

// claim identifies one period of exclusion. The first uses the original
// operation ID so that dispatches already in flight keep their claims.
func (p *Progress) claim() string {
	if p.ClaimGeneration == 0 {
		return p.Operation
	}
	return p.Operation + "/" + strconv.FormatUint(p.ClaimGeneration, 10)
}

// Active reports whether Advance has anything left to do without a Decision.
func (l *Ledger) Active() bool {
	return len(l.Unreported) > 0 ||
		slices.ContainsFunc(l.Transitions, func(p Progress) bool { return p.Releasing || p.Pending() })
}

// Pending reports whether one transition can still go on without a Decision.
func (p *Progress) Pending() bool {
	return p.Stop == nil && len(p.ReplacedBy) == 0 && !p.Done()
}

// Follows reports whether a transition waits for another one of its Release.
func (p *Progress) Follows() bool {
	return p.Wait != nil && !p.Wait.Refused && p.Wait.Until.IsZero()
}

// Uncertain reports whether Advance or ReadBack can still learn the unknown effect of a command, or has to judge one that
// its host watches over, or must finish releasing a claim.
func (l *Ledger) Uncertain() bool {
	return slices.ContainsFunc(l.Transitions, func(p Progress) bool {
		return p.Releasing || p.needsReading()
	})
}

func (p *Progress) needsReading() bool {
	return p.Stop == nil && (p.outstanding() != nil || p.watched())
}

// Unresolved reports whether a command can still write or needs readback.
// Retiring a claim for an already recorded result needs neither.
func (l *Ledger) Unresolved() bool {
	return slices.ContainsFunc(l.Transitions, func(p Progress) bool {
		return p.needsReading() || p.Uncertain() && p.Unsettled()
	})
}

// watched reports whether the host of a confirmed command may still act on it, which keeps the resources taken.
func (p *Progress) watched() bool {
	return p.Transition.Recovery != nil && p.latest() != nil && p.Confirmed() && p.Health() == Pending
}

// Uncertain reports whether the last command may have an effect that no receipt shows.
func (p *Progress) Uncertain() bool { return p.outstanding() != nil }

// Unsettled reports whether a write of the last command can still happen, which keeps its resources claimed.
func (p *Progress) Unsettled() bool { return !p.settled() }

// Missed reports whether the last command is over and a reading since shows that it did not bring a resource to its
// desired state. Its result is known then, although no receipt shows it.
func (p *Progress) Missed(c Change) bool {
	held := p.identity(c.Resource)
	// Until the stop is recorded, Observed may still be the reading
	// before dispatch, even after a synchronous command returned.
	return p.Stop != nil && p.settled() && held != "" && held != c.Desired
}

// Choices lists what a Decision can do about a Stop now. Restoring is always a transition of its own.
func (p *Progress) Choices() []string {
	if p.Stop == nil {
		return nil
	}
	if p.latest().restorationPending() {
		return []string{"settle"}
	}
	if p.Confirmed() {
		return []string{"verify"}
	}
	if p.Stop.Expired {
		return []string{"replace"}
	}
	out := []string{"retry"}
	if !p.settled() {
		return append(out, "settle")
	}
	return append(out, "replace")
}

// Confirmed reports whether every effect has its receipt.
func (p *Progress) Confirmed() bool { return len(p.Receipts) == len(p.Transition.Changes) }

// Done reports whether every effect is confirmed and every probe passed. Without probes the receipts are enough, unless
// one of them turned out to be contradicted, which has the resources examined.
func (p *Progress) Done() bool {
	return p.Confirmed() && (len(p.Transition.Probes)+len(p.Verifications) == 0 || p.Health() == Healthy)
}

func (l *Ledger) done() int {
	count := 0
	for n := range l.Transitions {
		if l.Transitions[n].Done() {
			count++
		}
	}
	return count
}

// Health is the outcome of the latest verification. It is Pending until every effect is confirmed.
func (p *Progress) Health() Outcome {
	if !p.Confirmed() || len(p.Verifications) == 0 {
		return Pending
	}
	return p.Verifications[len(p.Verifications)-1].Outcome
}

// Receipt returns the receipt of one resource, or nil.
func (p *Progress) Receipt(r Resource) *ChangeReceipt {
	for n := range p.Receipts {
		if p.Receipts[n].Resource == r {
			return &p.Receipts[n]
		}
	}
	return nil
}

func (p *Progress) latest() *Dispatch {
	if len(p.Attempts) == 0 {
		return nil
	}
	return &p.Attempts[len(p.Attempts)-1]
}

// outstanding returns the last dispatch while its result is unknown, or nil.
func (p *Progress) outstanding() *Dispatch {
	a := p.latest()
	if a.restorationPending() || a != nil && !p.Confirmed() && (a.Outcome == Intended || a.Outcome == Unknown) {
		return a
	}
	return nil
}

// acted reports whether the host changed something by itself, or left a doubt that a Decision and a fresh reading of the
// desired state have not removed.
func (p *Progress) acted(a *Dispatch) bool {
	switch done := a.Recovered; {
	case done == nil || done.Outcome == Healthy:
		return false
	case done.Outcome == RestorationPending && a.Settled != "":
		// The host retains the initial warning. Settlement and fresh reads now govern retries.
		return false
	case done.Outcome != Unknown || !a.Judged:
		return true
	}
	return len(p.at(desired)) != len(p.Transition.Changes)
}

// settled reports whether no write of the last dispatch can still happen.
func (p *Progress) settled() bool {
	a := p.latest()
	if a.restorationPending() {
		return false
	}
	return a == nil || a.Outcome == NotApplied || a.Outcome == Confirmed || a.Settled != "" ||
		a.Returned && a.ExitCode >= 0 && !a.supervisorPending() && p.Transition.Apply.Binding.Synchronous
}

func (l *Ledger) clone() (Ledger, error) {
	data, err := json.Marshal(l)
	if err != nil {
		return Ledger{}, fmt.Errorf("rollout: encode ledger: %w", err)
	}
	var copied Ledger
	if err = json.Unmarshal(data, &copied); err != nil {
		return Ledger{}, fmt.Errorf("rollout: decode ledger: %w", err)
	}
	return copied, nil
}
