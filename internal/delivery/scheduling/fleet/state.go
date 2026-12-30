package fleet

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

const (
	recordSchema = 1
	// samplesKept and workloadsKept bound measurements. The least recently measured workload is dropped first.
	samplesKept   = 16
	workloadsKept = 512
	// recheck stands in for the end of an execution that has outlived every estimate.
	recheck = time.Minute
)

// member is an enrolled host and what it last reported.
type member struct {
	Owner   OwnerPolicy `json:"owner,omitzero"`
	Host    Host        `json:"host"`
	Boot    string      `json:"boot,omitempty"`
	Retired []string    `json:"retired,omitempty"`

	SeenAt    time.Time `json:"seenAt,omitzero"`
	Unmanaged Resources `json:"unmanaged"`
	Detail    string    `json:"detail,omitempty"`
	Cached    []string  `json:"cached,omitempty"`
	Draining  bool      `json:"draining,omitempty"`
	DrainBy   time.Time `json:"drainBy,omitzero"`
}

// entry is a queued Request with its arrival order.
type entry struct {
	// OriginalBudget preserves enqueue identity across a change of bearer and readmission.
	OriginalBudget string               `json:"originalBudget,omitempty"`
	BackfillByHost map[string]time.Time `json:"backfillByHost,omitempty"`
	Queued

	Seq int64 `json:"seq"`
	// Fence at enqueue distinguishes competing projects from unrelated past work.
	After int64 `json:"after,omitempty"`
	// WaitingFor links a displaced contender to the admission that won the tie.
	WaitingFor Ticket `json:"waitingFor,omitzero"`
}

// holding is a live Reservation with what is needed to price it or return it to the queue.
type holding struct {
	// Preserve the account through removal, including unanswered starts.
	Pool string `json:"pool,omitempty"`
	// TransferProject identifies the source being sent under the spool's
	// transfer lock. A legacy grant may still name a worktree instead.
	TransferProject string    `json:"transferProject,omitempty"`
	BackfillUntil   time.Time `json:"backfillUntil,omitzero"`
	Reservation

	// Rate is this reservation's part of the host's price, in micros per hour.
	Rate  int64 `json:"rate,omitempty"`
	Entry entry `json:"entry"`
	// Overrun is the CPU that the last report showed beyond the admitted share, in thousandths.
	Overrun int64 `json:"overrun,omitempty"`
}

type budget struct {
	Limit int64 `json:"limit"`
	Spent int64 `json:"spent"`
}

// sample is one measured execution of a workload.
type sample struct {
	Host string        `json:"host"`
	At   time.Time     `json:"at"`
	Took time.Duration `json:"took,omitempty"`
	Peak Resources     `json:"peak"`
}

type settledChoice struct {
	Choice  Choice   `json:"choice"`
	Tickets []Ticket `json:"tickets"`
}

// state is the whole fleet record. Epoch counts material changes: those that can alter a placement decision.
type state struct {
	PrivateHosts  map[string]PrivateHost  `json:"privateHosts,omitempty"`
	ProjectLimits map[string]ProjectLimit `json:"projectLimits,omitempty"`
	Schema        int                     `json:"schema"`
	Epoch         int64                   `json:"epoch"`
	Fence         int64                   `json:"fence"`
	Seq           int64                   `json:"seq"`
	PlacementOff  bool                    `json:"placementOff,omitempty"`
	Hosts         map[string]*member      `json:"hosts"`
	Queue         map[string]*entry       `json:"queue"`
	Live          map[string]*holding     `json:"live"`
	// LastTurn records the latest admission fence by project while work remains queued.
	LastTurn map[string]int64 `json:"lastTurn,omitempty"`
	// Unanswered holds budget, never capacity, until the lost host can account for a dispatch.
	Unanswered map[string]*holding `json:"unanswered,omitempty"`
	// Settled holds the encoded accounts. Only recovered start evidence can change a lost account.
	Settled        map[string]json.RawMessage `json:"settled,omitempty"`
	historyChanged bool
	Budgets        map[string]*budget `json:"budgets"`
	// Spent is by host. It outlives membership, so enrolling a host again cannot reset its budget.
	Spent   map[string]int64    `json:"spent"`
	Samples map[string][]sample `json:"samples"`
	Offer   *Offer              `json:"offer,omitempty"`
	Choice  *settledChoice      `json:"choice,omitempty"`
	Totals  Totals              `json:"totals"`
}

