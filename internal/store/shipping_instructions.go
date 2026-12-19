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

func shippingFinished(phase string) bool {
	return IsClosedPhase(phase) || phase == "released" || phase == "done"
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
	var active ShippingDirection
	if err = json.Unmarshal([]byte(d.Text), &active); err != nil {
		return ShippingDirection{}, fmt.Errorf("decode shipping decision %s: %w", d.ClientID, err)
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
	if err != nil || shippingFinished(head.Phase) {
		return ShippingDirection{}, err
	}
	return activeShipping(ctx, q, id, at)
}

// ShippingInstructions gives the Shipper the active direction and its lifetime.
func (s *Store) ShippingInstructions(ctx context.Context, id string) (string, error) {
	d, err := s.ShippingInstruction(ctx, id, time.Now())
	if err != nil || d.Text == "" {
		return "", err
	}
	if d.Until == "" {
		return d.Text, nil
	}
	return d.Text + " (until " + d.Until + ")", nil
}

// SetShippingInstruction appends to the Change decision history. An empty
// instruction clears the active direction. Never resume a paused Change here.
func (s *Store) SetShippingInstruction(ctx context.Context, id, text string, until time.Time, maker Maker, at time.Time) error {
	next := ShippingDirection{Text: strings.TrimSpace(text)}
	if !until.IsZero() {
		if next.Text == "" || !until.After(at) {
			return RefusalError("until needs a shipping instruction and a future instant")
		}
		next.Until = until.UTC().Format(time.RFC3339Nano)
	}
	return s.write(ctx, func(q *sqlcgen.Queries) error {
		head, err := epicHead(ctx, q, id)
		if err != nil {
			return err
		}
		if maker.By != MakerOwner && !(maker.By == MakerConversation && maker.Session != "" && maker.Session == head.Steerer) {
			return RefusalError("only the owner or this Change's steering conversation can direct shipping")
		}
		if shippingFinished(head.Phase) {
			return RefusalError("this Change has finished shipping")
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
		_, err = insertDecision(ctx, q, id, fmt.Sprintf("%s%d", shippingPrefix, seq+1), string(body), 0, maker, owed, at)
		return err
	})
}
