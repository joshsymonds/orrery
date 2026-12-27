// Package fleet owns the durable capacity ledger for Scheduling and plans the whole queue against it. One versioned
// record holds the hosts, the queue of every Design, reservations, budgets and measurements. Each operation reads that
// record, decides, and replaces it only if nobody else did, so any number of controllers can share it.
//
// A caller enqueues a Request, runs Schedule after each material event, and dispatches every reservation in the
// Reserved phase. Launch rechecks eligibility and grants the start. Finish records the worker's receipt, and Release
// returns the capacity once cleanup is verified. Every operation can be repeated after a lost reply.
package fleet

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	// ErrConflict means a Storage save did not follow the stored version, or an ID was reused for something else.
	ErrConflict = errors.New("fleet record conflict")
	// ErrFenced means a Ticket was replaced or never existed. The holder has no right to start or report.
	ErrFenced = errors.New("fleet ticket is not current")
	// ErrStale means facts are older than the ledger's: an Offer or observation that has been overtaken.
	ErrStale = errors.New("fleet decision or observation is stale")
	// ErrInvalid means the call cannot be carried out as given.
	ErrInvalid = errors.New("invalid fleet operation")
	// ErrBusy means live reservations prevent the operation.
	ErrBusy = errors.New("fleet host has live reservations")
	// ErrUnknown means nothing has the given ID.
	ErrUnknown = errors.New("unknown fleet subject")
)

// IneligibleError reports why a host may no longer start a reservation. The Request is back in the queue.
type IneligibleError struct {
	Ticket  Ticket
	Reasons []Reason
}

func (e *IneligibleError) Error() string {
	parts := make([]string, 0, len(e.Reasons))
	for _, r := range e.Reasons {
		parts = append(parts, strings.TrimSpace(string(r.Code)+" "+r.Detail))
	}
	return fmt.Sprintf("launch of %s refused: %s", e.Ticket.Request, strings.Join(parts, "; "))
}

// Storage keeps the one fleet record. Load returns version 0 and no data before the first save. Save stores data as
// version, which must be exactly one above the stored version, and otherwise returns an error matching ErrConflict
// and changes nothing. After any other error the save may have happened. The ledger's operations tolerate that.
type Storage interface {
	Load(ctx context.Context) (version int64, data []byte, err error)
	Save(ctx context.Context, version int64, data []byte) error
}

// Memory is a Storage for tests and simulations. Several ledgers can share one.
type Memory struct {
	mu      sync.Mutex
	version int64
	data    []byte
}

// Load returns the stored record.
func (m *Memory) Load(context.Context) (int64, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.version, slices.Clone(m.data), nil
}

// Save replaces the stored record when version follows it.
func (m *Memory) Save(_ context.Context, version int64, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if version != m.version+1 {
		return fmt.Errorf("%w: save version %d over %d", ErrConflict, version, m.version)
	}
	m.version, m.data = version, slices.Clone(data)
	return nil
}

// Policy tunes placement. DefaultPolicy gives usable values.
type Policy struct {
	// FreshFor is how long an observation supports new admissions and launches.
	FreshFor time.Duration
	// LaunchWithin is how long an admission may stay unlaunched.
	LaunchWithin time.Duration
	// AgeStep raises effective priority by one per step waited. StarveAfter puts a Request ahead of all younger work
	// and in order of age.
	AgeStep, StarveAfter time.Duration
	// DecideWithin bounds how long one Request can wait on Offers. Zero never offers and always takes the default.
	DecideWithin time.Duration
	// MaterialWait is the smallest estimated difference in waiting worth offering.
	MaterialWait time.Duration
	// QuietMilliCPU is the unmanaged CPU use, in thousandths of a CPU, that a quiet run tolerates.
	QuietMilliCPU int64
}

// DefaultPolicy returns the policy for ordinary use.
func DefaultPolicy() Policy {
	const (
		quietCPU     = 250
		launchWithin = 2 * time.Minute
		decideWithin = 30 * time.Second
		// ageStep was chosen by replay. Shorter steps wait on arrival order more, longer ones let the tail grow.
		ageStep = 30 * time.Minute
	)
	return Policy{
		FreshFor: time.Minute, LaunchWithin: launchWithin, AgeStep: ageStep, StarveAfter: time.Hour,
		DecideWithin: decideWithin, MaterialWait: time.Minute,
		QuietMilliCPU: quietCPU,
	}
}

// Ledger operates on the fleet record in one Storage. It is safe for concurrent use.
type Ledger struct {
	storage Storage
	policy  Policy
	now     func() time.Time
	mu      sync.Mutex
	cached  *record
}

// New returns a Ledger. now supplies the time for every decision.
func New(storage Storage, policy Policy, now func() time.Time) *Ledger {
	return &Ledger{storage: storage, policy: policy, now: now}
}
