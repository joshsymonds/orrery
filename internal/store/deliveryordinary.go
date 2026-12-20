package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// A delivery gives its Director one combined wake per
// verification. Proof refreshes change the snapshot, never the wake: attention
// does not follow the delivery's snapshot, and entering verifying again keeps
// the words the Director was already given. A delivery that collects
// fulfillment proof is held, with no words, until the controller addresses the
// Director its first assessment, or the collector reports the combination
// ready or a gap. Gaps, needs_work, owner answers and revocations still wake.
// A fulfillment wake the Director ended its turn on without judging is raised
// once more for each progress of the combination (FulfillmentTurnEnded). The
// only snapshot attention keeps here is the progress of that last raise.

// enterVerifying enters verifying once. When the delivery collects fulfillment proof the entry is held for
// FulfillmentReady or FulfillmentGap; otherwise it carries the combined wake at once.
func enterVerifying(
	ctx context.Context,
	queries *sqlcgen.Queries,
	contract string,
	version, plan, at int64,
	observation string,
) error {
	collects, err := queries.DeliveryCollects(ctx, contract)
	if err != nil {
		return fmt.Errorf("read fulfillment collection of %s: %w", contract, err)
	}
	words := ""
	if collects == 0 {
		words = compositionBrief(contract, version, plan, observation)
	}
	if err = queries.EnterDeliveryAttention(withEpicEvent(ctx), sqlcgen.EnterDeliveryAttentionParams{
		Contract: contract, State: PhaseVerifying, Words: words, At: at,
	}); err != nil {
		return fmt.Errorf("record attention for %s: %w", contract, err)
	}
	return nil
}

// FulfillmentReady releases the hold or replaces a gap and returns the event for a settled read to finish.
// If the Director answered and left before settlement, an already consumed event cannot carry the result.
// An undelivered event or one a waiting read can finish needs no new generation.
func (s *Store) FulfillmentReady(
	ctx context.Context, delivery *v1.DeliveryRecord, unreadBy string, at time.Time,
) (string, error) {
	contract := delivery.GetContract()
	var event string
	err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		current, err := readDelivery(ctx, db, &v1.DeliveryGetRequest{Contract: contract})
		if err != nil || !sameCombination(current, delivery) {
			return err
		}
		queries := sqlcgen.New(db)
		event, err = ensureAssessmentEvent(ctx, db, current, at)
		if err != nil {
			return err
		}
		if unreadBy == "" {
			return nil
		}
		marked, err := callerEventMarkedIn(ctx, queries, event, unreadBy)
		if err != nil || !marked {
			return err
		}
		event, err = raiseAssessmentWake(ctx, db, current, at)
		return err
	})
	if err != nil {
		return "", err
	}
	return event, nil
}

func ensureAssessmentEvent(
	ctx context.Context, db sqlcgen.DBTX, delivery *v1.DeliveryRecord, at time.Time,
) (string, error) {
	contract := delivery.GetContract()
	if err := sqlcgen.New(db).ReadyDeliveryAttention(withEpicEvent(ctx), sqlcgen.ReadyDeliveryAttentionParams{
		Contract: contract, Words: assessmentBrief(delivery), At: at.Unix(),
	}); err != nil {
		return "", fmt.Errorf("record attention for %s: %w", contract, err)
	}
	return assessmentEvent(ctx, db, contract)
}

// FulfillmentTurnEnded raises again, once for each progress of the combination, a fulfillment wake session was
// given and ended its turn without judging. The controller calls it from the store's OnTurnEnded hook, off the
// write that ended the turn.
//
// A wake counts when session is the working Director, the delivery still verifies the combination the wake's
// words name, and the event of the attention's current generation is marked delivered to session. That covers a
// question a read returned whose page never reached the Director, and a Director that answered its last question
// and ended its turn before collection settled, or before a restarted pass settled it again with the same words.
// The new generation keeps the words and records the delivery's snapshot, so a later turn end raises it again only
// once evidence moves the snapshot, and an undelivered wake is never raised twice. A gap, a composition wake, a
// decision or a newer combination is left as it is.
func (s *Store) FulfillmentTurnEnded(ctx context.Context, session string, at time.Time) error {
	wakes, err := sqlcgen.New(s.read).ListConsumedDeliveryWakes(ctx, session)
	if err != nil {
		return fmt.Errorf("read the delivery wakes given to %s: %w", session, err)
	}
	var errs []error
	for _, wake := range wakes {
		if rearmErr := s.rearmFulfillmentWake(ctx, session, wake, at); rearmErr != nil {
			errs = append(errs, fmt.Errorf("raise the fulfillment wake of %s again: %w", wake.Contract, rearmErr))
		}
	}
	return errors.Join(errs...)
}

