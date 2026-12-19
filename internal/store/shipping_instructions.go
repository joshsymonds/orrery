package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

const shippingPrefix = "shipping:"

// ShippingDirection is advisory. A pause or a required check always takes precedence.
type ShippingDirection struct {
	Text  string `json:"instruction"`
	Until string `json:"until,omitempty"`
}

// Check the same phases and release steps as the queue. A published
// contribution remains in the queue until release completes, but a new
// instruction cannot withdraw its first effect. A replan starts over.
func shippingInactivity(ctx context.Context, db sqlcgen.DBTX, head sqlcgen.Epic) (string, bool, error) {
	if IsClosedPhase(head.Phase) || ShippedPhase(head.Phase) {
		return "shipping is inactive for this Change (" + head.Phase + ")", false, nil
	}
	var steps, published bool
	err := db.QueryRowContext(ctx, `
SELECT EXISTS(SELECT FROM epic_release_steps WHERE epic=$1),
       EXISTS(SELECT FROM epic_release_runs WHERE epic=$1 AND part='release' AND position=1 AND passed
         AND attempt > (SELECT coalesce(max(attempt),-1) FROM epic_release_runs WHERE epic=$1 AND part='replan'))`,
		head.ID).Scan(&steps, &published)
	if err != nil {
		return "", false, fmt.Errorf("check shipping eligibility: %w", err)
	}
	if !steps {
		return "this Change has no release steps", false, nil
	}
	if published {
		return "the first release step already succeeded. Instructions cannot change the published group", true, nil
	}
	return "", false, nil
}

// Read the latest decision first. Clearing or expiring a replacement must never
// reactivate the previous instruction.
func activeShipping(ctx context.Context, q *sqlcgen.Queries, id string, at time.Time) (ShippingDirection, error) {
	d, err := q.LatestShippingInstruction(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ShippingDirection{}, nil
	}
	if err != nil {
		return ShippingDirection{}, fmt.Errorf("read shipping decision: %w", err)
	}
	return decodeDirection(d.Text, d.ClientID, at)
}

func decodeDirection(text, id string, at time.Time) (ShippingDirection, error) {
	var active ShippingDirection
	if err := json.Unmarshal([]byte(text), &active); err != nil {
		return ShippingDirection{}, fmt.Errorf("decode shipping decision %s: %w", id, err)
	}
	if active.Until != "" {
		expiry, err := time.Parse(time.RFC3339, active.Until)
		if err != nil {
			return ShippingDirection{}, fmt.Errorf("shipping expiry: %w", err)
		}
		if !at.Before(expiry) {
			return ShippingDirection{}, nil
		}
	}
	return active, nil
}

// ShippingInstruction reports the current instruction for one contribution.
func (s *Store) ShippingInstruction(ctx context.Context, id string, at time.Time) (ShippingDirection, error) {
	q := sqlcgen.New(s.read)
	head, err := epicHead(ctx, q, id)
	if err != nil {
		return ShippingDirection{}, err
	}
	reason, _, err := shippingInactivity(ctx, s.read, head)
	if err != nil || reason != "" {
		return ShippingDirection{}, err
	}
	return activeShipping(ctx, q, id, at)
}

// SetShippingInstruction appends to the Change decision history. An empty
// instruction clears the active direction. Never resume a paused Change here.
func (s *Store) SetShippingInstruction(
	ctx context.Context,
	id, text string,
	until time.Time,
	maker Maker,
	at time.Time,
) error {
	next := ShippingDirection{Text: strings.TrimSpace(text)}
	if !until.IsZero() {
		if next.Text == "" || !until.After(at) {
			return RefusalError("until needs a shipping instruction and a future instant")
		}
		next.Until = until.UTC().Format(time.RFC3339Nano)
	}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		q := sqlcgen.New(db)
		head, err := epicHead(ctx, q, id)
		if err != nil {
			return err
		}
		if checkErr := checkShippingWrite(ctx, db, head, maker); checkErr != nil {
			return checkErr
		}
		current, err := activeShipping(ctx, q, id, at)
		if err != nil || current == next {
			return err
		}
		seq, err := q.MaxEpicDecisionSeq(ctx, id)
		if err != nil {
			return fmt.Errorf("read shipping decision sequence: %w", err)
		}
		body, err := json.Marshal(next)
		if err != nil {
			return fmt.Errorf("encode shipping instruction: %w", err)
		}
		owed, err := ownerRecipient(ctx, q, id, maker)
		if err != nil {
			return err
		}
		_, err = insertDecision(
			ctx,
			q,
			id,
			fmt.Sprintf("%s%d", shippingPrefix, seq+1),
			string(body),
			0,
			maker,
			owed,
			at,
		)
		return err
	})
}