func decode(data []byte) (*state, error) {
	s := &state{Schema: recordSchema}
	if len(data) > 0 {
		if err := json.Unmarshal(data, s); err != nil {
			return nil, fmt.Errorf("decode fleet record: %w", err)
		}
	}
	if s.Schema != recordSchema {
		return nil, fmt.Errorf("%w: fleet record schema %d, want %d", ErrInvalid, s.Schema, recordSchema)
	}
	fill(&s.Hosts)
	fill(&s.Queue)
	fill(&s.Live)
	fill(&s.Settled)
	fill(&s.Budgets)
	fill(&s.Spent)
	fill(&s.Samples)
	return s, nil
}

func fill[V any](m *map[string]V) {
	if *m == nil {
		*m = map[string]V{}
	}
}

// update applies fn to the current record and stores the result if it changed. When another controller saved first, fn
// runs again on the newer record, so it must not keep anything from an earlier run. An error from fn stores nothing.
func update[T any](ctx context.Context, l *Ledger, fn func(s *state, now time.Time) (T, error)) (T, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var none T
	for {
		current, err := l.load(ctx)
		if err != nil {
			return none, err
		}
		s, err := current.state()
		if err != nil {
			return none, err
		}
		out, err := fn(s, l.now())
		if err != nil {
			return none, err
		}
		next, err := s.encode(current.version+1, current)
		if err != nil {
			return none, err
		}
		if !s.historyChanged && bytes.Equal(next.active, current.active) {
			return out, nil
		}
		err = next.save(ctx, l.storage, s.historyChanged)
		if err == nil {
			l.cached = next
			return out, nil
		}
		if !errors.Is(err, ErrConflict) {
			return none, fmt.Errorf("save fleet record: %w", err)
		}
		if err = ctx.Err(); err != nil {
			return none, fmt.Errorf("save fleet record: %w", err)
		}
	}
}

// apply is update for operations without a result.
func (l *Ledger) apply(ctx context.Context, fn func(s *state, now time.Time) error) error {
	_, err := update(ctx, l, func(s *state, now time.Time) (struct{}, error) { return struct{}{}, fn(s, now) })
	return err
}

func (s *state) hostIDs() []string { return slices.Sorted(maps.Keys(s.Hosts)) }

// liveOn returns the live reservations of a host in admission order.
func (s *state) liveOn(host string) []*holding {
	var on []*holding
	for _, r := range s.Live {
		if r.Host == host {
			on = append(on, r)
		}
	}
	slices.SortFunc(on, func(a, b *holding) int { return cmp.Compare(a.Ticket.Fence, b.Ticket.Fence) })
	return on
}

// takes is what no other work can have while a reservation lasts: its charge and the CPU it uses beyond its share.
// Nothing enforces that share, and the protected share is not there to absorb it.
func (r *holding) takes() Resources { return r.charge().plus(Resources{MilliCPU: r.Overrun}) }

// charge is the capacity a reservation has a claim to: what it was admitted for, or its measured memory or storage peak
// if that is higher. CPU above the admitted share is contention, not a lasting claim.
func (r *Reservation) charge() Resources {
	return r.Held.most(Resources{Memory: r.Peak.Memory, Storage: r.Peak.Storage})
}

// open is what Vada may use on a host: its capacity less the protected share, or less the unmanaged use if higher.
func (m *member) open() Resources { return m.Host.Capacity.minus(m.Host.Protected.most(m.Unmanaged)) }

// free is what a host has left beside its reservations.
func (s *state) free(m *member) Resources {
	free := m.open()
	for _, r := range s.liveOn(m.Host.ID) {
		free = free.minus(r.takes())
	}
	return free
}

func (m *member) fresh(p Policy, now time.Time) bool {
	return m.Boot != "" && !m.SeenAt.Before(now.Add(-p.FreshFor))
}

// noisy reports whether other work is active enough to disturb a quiet run. Memory in use is not activity. It counts
// only against what fits.
func (m *member) noisy(p Policy) bool { return m.Unmanaged.MilliCPU > p.QuietMilliCPU }

// find returns the live reservation a Ticket names, or an error that says why it has no authority.
func (s *state) find(t Ticket) (*holding, error) {
	r, ok := s.Live[t.Request]
	if !ok || r.Ticket != t {
		return nil, fmt.Errorf("%w: %s fence %d", ErrFenced, t.Request, t.Fence)
	}
	return r, nil
}