// rearmFulfillmentWake raises wake again for session when FulfillmentTurnEnded's conditions still hold in the write.
func (s *Store) rearmFulfillmentWake(
	ctx context.Context, session string, wake sqlcgen.ListConsumedDeliveryWakesRow, at time.Time,
) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		working, err := readDesignConversation(ctx, queries, wake.Design)
		if err != nil || working != session {
			return err
		}
		current, err := readDelivery(ctx, db, &v1.DeliveryGetRequest{Contract: wake.Contract})
		if err != nil {
			return err
		}
		words := assessmentBrief(current)
		if current.GetState() != PhaseVerifying || wake.Words != words {
			return nil
		}
		if wake.Snapshot == current.GetSnapshot() {
			return reportUnanswered(ctx, db, current, session, wake, at)
		}
		err = queries.RearmDeliveryAttention(withEpicEvent(ctx), sqlcgen.RearmDeliveryAttentionParams{
			Snapshot:   current.GetSnapshot(),
			At:         at.Unix(),
			Contract:   wake.Contract,
			Generation: wake.Generation,
			Words:      words,
		})
		if err != nil {
			return fmt.Errorf("rearm delivery attention: %w", err)
		}
		// Keep a served request tied to the same wake across evidence progress.
		_, err = db.ExecContext(
			ctx,
			`UPDATE pending_work SET event=$1
 WHERE kind='fulfillment' AND session=$2 AND event=$3 AND ended=0
 AND EXISTS (SELECT 1 FROM delivery_attention WHERE contract=$4 AND generation=$5 AND snapshot=$6 AND words=$7)`,
			deliveryAttentionEvent(
				wake.Contract,
				wake.Generation+1,
			),
			session,
			deliveryAttentionEvent(wake.Contract, wake.Generation),
			wake.Contract,
			wake.Generation+1,
			current.GetSnapshot(),
			words,
		)
		if err != nil {
			return fmt.Errorf("carry pending assessments forward: %w", err)
		}
		return nil
	})
}

// FulfillmentAssessments gives the working Director a wake to read the fulfillment assessments addressed to it for
// delivery's combination, for a question no read of its own is present to return. Unlike FulfillmentReady it always
// starts a new event, even with the words the Director already holds: the Director may have read and ended the turn an
// earlier wake started, and a question it has not read needs a wake it has not had. The controller marks the event
// finished when a read returns the question, so a wake raised while the Director is in its turn is never sent. It returns
// the event, or "" when a decision or a newer combination has followed delivery, which leaves attention as it is.
func (s *Store) FulfillmentAssessments(ctx context.Context, delivery *v1.DeliveryRecord, at time.Time) (string, error) {
	contract := delivery.GetContract()
	var event string
	err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		current, err := readDelivery(ctx, db, &v1.DeliveryGetRequest{Contract: contract})
		if err != nil {
			return err
		}
		if !sameCombination(current, delivery) {
			return nil
		}
		event, err = raiseAssessmentWake(ctx, db, current, at)
		return err
	})
	if err != nil {
		return "", err
	}
	return event, nil
}

func raiseAssessmentWake(
	ctx context.Context, db sqlcgen.DBTX, delivery *v1.DeliveryRecord, at time.Time,
) (string, error) {
	contract := delivery.GetContract()
	result, err := db.ExecContext(withEpicEvent(ctx), `UPDATE delivery_attention
 SET generation=generation+1, snapshot='', words=$2, at=$3 WHERE contract=$1 AND state=$4`,
		contract, assessmentBrief(delivery), at.Unix(), PhaseVerifying)
	if err != nil {
		return "", fmt.Errorf("wake the Director of %s for its assessments: %w", contract, err)
	}
	if changed, rowsErr := result.RowsAffected(); rowsErr != nil || changed != 1 {
		return "", errors.Join(
			fmt.Errorf("delivery %s holds no verifying attention to wake its Director", contract),
			rowsErr,
		)
	}
	return assessmentEvent(ctx, db, contract)
}

func assessmentEvent(ctx context.Context, db sqlcgen.DBTX, contract string) (string, error) {
	var generation int64
	if err := db.QueryRowContext(ctx, `SELECT generation FROM delivery_attention WHERE contract=$1`, contract).
		Scan(&generation); err != nil {
		return "", fmt.Errorf("read the assessment wake of %s: %w", contract, err)
	}
	return deliveryAttentionEvent(contract, generation), nil
}

// deliveryAttentionEvent is the id of the Director's event for one generation of a delivery's attention, as
// deliveryEvents lists it.
func deliveryAttentionEvent(contract string, generation int64) string {
	return fmt.Sprintf("delivery:%s:%d", contract, generation)
}

// assessmentBrief is the Director's combined wake for a delivery whose fulfillment proof is collected through
// assessments addressed to it.
func assessmentBrief(delivery *v1.DeliveryRecord) string {
	return compositionBrief(
		delivery.GetContract(),
		delivery.GetVersion(),
		delivery.GetPlan().GetRevision(),
		observationBrief(delivery),
	) +
		" Before judging, read proof_get context=assessment by contract. Answer each from its cited snapshot " +
		"with plan_decide action=assess. Read again until collection settles. Surface any gaps."
}

// sameCombination reports whether current is still verifying the combination a collector pass read as delivery: the
// same contract version, Plan revision and snapshot key.
func sameCombination(current, delivery *v1.DeliveryRecord) bool {
	return current.GetState() == PhaseVerifying &&
		current.GetPlan().GetRevision() == delivery.GetPlan().GetRevision() &&
		current.GetVersion() == delivery.GetVersion() &&
		strings.Contains(current.GetSnapshot(), ".") &&
		sameDeliveredRevisions(current.GetSnapshot(), delivery.GetSnapshot())
}
