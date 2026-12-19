// Package ledger stores delivery assessments in PostgreSQL for the replacement
// experiment. Claims keep every revision, an observation is shared by exact
// measurement, and each decision belongs to one claim revision.
package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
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

type operation int

const (
	bind operation = iota
	withdraw
	carry
)

// Bind appends a changed claim. Repeating an active claim cannot hide its verdict.
func (l *Ledger) Bind(ctx context.Context, c delivery.Claim, edit delivery.Edit) error {
	return l.revise(ctx, c, edit, bind)
}

// Carry records the authorized decision that only the target changed. Keep
// all the findings, including disagreements, on their original revision.
// Resolve inputs for the new destination outside the write transaction.
// An unchanged claim copied from storage alone cannot establish equivalence.
func (l *Ledger) Carry(
	ctx context.Context,
	c delivery.Claim,
	edit delivery.Edit,
	discover func(context.Context, string) (delivery.Measurement, error),
) error {
	if discover == nil || !complete(c.Target) {
		return delivery.ErrInvalid
	}
	observed, err := discover(ctx, c.Target)
	if err != nil {
		return fmt.Errorf("resolve target inputs: %w", err)
	}
	if observed != c.Measurement {
		return delivery.ErrStale
	}
	return l.revise(ctx, c, edit, carry)
}

// Withdraw ends the active revision while preserving its measurement and findings.
func (l *Ledger) Withdraw(ctx context.Context, deliveryID, id string, edit delivery.Edit) error {
	return l.revise(
		ctx,
		delivery.Claim{Measurement: delivery.Measurement{Delivery: deliveryID}, ID: id},
		edit,
		withdraw,
	)
}

func (l *Ledger) revise(ctx context.Context, c delivery.Claim, edit delivery.Edit, op operation) error {
	if edit.Previous < 0 || edit.Previous == math.MaxInt64 || !complete(c.Delivery, c.ID, edit.Actor, edit.Reason) {
		return delivery.ErrInvalid
	}
	if op != withdraw &&
		(!c.ValidAssignment() || !complete(c.Candidate, c.Recipe, c.Inputs, c.Sample, c.Agreement, c.Assertion, c.Target)) {
		return delivery.ErrInvalid
	}
	return l.write(ctx, "revise claim "+c.ID, func(tx *sql.Tx) error {
		current, err := read(ctx, tx, c.Delivery, c.ID, 0)
		if err != nil && !errors.Is(err, delivery.ErrMissing) {
			return err
		}
		return appendRevision(ctx, tx, current, c, edit, op)
	})
}

func appendRevision(
	ctx context.Context,
	tx *sql.Tx,
	current delivery.Assessment,
	c delivery.Claim,
	edit delivery.Edit,
	op operation,
) error {
	if op == withdraw {
		if current.Revision == 0 {
			return delivery.ErrMissing
		}
		c = current.Claim
	}
	same := c.Equal(current.Claim) && current.Withdrawn == (op == withdraw)
	if same && replay(current, edit) && (op == carry) == (current.DecisionRevision != current.Revision) {
		return nil
	}
	if same || current.Revision != edit.Previous {
		return delivery.ErrStale
	}
	origin := edit.Previous + 1
	if op == carry {
		previous := current.Claim
		previous.Target = c.Target
		if current.Withdrawn || !previous.Equal(c) || len(current.Decisions) != len(c.Reviewers) {
			return delivery.ErrStale
		}
		origin = current.DecisionRevision
	}
	return insertRevision(ctx, tx, c, edit, origin, op == withdraw)
}

func insertRevision(
	ctx context.Context,
	tx *sql.Tx,
	c delivery.Claim,
	edit delivery.Edit,
	origin int64,
	withdrawn bool,
) error {
	authors := slices.Sorted(slices.Values(c.Authors))
	reviewers := slices.Sorted(slices.Values(c.Reviewers))
	_, err := tx.ExecContext(ctx, `INSERT INTO delivery.candidates (delivery, candidate, authors)
		VALUES ($1, $2, $3::text[]) ON CONFLICT DO NOTHING`, c.Delivery, c.Candidate, authors)
	if err != nil {
		return fmt.Errorf("pin candidate authors: %w", err)
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO delivery.claims
        (delivery,id,revision,candidate,recipe,inputs,sample,agreement,assertion,target,
         reviewers,actor,reason,withdrawn,decision_revision)
        SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$12::text[],$13,$14,$15,$16
        FROM delivery.candidates WHERE delivery=$1 AND candidate=$4 AND authors=$11::text[]`,
		c.Delivery, c.ID, edit.Previous+1, c.Candidate, c.Recipe, c.Inputs, c.Sample,
		c.Agreement, c.Assertion, c.Target, authors, reviewers, edit.Actor, edit.Reason, withdrawn, origin)
	if err != nil {
		return fmt.Errorf("append claim revision: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count claim revisions: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("candidate authors differ from the pinned roster: %w", delivery.ErrInvalid)
	}
	return nil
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
	if !complete(m.Delivery, m.Candidate, m.Recipe, m.Inputs, m.Sample, o.Attempt, o.Producer) ||
		len(o.Artifact) != 2*sha256.Size || strings.Trim(o.Artifact, "0123456789abcdef") != "" {
		return fmt.Errorf("%s: %w", action, delivery.ErrInvalid)
	}
	fields := []any{m.Delivery, m.Candidate, m.Recipe, m.Inputs, m.Sample, o.Attempt, o.Producer, o.Artifact}
	return l.write(ctx, action, func(tx *sql.Tx) error {
		added, err := tx.ExecContext(ctx, `INSERT INTO delivery.observations (delivery, attempt, artifact)
			SELECT delivery, attempt, $8 FROM delivery.attempts
			WHERE delivery=$1 AND candidate=$2 AND recipe=$3 AND inputs=$4 AND sample=$5 AND attempt=$6 AND producer=$7 ON CONFLICT DO NOTHING`, fields...)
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
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM delivery.observations JOIN delivery.attempts USING (delivery,attempt)
			WHERE delivery = $1 AND candidate = $2 AND recipe = $3 AND inputs = $4 AND sample = $5
			AND attempt = $6 AND producer = $7 AND artifact = $8)`, fields...).
			Scan(&same)
		if err != nil {
			return fmt.Errorf("compare recorded observation: %w", err)
		}
		if !same {
			return fmt.Errorf("measurement or attempt already has another observation: %w", delivery.ErrStale)
		}
		return nil
	})
}

