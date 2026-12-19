// Package ledger stores delivery assessments in PostgreSQL for the replacement
// experiment. Claims keep every revision, an observation is shared by exact
// measurement, and each decision belongs to one claim revision.
package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/store/postgres"
)

// Ledger implements delivery.Ledger. Every change goes through the store's
// guarded writer. A read is one indexed query and holds no transaction.
type Ledger struct {
	db     *sql.DB
	writer postgres.Writer
}

var _ delivery.Ledger = (*Ledger)(nil)

// New keeps one set of commit receipts for the life of the ledger.
func New(db *sql.DB) *Ledger {
	return &Ledger{db: db, writer: postgres.Writer{Pool: db, Receipts: &postgres.Receipts{}}}
}

// Bind appends a changed claim. Repeating an active claim cannot hide its verdict.
func (l *Ledger) Bind(ctx context.Context, c delivery.Claim, edit delivery.Edit) error {
	if !complete(c.Candidate, c.Recipe, c.Inputs, c.Sample, c.Agreement, c.Assertion, c.Target, c.Author) {
		return delivery.ErrInvalid
	}
	return l.revise(ctx, c, edit, false)
}

// Withdraw ends the active revision while preserving its measurement and verdict.
func (l *Ledger) Withdraw(ctx context.Context, deliveryID, id string, edit delivery.Edit) error {
	return l.revise(ctx, delivery.Claim{Measurement: delivery.Measurement{Delivery: deliveryID}, ID: id}, edit, true)
}

func (l *Ledger) revise(ctx context.Context, c delivery.Claim, edit delivery.Edit, withdraw bool) error {
	if edit.Previous < 0 || edit.Previous == math.MaxInt64 || !complete(c.Delivery, c.ID, edit.Actor, edit.Reason) {
		return delivery.ErrInvalid
	}
	return l.write(ctx, "revise claim "+c.ID, func(tx *sql.Tx) error {
		current, err := read(ctx, tx, c.Delivery, c.ID, 0)
		if err != nil && !errors.Is(err, delivery.ErrMissing) {
			return err
		}
		if withdraw {
			if current.Revision == 0 {
				return delivery.ErrMissing
			}
			c = current.Claim
		}
		same := c == current.Claim && current.Withdrawn == withdraw
		if same && replay(current, edit) {
			return nil
		}
		if same || current.Revision != edit.Previous {
			return delivery.ErrStale
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO delivery.claims
            (delivery, id, revision, candidate, recipe, inputs, sample, agreement, assertion, target,
             author, actor, reason, withdrawn)
            VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
			c.Delivery, c.ID, edit.Previous+1, c.Candidate, c.Recipe, c.Inputs, c.Sample,
			c.Agreement, c.Assertion, c.Target, c.Author, edit.Actor, edit.Reason, withdraw)
		if err != nil {
			return fmt.Errorf("append claim revision: %w", err)
		}
		return nil
	})
}

func replay(current delivery.Assessment, edit delivery.Edit) bool {
	return current.Revision == edit.Previous+1 && current.ChangedBy == edit.Actor && current.Reason == edit.Reason
}