// ShippingInstruction reports whether a decision is part of a Change's
// shipping history. Only the Shipper receives the current direction.
func (d EpicDecision) ShippingInstruction() bool { return strings.HasPrefix(d.ID, shippingPrefix) }

func checkShippingWrite(ctx context.Context, db sqlcgen.DBTX, head sqlcgen.Epic, maker Maker) error {
	owner := maker == (Maker{By: MakerOwner})
	steerer := maker.By == MakerConversation && maker.Session != "" && maker.Session == head.Steerer
	if !owner && !steerer {
		return RefusalError("only the owner or this Change's steering conversation can direct shipping")
	}
	reason, _, err := shippingInactivity(ctx, db, head)
	if err != nil {
		return err
	}
	if reason != "" {
		return RefusalError(reason)
	}
	return nil
}

// ShippingStatus pairs one contribution's effective direction and holds with
// the decision occupying its target, which may belong to other Changes.
type ShippingStatus struct {
	Phase, Inactive    string
	Blocked, Published bool
	Direction          ShippingDirection
	Decision           Shipping
}

// ShippingStatus reads the Change and the decision for its target together.
func (s *Store) ShippingStatus(ctx context.Context, id string, at time.Time) (ShippingStatus, error) {
	var status ShippingStatus
	err := readEngineDBTx(ctx, s.read, func(db sqlcgen.DBTX) error {
		q := sqlcgen.New(db)
		head, err := epicHead(ctx, q, id)
		if err != nil {
			return err
		}
		status.Phase = head.Phase
		status.Inactive, status.Published, err = shippingInactivity(ctx, db, head)
		if err != nil {
			return err
		}
		if ShippedPhase(head.Phase) {
			status.Decision, err = landedShipping(ctx, q, id)
			return err
		}
		if status.Inactive != "" && !status.Published {
			return nil
		}
		queue, err := shippingQueue(ctx, db, id, at)
		if err != nil {
			return err
		}
		status.Decision = targetDecision(queue, at)
		for i := range queue {
			if queue[i].ID == id {
				status.Blocked = queue[i].Blocked
				status.Direction = queue[i].Direction
				break
			}
		}
		if status.Published {
			status.Direction = ShippingDirection{}
		}
		if status.Decision.Target == "" {
			status.Decision.Target = head.Repository
		}
		return nil
	})
	return status, err
}

// A landed Change keeps its own selection for inspection. It must never
// inherit a newer group occupying the same target.
func landedShipping(ctx context.Context, q *sqlcgen.Queries, id string) (Shipping, error) {
	runs, err := readReleaseRuns(ctx, q, id)
	if err != nil {
		return Shipping{}, err
	}
	last, err := LastShipping(runs)
	if err != nil || last.State != ShippingSelected {
		return Shipping{}, err
	}
	return last, nil
}

// Use the same election as selectShipment. A selection survives arrivals.
// A wait belongs to the first ready Change and expires with its inputs.
func targetDecision(queue []ShippingEntry, at time.Time) Shipping {
	var first *Shipping
	for i := range queue {
		e := &queue[i]
		if e.Phase == PhaseReleasing && e.Last.State == ShippingSelected {
			return e.Last
		}
		if first == nil && e.Ready() {
			first = &e.Last
		}
	}
	if first != nil && first.State == ShippingWaiting && at.Before(first.Reconsider) &&
		first.Input == ShippingInput(queue) {
		return *first
	}
	return Shipping{}
}
