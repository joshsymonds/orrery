package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Shipping decisions share the release journal and its transactional Change
// notifications. They do not count as successful steps, reviews or landings.
const (
	ReleasePartShipping = "shipping"
	ShippingReady       = "ready"
	ShippingSelected    = "selected"
	ShippingWaiting     = "waiting"
	ShippingReturned    = "returned"
)

// Shipping is the durable decision for one release group or wait.
type Shipping struct {
	ID           string            `json:"id,omitempty"`
	Target       string            `json:"target,omitempty"`
	Destination  string            `json:"destination,omitempty"`
	Reason       string            `json:"reason,omitempty"`
	State        string            `json:"state,omitempty"`
	Members      []string          `json:"members,omitempty"`
	Reconsider   time.Time         `json:"reconsider,omitempty"`
	Input        string            `json:"input,omitempty"`
	Instructions string            `json:"instructions,omitempty"`
	Mandate      string            `json:"mandate,omitempty"`
	Bindings     map[string]string `json:"bindings,omitempty"`
	Origin       string            `json:"origin,omitempty"`
	Branch       string            `json:"branch,omitempty"`
}

// Shipping returns the last decision, including after the Change lands.
func (s *Store) Shipping(ctx context.Context, id string) (Shipping, error) {
	runs, err := readReleaseRuns(ctx, sqlcgen.New(s.read), id)
	if err != nil {
		return Shipping{}, err
	}
	return LastShipping(runs)
}

// LastShipping returns the latest Shipper event in release history.
func LastShipping(runs []ReleaseRun) (Shipping, error) {
	for _, r := range slices.Backward(runs) {
		if r.Part == ReleasePartShipping {
			return decodeShipping(r.Evidence)
		}
	}
	return Shipping{}, nil
}

func decodeShipping(raw string) (Shipping, error) {
	var d Shipping
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			return d, fmt.Errorf("read Shipper decision: %w", err)
		}
	}
	return d, nil
}

// ShippingEntry describes the inputs to a decision. Only release nodes that
// reached the clean handoff can contribute. Earlier phases inform timing.
type ShippingEntry struct {
	ID           string            `json:"id"`
	Repository   string            `json:"repository"`
	Host         string            `json:"host"`
	Title        string            `json:"title"`
	Phase        string            `json:"phase"`
	Tip          string            `json:"tip"`
	Path         string            `json:"path"`
	Contract     string            `json:"contract"`
	Dependencies string            `json:"dependencies"`
	Plan         int64             `json:"plan"`
	Version      int64             `json:"version"`
	Attempt      int64             `json:"attempt"`
	Mark         int64             `json:"mark"`
	Since        int64             `json:"since"`
	Decisions    int64             `json:"decisions"`
	Blocked      bool              `json:"blocked"`
	Steps        []EpicReleaseStep `json:"steps"`
	Last         Shipping          `json:"last"`
}

// Ready reports whether the release node is active and unheld.
func (e ShippingEntry) Ready() bool {
	return e.Phase == PhaseReleasing && e.Path != "" && !e.Blocked
}

// Conflicts checks for a shared checkout, Git origin or deployment
// destination in different repositories. Branches and tag names are local
// to a repository.
func (e ShippingEntry) Conflicts(other ShippingEntry) bool {
	if e.Repository == other.Repository || e.Last.Destination != "" && e.Last.Destination == other.Last.Destination {
		return true
	}
	for _, a := range e.Steps {
		if a.Target == "" || a.Kind == releasestep.KindPushMain || a.Kind == releasestep.KindTag {
			continue
		}
		for _, b := range other.Steps {
			if b.Target == a.Target && b.Kind != releasestep.KindPushMain && b.Kind != releasestep.KindTag {
				return true
			}
		}
	}
	return false
}

// Only the latest decision per Change is needed. Do not read task history,
// step prompts, proof bodies or output tails while holding the writer.
const shippingRows = `
SELECT e.id,e.repository,e.host,e.title,e.phase,e.stored_base,e.phase_at,
 coalesce(n.path,''),coalesce(n.attempt,0),coalesce(n.mark,0),
 e.paused<>0 OR e.parked<>'' OR e.superseded_by<>'' OR h.epic IS NOT NULL OR
 EXISTS(SELECT FROM epic_release_runs r WHERE r.epic=e.id AND r.part='stop' AND r.attempt=n.attempt),
 coalesce(h.predecessors,''),coalesce(c.contract,''),coalesce(c.revision,0),coalesce(c.version,0),
 coalesce((SELECT max(seq) FROM epic_decisions WHERE epic=e.id),0),
 coalesce((SELECT evidence FROM epic_release_runs WHERE epic=e.id AND part='shipping'
 ORDER BY attempt DESC,position DESC LIMIT 1),'')
FROM epics e
LEFT JOIN epic_node_runs n ON n.epic=e.id AND n.kind='release' AND n.state='running'
LEFT JOIN delivery_holds h ON h.epic=e.id
LEFT JOIN LATERAL (SELECT contract,revision,version FROM delivery_changes
 WHERE change_id=e.id ORDER BY revision DESC LIMIT 1) c ON true
WHERE e.phase NOT IN ('released','done','closed_superseded','closed_shipped','closed_abandoned','verifying')
AND EXISTS(SELECT FROM epic_release_steps WHERE epic=e.id)
ORDER BY e.phase_at,e.id`