// Record stores an observation once. Retrying the same observation is
// harmless. A different one for the same measurement or attempt is refused and
// the original, including its producer, remains.
func (l *Ledger) Record(ctx context.Context, o delivery.Observation) error {
	m := o.Measurement
	action := "record observation " + o.Attempt
	if !complete(m.Delivery, m.Candidate, m.Recipe, m.Inputs, m.Sample, o.Attempt, o.Producer, o.Artifact) {
		return fmt.Errorf("%s: %w", action, delivery.ErrInvalid)
	}
	fields := []any{m.Delivery, m.Candidate, m.Recipe, m.Inputs, m.Sample, o.Attempt, o.Producer, o.Artifact}
	return l.write(ctx, action, func(tx *sql.Tx) error {
		added, err := tx.ExecContext(ctx, `INSERT INTO delivery.observations
			(delivery, candidate, recipe, inputs, sample, attempt, producer, artifact)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT DO NOTHING`, fields...)
		if err != nil {
			return fmt.Errorf("insert observation: %w", err)
		}
		n, err := added.RowsAffected()
		if err != nil {
			return fmt.Errorf("count inserted observation: %w", err)
		}
		if n == 1 {
			return nil
		}
		var same bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM delivery.observations
			WHERE delivery = $1 AND candidate = $2 AND recipe = $3 AND inputs = $4 AND sample = $5
			AND attempt = $6 AND producer = $7 AND artifact = $8)`, fields...).Scan(&same)
		if err != nil {
			return fmt.Errorf("compare recorded observation: %w", err)
		}
		if !same {
			return fmt.Errorf("measurement or attempt already has another observation: %w", delivery.ErrStale)
		}
		return nil
	})
}

// Each claim revision joins the observation of its exact measurement and the
// decision recorded for that revision.
const evidence = `
FROM delivery.claims c
LEFT JOIN delivery.observations o ON (o.delivery, o.candidate, o.recipe, o.inputs, o.sample)
	= (c.delivery, c.candidate, c.recipe, c.inputs, c.sample)
LEFT JOIN delivery.decisions d ON (d.delivery, d.id, d.revision) = (c.delivery, c.id, c.revision)
`

// readAssessment takes the newest revision up to $3 from the primary key.
const readAssessment = `SELECT c.revision, c.candidate, c.recipe, c.inputs, c.sample,
	c.agreement, c.assertion, c.target, c.author, c.withdrawn, c.actor, c.reason, c.changed_at, o.observed_at, d.decided_at,
	coalesce(o.attempt, ''), coalesce(o.producer, ''), coalesce(o.artifact, ''),
	coalesce(d.attempt, ''), coalesce(d.reviewer, ''), coalesce(d.verdict, ''), coalesce(d.reason, '')` +
	evidence + `WHERE c.delivery = $1 AND c.id = $2 AND c.revision <= $3
ORDER BY c.revision DESC LIMIT 1`

// Read returns the requested revision, or the current one for revision zero.
func (l *Ledger) Read(ctx context.Context, deliveryID, id string, revision int64) (delivery.Assessment, error) {
	return read(ctx, l.db, deliveryID, id, revision)
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func read(ctx context.Context, db querier, deliveryID, id string, revision int64) (delivery.Assessment, error) {
	if revision < 0 || !complete(deliveryID, id) {
		return delivery.Assessment{}, fmt.Errorf("read claim %s: %w", id, delivery.ErrInvalid)
	}
	upTo := revision
	if upTo == 0 {
		upTo = math.MaxInt64
	}
	a := delivery.Assessment{Claim: delivery.Claim{ID: id, Measurement: delivery.Measurement{Delivery: deliveryID}}}
	c := &a.Claim
	var o delivery.Observation
	var d delivery.Decision
	err := db.QueryRowContext(ctx, readAssessment, deliveryID, id, upTo).Scan(
		&a.Revision, &c.Candidate, &c.Recipe, &c.Inputs, &c.Sample, &c.Agreement, &c.Assertion, &c.Target, &c.Author, &a.Withdrawn, &a.ChangedBy, &a.Reason, &a.ChangedAt, &a.ObservedAt, &a.DecidedAt,
		&o.Attempt, &o.Producer, &o.Artifact, &d.Attempt, &d.Reviewer, (*string)(&d.Verdict), &d.Reason)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && revision != 0 && a.Revision != revision) {
		return delivery.Assessment{}, fmt.Errorf("read claim %s revision %d: %w", id, revision, delivery.ErrMissing)
	}
	if err != nil {
		return delivery.Assessment{}, fmt.Errorf("read claim %s: %w", id, err)
	}
	if o.Attempt != "" {
		o.Measurement = c.Measurement
		a.Observation = &o
	}
	if d.Attempt != "" {
		a.Decision = &d
	}
	return a, nil
}

// Decide records an independent judgment of the exact current, active claim
// revision. Retrying the same decision is harmless; a different one is refused
// and the first remains.
func (l *Ledger) Decide(
	ctx context.Context, deliveryID, id string, revision int64, decision delivery.Decision,
) error {
	action := fmt.Sprintf("decide claim %s revision %d", id, revision)
	if revision < 1 || !known(decision.Verdict) ||
		!complete(deliveryID, id, decision.Attempt, decision.Reviewer, decision.Reason) {
		return fmt.Errorf("%s: %w", action, delivery.ErrInvalid)
	}
	return l.write(ctx, action, func(tx *sql.Tx) error {
		a, err := read(ctx, tx, deliveryID, id, 0)
		if err != nil {
			return err
		}
		if a.Withdrawn || a.Revision != revision {
			return delivery.ErrStale
		}
		if a.Observation == nil {
			return delivery.ErrMissing
		}
		if decision.Attempt != a.Observation.Attempt ||
			strings.TrimSpace(a.Claim.Author) == strings.TrimSpace(decision.Reviewer) {
			return delivery.ErrInvalid
		}
		if a.Decision != nil {
			if *a.Decision == decision {
				return nil
			}
			return delivery.ErrStale
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO delivery.decisions
			(delivery, id, revision, attempt, reviewer, verdict, reason) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			deliveryID, id, revision, decision.Attempt, decision.Reviewer, string(decision.Verdict), decision.Reason)
		if err != nil {
			return fmt.Errorf("insert decision: %w", err)
		}
		return nil
	})
}

func (l *Ledger) write(ctx context.Context, action string, fn func(*sql.Tx) error) error {
	if _, err := l.writer.Write(ctx, nil, fn); err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

// complete reports whether every identity and text is present. A blank
// identity is unknown and can never be shared or cited.
func complete(fields ...string) bool {
	for _, field := range fields {
		if strings.TrimSpace(field) == "" {
			return false
		}
	}
	return true
}

func known(v delivery.Verdict) bool {
	switch v {
	case delivery.Supported, delivery.Refuted, delivery.Missing, delivery.Contradictory:
		return true
	}
	return false
}