// Resolve one revision before reading the observation and its reviewers.
// Target moves point directly to the original decision rows.
const readAssessment = `SELECT c.revision,c.candidate,c.recipe,c.inputs,c.sample,
    c.agreement,c.assertion,c.target,to_jsonb(p.authors),to_jsonb(c.reviewers),c.withdrawn,c.actor,c.reason,c.changed_at,
    c.decision_revision,o.observed_at,coalesce(w.attempt,''),coalesce(w.producer,''),coalesce(o.artifact,''),
    COALESCE((SELECT jsonb_object_agg(d.reviewer,jsonb_build_object(
      'attempt',d.attempt,'reviewer',d.reviewer,'verdict',d.verdict,'reason',d.reason,'decidedAt',d.decided_at))
      FROM delivery.decisions d WHERE (d.delivery,d.id,d.revision)=(c.delivery,c.id,c.decision_revision)),'{}')
FROM (SELECT * FROM delivery.claims WHERE delivery=$1 AND id=$2 AND revision<=$3
    ORDER BY revision DESC LIMIT 1) c
JOIN delivery.candidates p USING (delivery,candidate)
LEFT JOIN delivery.attempts w ON (w.delivery,w.candidate,w.recipe,w.inputs,w.sample)
    =(c.delivery,c.candidate,c.recipe,c.inputs,c.sample)
LEFT JOIN delivery.observations o ON (o.delivery,o.attempt)=(w.delivery,w.attempt)`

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
	var authors, reviewers, decisions []byte
	err := db.QueryRowContext(ctx, readAssessment, deliveryID, id, upTo).Scan(
		&a.Revision, &c.Candidate, &c.Recipe, &c.Inputs, &c.Sample, &c.Agreement, &c.Assertion, &c.Target, &authors, &reviewers, &a.Withdrawn, &a.ChangedBy, &a.Reason, &a.ChangedAt,
		&a.DecisionRevision, &a.ObservedAt, &o.Attempt, &o.Producer, &o.Artifact, &decisions)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && revision != 0 && a.Revision != revision) {
		return delivery.Assessment{}, fmt.Errorf("read claim %s revision %d: %w", id, revision, delivery.ErrMissing)
	}
	if err != nil {
		return delivery.Assessment{}, fmt.Errorf("read claim %s: %w", id, err)
	}
	if o.Attempt != "" {
		a.Started = &delivery.Attempt{ID: o.Attempt, Producer: o.Producer}
	}
	if o.Artifact != "" {
		o.Measurement = c.Measurement
		a.Observation = &o
	}
	if decodeErr := errors.Join(json.Unmarshal(authors, &c.Authors), json.Unmarshal(reviewers, &c.Reviewers),
		json.Unmarshal(decisions, &a.Decisions)); decodeErr != nil {
		return delivery.Assessment{}, fmt.Errorf("decode assessment: %w", decodeErr)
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
		if checkErr := checkClaim(a, revision, decision); checkErr != nil {
			return checkErr
		}
		if f, ok := a.Decisions[decision.Reviewer]; ok {
			if f.Decision == decision {
				return nil
			}
			return delivery.ErrStale
		}
		if a.DecisionRevision != revision {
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
		if field == "" || field != strings.TrimSpace(field) {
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

func checkClaim(a delivery.Assessment, revision int64, d delivery.Decision) error {
	if a.Withdrawn || a.Revision != revision {
		return delivery.ErrStale
	}
	if a.Observation == nil {
		return delivery.ErrMissing
	}
	if d.Attempt != a.Observation.Attempt || !a.Claim.Assigned(d.Reviewer) {
		return delivery.ErrInvalid
	}
	return nil
}