func shippingRowsOf(ctx context.Context, db sqlcgen.DBTX) (all []ShippingEntry, err error) {
	rows, err := db.QueryContext(ctx, shippingRows)
	if err != nil {
		return nil, fmt.Errorf("list publication queue: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()

	for rows.Next() {
		var e ShippingEntry
		var raw string
		if err = rows.Scan(
			&e.ID,
			&e.Repository,
			&e.Host,
			&e.Title,
			&e.Phase,
			&e.Tip,
			&e.Since,
			&e.Path,
			&e.Attempt,
			&e.Mark,
			&e.Blocked,
			&e.Dependencies,
			&e.Contract,
			&e.Plan,
			&e.Version,
			&e.Decisions,
			&raw,
		); err != nil {
			return nil, fmt.Errorf("scan publication queue: %w", err)
		}
		e.Last, err = decodeShipping(raw)
		if err != nil {
			return nil, err
		}
		all = append(all, e)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read publication queue: %w", err)
	}
	return all, nil
}

func shippingQueue(ctx context.Context, db sqlcgen.DBTX, id string) ([]ShippingEntry, error) {
	all, err := shippingRowsOf(ctx, db)
	if err != nil {
		return nil, err
	}
	q := sqlcgen.New(db)
	index := -1
	for i := range all {
		if all[i].ID == id {
			index = i
		}
		all[i].Steps, err = releaseStepsOf(ctx, q, all[i].ID)
		if err != nil {
			return nil, err
		}
	}
	if index < 0 {
		return nil, proof.ErrStale
	}
	own := all[index]
	return slices.DeleteFunc(all, func(e ShippingEntry) bool { return !own.Conflicts(e) }), nil
}

// ShippingQueue returns the conflicting publication and deployment work.
func (s *Store) ShippingQueue(ctx context.Context, id string) ([]ShippingEntry, error) {
	var queue []ShippingEntry
	err := readEngineDBTx(ctx, s.read, func(db sqlcgen.DBTX) error {
		var err error
		queue, err = shippingQueue(ctx, db, id)
		return err
	})
	return queue, err
}

// ShippingInput identifies the facts visible to one selection.
func ShippingInput(queue []ShippingEntry) string {
	// A wait must not invalidate itself. Sequence the next model start by
	// the decision ID separately, so an elapsed deadline cannot replay it.
	facts := slices.Clone(queue)
	for i := range facts {
		facts[i].Last = Shipping{Destination: facts[i].Last.Destination}
	}
	raw, err := json.Marshal([]any{"shipping-input-v1", facts})
	if err != nil {
		return ""
	}
	return proofHash(raw)
}

// DecideShipping stores a decision only if its observed queue is still current.
func (s *Store) DecideShipping(ctx context.Context, id string, seen []ShippingEntry, d Shipping, at time.Time) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queue, err := shippingQueue(ctx, db, id)
		if err != nil {
			return err
		}
		if d.Input == "" || d.Input != ShippingInput(queue) || len(queue) != len(seen) {
			return proof.ErrStale
		}
		for i, e := range queue {
			if e.Last.ID != seen[i].Last.ID || e.Phase == PhaseReleasing && e.Last.State == ShippingSelected {
				return proof.ErrStale
			}
		}
		if validationErr := validateShipping(queue, d, at); validationErr != nil {
			return validationErr
		}
		d.Bindings = make(map[string]string)
		for _, entry := range queue {
			if slices.Contains(d.Members, entry.ID) {
				d.Bindings[entry.ID] = entry.binding()
			}
		}
		return writeShipping(ctx, sqlcgen.New(db), queue, d, at)
	})
}

func validateShipping(queue []ShippingEntry, d Shipping, at time.Time) error {
	if d.ID == "" || strings.TrimSpace(d.Reason) == "" {
		return errors.New("shipping decision needs identity and reason")
	}
	if d.State == ShippingWaiting && d.Reconsider.After(at) && len(d.Members) == 0 {
		return nil
	}
	if d.State != ShippingSelected || len(d.Members) == 0 {
		return errors.New("select ready work or give a future reconsideration time")
	}
	seen := make(map[string]bool)
	for _, id := range d.Members {
		i := slices.IndexFunc(
			queue,
			func(e ShippingEntry) bool {
				return e.ID == id && e.Ready() && e.Repository == d.Target && e.Last.Destination == d.Destination
			},
		)
		if i < 0 || seen[id] {
			return fmt.Errorf("invalid Shipper member %q", id)
		}
		seen[id] = true
	}
	return nil
}

func writeShipping(ctx context.Context, q *sqlcgen.Queries, queue []ShippingEntry, d Shipping, at time.Time) error {
	for _, e := range queue {
		if !e.Ready() || len(d.Members) > 0 && !slices.Contains(d.Members, e.ID) {
			continue
		}
		d.Destination = e.Last.Destination
		data, err := json.Marshal(d)
		if err != nil {
			return fmt.Errorf("encode shipping decision: %w", err)
		}
		run := ReleaseRun{
			Part:     ReleasePartShipping,
			Step:     d.ID,
			Start:    e.Tip,
			End:      d.State,
			Reason:   d.Reason,
			Evidence: string(data),
			Attempt:  e.Attempt,
			At:       at,
		}
		if appendErr := appendRelease(ctx, q, e.ID, run); appendErr != nil {
			return appendErr
		}
	}
	return nil
}
