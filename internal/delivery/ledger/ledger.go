// Package ledger stores delivery assessments in PostgreSQL for the replacement
// experiment. Claims keep every revision, an observation is shared by exact
// measurement, and each decision belongs to one claim revision.
package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/store/postgres"
)

//go:embed schema.sql
var schema string

// Install adds the ledger tables to a freshly initialized disposable
// controller. PostgreSQL runs the multi-statement script as one transaction.
func Install(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("install delivery ledger: %w", err)
	}
	return nil
}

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

// Bind appends the next revision of a claim. Previous is zero for a new claim.
func (l *Ledger) Bind(ctx context.Context, claim delivery.Claim, previous int64) error {
	m := claim.Measurement
	action := "bind claim " + claim.ID
	if previous < 0 || !complete(m.Delivery, m.Candidate, m.Recipe, m.Inputs, m.Sample,
		claim.ID, claim.Agreement, claim.Assertion, claim.Target) {
		return fmt.Errorf("%s: %w", action, delivery.ErrInvalid)
	}
	return l.write(ctx, action, func(tx *sql.Tx) error {
		current, err := head(ctx, tx, m.Delivery, claim.ID)
		if err != nil {
			return err
		}
		if current != previous {
			return moved(current, previous)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO ledger_claims
			(delivery, id, revision, candidate, recipe, inputs, sample, agreement, assertion, target)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			m.Delivery, claim.ID, previous+1, m.Candidate, m.Recipe, m.Inputs, m.Sample,
			claim.Agreement, claim.Assertion, claim.Target)
		if err != nil {
			return fmt.Errorf("append claim revision: %w", err)
		}
		return nil
	})
}

// Withdraw appends a revision that keeps the claim and records why it no
// longer applies. Earlier revisions and their decisions stay readable.
func (l *Ledger) Withdraw(ctx context.Context, deliveryID, id string, previous int64, reason string) error {
	action := "withdraw claim " + id
	if previous < 0 || !complete(deliveryID, id, reason) {
		return fmt.Errorf("%s: %w", action, delivery.ErrInvalid)
	}
	return l.write(ctx, action, func(tx *sql.Tx) error {
		current, err := head(ctx, tx, deliveryID, id)
		if err != nil {
			return err
		}
		if current == 0 || current != previous {
			return moved(current, previous)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO ledger_claims
			(delivery, id, revision, candidate, recipe, inputs, sample, agreement, assertion, target, withdrawn)
			SELECT delivery, id, $4, candidate, recipe, inputs, sample, agreement, assertion, target, $5
			FROM ledger_claims WHERE delivery = $1 AND id = $2 AND revision = $3`,
			deliveryID, id, previous, previous+1, reason)
		if err != nil {
			return fmt.Errorf("append withdrawal: %w", err)
		}
		return nil
	})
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
		added, err := tx.ExecContext(ctx, `INSERT INTO ledger_observations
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
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM ledger_observations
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
	FROM ledger_claims c
	LEFT JOIN ledger_observations o
		ON (o.delivery, o.candidate, o.recipe, o.inputs, o.sample) = (c.delivery, c.candidate, c.recipe, c.inputs, c.sample)
	LEFT JOIN ledger_decisions d
		ON (d.delivery, d.id, d.revision) = (c.delivery, c.id, c.revision)`

// Read returns the requested revision, or the current one for revision zero.
func (l *Ledger) Read(ctx context.Context, deliveryID, id string, revision int64) (delivery.Assessment, error) {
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
	err := l.db.QueryRowContext(ctx, `SELECT c.revision, c.candidate, c.recipe, c.inputs, c.sample,
			c.agreement, c.assertion, c.target, c.withdrawn,
			coalesce(o.attempt, ''), coalesce(o.producer, ''), coalesce(o.artifact, ''),
			coalesce(d.attempt, ''), coalesce(d.reviewer, ''), coalesce(d.verdict, ''), coalesce(d.reason, '')`+
		evidence+`
		WHERE c.delivery = $1 AND c.id = $2 AND c.revision <= $3
		ORDER BY c.revision DESC LIMIT 1`, deliveryID, id, upTo).Scan(
		&a.Revision, &c.Candidate, &c.Recipe, &c.Inputs, &c.Sample, &c.Agreement, &c.Assertion, &c.Target, &a.Withdrawn,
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
		var s judged
		err := tx.QueryRowContext(ctx, `SELECT c.withdrawn = '' AND c.revision =
				(SELECT max(revision) FROM ledger_claims WHERE delivery = $1 AND id = $2),
			coalesce(o.attempt, ''), coalesce(o.producer, ''),
			coalesce(d.attempt, ''), coalesce(d.reviewer, ''), coalesce(d.verdict, ''), coalesce(d.reason, '')`+
			evidence+`
			WHERE c.delivery = $1 AND c.id = $2 AND c.revision = $3`, deliveryID, id, revision).Scan(
			&s.active, &s.attempt, &s.producer,
			&s.prior.Attempt, &s.prior.Reviewer, (*string)(&s.prior.Verdict), &s.prior.Reason)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("claim revision not found: %w", delivery.ErrMissing)
		}
		if err != nil {
			return fmt.Errorf("read claim revision: %w", err)
		}
		insert, err := s.admit(decision)
		if err != nil {
			return err
		}
		if !insert {
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO ledger_decisions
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

// judged is a claim revision as Decide finds it.
type judged struct {
	active   bool
	attempt  string
	producer string
	prior    delivery.Decision
}

// admit reports whether decision should be recorded for this revision.
func (s judged) admit(decision delivery.Decision) (bool, error) {
	switch {
	case !s.active:
		return false, fmt.Errorf("claim revision is no longer current and active: %w", delivery.ErrStale)
	case s.prior == decision:
		return false, nil
	case s.prior != delivery.Decision{}:
		return false, fmt.Errorf("already decided %s by %s: %w", s.prior.Verdict, s.prior.Reviewer, delivery.ErrStale)
	case s.attempt == "":
		return false, fmt.Errorf("claim has no observation: %w", delivery.ErrMissing)
	case s.attempt != decision.Attempt:
		return false, fmt.Errorf("decision cites attempt %s, observed %s: %w",
			decision.Attempt, s.attempt, delivery.ErrInvalid)
	case s.producer == decision.Reviewer:
		return false, fmt.Errorf("reviewer %s produced the observation: %w", decision.Reviewer, delivery.ErrInvalid)
	}
	return true, nil
}

// head returns the current revision of a claim, zero when it was never bound.
func head(ctx context.Context, tx *sql.Tx, deliveryID, id string) (int64, error) {
	var current int64
	err := tx.QueryRowContext(ctx, `SELECT coalesce(max(revision), 0) FROM ledger_claims
		WHERE delivery = $1 AND id = $2`, deliveryID, id).Scan(&current)
	if err != nil {
		return 0, fmt.Errorf("read current revision: %w", err)
	}
	return current, nil
}

// moved explains why previous is not the claim's current revision.
func moved(current, previous int64) error {
	if current == 0 {
		return fmt.Errorf("claim was never bound: %w", delivery.ErrMissing)
	}
	return fmt.Errorf("claim is at revision %d, not %d: %w", current, previous, delivery.ErrStale)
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