// void returns an unlaunched reservation to the queue at its original age.
func (s *state) void(r *holding, reasons ...Reason) {
	e := r.Entry
	e.Request = r.Request
	e.Voided++
	e.LastVoid = reasons
	// The void supersedes any wait that preceded this admission.
	e.LastAction, e.LastReasons = "", nil
	delete(s.Live, r.Request.ID)
	s.Queue[r.Request.ID] = &e
	s.Epoch++
}

// settle ends a reservation, returns its capacity and accounts for the physical execution. Removing it from Live makes
// this happen once.
func (s *state) settle(r *holding, phase Phase, at time.Time) (Reservation, error) {
	s.holdUnanswered(r, phase)
	r.Phase = phase
	r.ReleasedAt = later(at, r.LaunchedAt)
	if !r.StartedAt.IsZero() {
		end := r.FinishedAt
		if end.IsZero() {
			end = r.ReleasedAt
		}
		r.CostMicros = r.cost(r.StartedAt, end)
	}
	s.chargeHost(r, r.CostMicros)
	if b := s.Budgets[r.Request.Budget]; b != nil && r.Rate > 0 {
		b.Spent = addCost(b.Spent, r.CostMicros)
	}
	t := &s.Totals
	t.CostMicros = addCost(t.CostMicros, r.CostMicros)
	if r.Interference != nil && r.Interference.Count > 0 {
		t.Contaminated++
	}
	switch {
	case r.Phase == Interrupted:
		t.Interrupted++
	case r.Outcome == OutcomeSucceeded:
		t.Succeeded++
	case r.Outcome == OutcomeFailed:
		t.Failed++
	case r.Outcome == OutcomeStopped:
		t.Stopped++
	default:
		t.Unknown++
	}
	if c := r.Receipt; c != nil {
		t.TransferBytes += c.TransferBytes
		t.SetupTime += c.Setup
		t.RunTime += c.Runtime
		t.CPUTime += c.CPUTime
		s.measure(&r.Reservation)
	}
	data, err := json.Marshal(r.Reservation)
	if err != nil {
		return Reservation{}, fmt.Errorf("encode settled %s: %w", r.Request.ID, err)
	}
	delete(s.Live, r.Request.ID)
	s.editHistory()[r.Request.ID] = data
	s.Epoch++
	return r.Reservation, nil
}

// history decodes one settled Reservation.
func (s *state) history(id string) (Reservation, bool, error) {
	data, ok := s.Settled[id]
	if !ok {
		return Reservation{}, false, nil
	}
	var r Reservation
	if err := json.Unmarshal(data, &r); err != nil {
		return Reservation{}, false, fmt.Errorf("decode settled %s: %w", id, err)
	}
	return r, true, nil
}

// histories decodes every settled Reservation in admission order.
func (s *state) histories() ([]Reservation, error) {
	return s.pending(nil)
}

func (s *state) pending(closed map[string]bool) ([]Reservation, error) {
	all := make([]Reservation, 0, max(0, len(s.Settled)-len(closed)))
	for id := range s.Settled {
		if closed[id] {
			continue
		}
		r, _, err := s.history(id)
		if err != nil {
			return nil, err
		}
		all = append(all, r)
	}
	slices.SortFunc(all, byFence)
	return all, nil
}

// settled returns the account of a Ticket that has ended.
func (s *state) settled(t Ticket) (Reservation, bool, error) {
	r, ok, err := s.history(t.Request)
	return r, ok && r.Ticket == t, err
}

func later(a, b time.Time) time.Time {
	if a.Before(b) {
		return b
	}
	return a
}

// cost bounds elapsed charges by what admission committed, even if the last
// observation or receipt came long after the worker's deadline.
func (r *holding) cost(start, end time.Time) int64 {
	return min(r.CeilingMicros, price(r.Rate, max(0, end.Sub(start))))
}

// price rounds up to whole seconds and micros.
func price(rate int64, d time.Duration) int64 {
	return mulDivCeil(rate, ceilDiv(int64(d), int64(time.Second)), secondsPerHour)
}

// rate is the part of a host's hourly price that a reservation carries: its largest share of any resource.
func rate(h Host, need Resources, quiet bool) int64 {
	share := int64(ppm)
	if !quiet {
		share = need.share(h.Capacity)
	}
	return mulDivCeil(h.MicrosPerHour, share, ppm)
}

func (s *state) holdUnanswered(r *holding, phase Phase) {
	if phase == Interrupted && r.StartedAt.IsZero() {
		if s.Unanswered == nil {
			s.Unanswered = make(map[string]*holding)
		}
		s.Unanswered[r.Request.ID] = r
	}
}
