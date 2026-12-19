package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ordinary"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The private ordinary delivery gives its Director one combined wake per
// verification. Proof refreshes change the snapshot, never the wake: attention
// does not follow the delivery's snapshot, and entering verifying again keeps
// the words the Director was already given. A delivery that collects
// fulfillment proof is held, with no words, until the controller addresses the
// Director its first assessment, or the collector reports the combination
// ready or a gap. Gaps, needs_work, owner answers and revocations still wake.
// A fulfillment wake the Director ended its turn on without judging is raised
// once more for each progress of the combination (FulfillmentTurnEnded). The
// only snapshot attention keeps here is the progress of that last raise.

// setOrdinaryAttention records next for the private ordinary delivery.
func setOrdinaryAttention(
	ctx context.Context,
	queries *sqlcgen.Queries,
	record *v1.DeliveryRecord,
	next sqlcgen.SetDeliveryAttentionParams,
) error {
	if next.State == PhaseVerifying {
		return enterOrdinaryVerifying(
			ctx, queries, next.Contract, record.GetVersion(), record.GetPlan().GetRevision(), next.At,
		)
	}
	next.Snapshot = ""
	return setDeliveryAttention(ctx, queries, next)
}

// enterOrdinaryVerifying enters verifying once. When the delivery collects fulfillment proof the entry is held for
// FulfillmentReady or FulfillmentGap; otherwise it carries the combined wake at once.
func enterOrdinaryVerifying(
	ctx context.Context,
	queries *sqlcgen.Queries,
	contract string,
	version, plan, at int64,
) error {
	collects, err := queries.DeliveryCollects(ctx, contract)
	if err != nil {
		return fmt.Errorf("read fulfillment collection of %s: %w", contract, err)
	}
	words := ""
	if collects == 0 {
		words = compositionBrief(contract, version, plan)
	}
	if err = queries.EnterDeliveryAttention(withEpicEvent(ctx), sqlcgen.EnterDeliveryAttentionParams{
		Contract: contract, State: PhaseVerifying, Words: words, At: at,
	}); err != nil {
		return fmt.Errorf("record attention for %s: %w", contract, err)
	}
	return nil
}

// attentionSnapshot is the snapshot attention records for a delivery at snapshot.
func attentionSnapshot(snapshot string) string {
	if ordinary.Enabled() {
		return ""
	}
	return snapshot
}

// FulfillmentReady gives the working Director its combined wake once a collection of delivery's combination has
// settled with nothing outstanding and without addressing it an assessment. It is the release of the hold
// enterOrdinaryVerifying records, and replaces a gap the same combination reported earlier. The same words again wake no
// one, even after FulfillmentTurnEnded raised them again. A decision or a newer combination since the pass is left as it
// is. Outside the private ordinary delivery the wake was given on entry, so this does nothing.
func (s *Store) FulfillmentReady(ctx context.Context, delivery *v1.DeliveryRecord, at time.Time) error {
	if !ordinary.Enabled() {
		return nil
	}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		current, err := readDelivery(ctx, db, &v1.DeliveryGetRequest{Contract: delivery.GetContract()})
		if err != nil {
			return err
		}
		if !sameCombination(current, delivery) {
			return nil
		}
		if err = sqlcgen.New(db).ReadyDeliveryAttention(withEpicEvent(ctx), sqlcgen.ReadyDeliveryAttentionParams{
			Contract: delivery.GetContract(),
			Words:    assessmentBrief(delivery),
			At:       at.Unix(),
		}); err != nil {
			return fmt.Errorf("record attention for %s: %w", delivery.GetContract(), err)
		}
		return nil
	})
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
// decision or a newer combination is left as it is. Outside the private ordinary delivery it does nothing.
func (s *Store) FulfillmentTurnEnded(ctx context.Context, session string, at time.Time) error {
	if !ordinary.Enabled() {
		return nil
	}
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
		if current.GetState() != PhaseVerifying || wake.Words != words || wake.Snapshot == current.GetSnapshot() {
			return nil
		}
		return queries.RearmDeliveryAttention(withEpicEvent(ctx), sqlcgen.RearmDeliveryAttentionParams{
			Snapshot:   current.GetSnapshot(),
			At:         at.Unix(),
			Contract:   wake.Contract,
			Generation: wake.Generation,
			Words:      words,
		})
	})
}

// FulfillmentAssessments gives the working Director a wake to read the fulfillment assessments addressed to it for
// delivery's combination, for a question no read of its own is present to return. Unlike FulfillmentReady it always
// starts a new event, even with the words the Director already holds: the Director may have read and ended the turn an
// earlier wake started, and a question it has not read needs a wake it has not had. The controller marks the event
// finished when a read returns the question, so a wake raised while the Director is in its turn is never sent. It returns
// the event, or "" when a decision or a newer combination has followed delivery, which leaves attention as it is. Only
// the private ordinary controller's desk calls it.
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
		result, err := db.ExecContext(withEpicEvent(ctx), `UPDATE delivery_attention
 SET generation=generation+1, snapshot='', words=$2, at=$3 WHERE contract=$1 AND state=$4`,
			contract, assessmentBrief(delivery), at.Unix(), PhaseVerifying)
		if err != nil {
			return fmt.Errorf("wake the Director of %s for its assessments: %w", contract, err)
		}
		if changed, rowsErr := result.RowsAffected(); rowsErr != nil || changed != 1 {
			return errors.Join(fmt.Errorf("delivery %s holds no verifying attention to wake its Director", contract),
				rowsErr)
		}
		var generation int64
		if err = db.QueryRowContext(ctx, `SELECT generation FROM delivery_attention WHERE contract=$1`, contract).
			Scan(&generation); err != nil {
			return fmt.Errorf("read the assessment wake of %s: %w", contract, err)
		}
		event = deliveryAttentionEvent(contract, generation)
		return nil
	})
	if err != nil {
		return "", err
	}
	return event, nil
}

// deliveryAttentionEvent is the id of the Director's event for one generation of a delivery's attention, as
// deliveryEvents lists it.
func deliveryAttentionEvent(contract string, generation int64) string {
	return fmt.Sprintf("delivery:%s:%d", contract, generation)
}

// assessmentBrief is the Director's combined wake for a delivery whose fulfillment proof is collected through
// assessments addressed to it.
func assessmentBrief(delivery *v1.DeliveryRecord) string {
	return compositionBrief(delivery.GetContract(), delivery.GetVersion(), delivery.GetPlan().GetRevision()) +
		" Before judging, read proof_get context=assessment by contract. Answer each from its cited snapshot " +
		"with plan_decide action=assess. Read again until collection settles. Surface any gaps."
}

// sameCombination reports whether current is still verifying the combination a collector pass read as delivery: the
// same contract version, Plan revision and snapshot key.
func sameCombination(current, delivery *v1.DeliveryRecord) bool {
	key, _, _ := strings.Cut(delivery.GetSnapshot(), ".")
	return current.GetState() == PhaseVerifying &&
		current.GetPlan().GetRevision() == delivery.GetPlan().GetRevision() &&
		current.GetVersion() == delivery.GetVersion() &&
		strings.HasPrefix(current.GetSnapshot(), key+".")
}

// titleDue returns the OnFirstPrompt hook when a mark of hook makes a session's title due, and nil otherwise. A title is
// due at the first prompt. Under the private ordinary delivery it is written from what the conversation's turn
// supplied, such as the design it made, so it is due at each turn end instead, and the title is written once.
func (s *Store) titleDue(hook housekeepHook) *func(string) {
	if ordinary.Enabled() != (hook == hookTurnEnded) {
		return nil
	}
	return s.firstPrompt.Load()
}

// insertFulfilledTell tells the owner the delivery was fulfilled. The private ordinary delivery's Director made that
// judgment, so its tell is inserted already delivered and the Director is not prompted with its own result.
func insertFulfilledTell(ctx context.Context, queries *sqlcgen.Queries, epic, text string, at time.Time) error {
	if ordinary.Enabled() {
		return insertDeliveredTell(ctx, queries, epic, text, at)
	}
	return insertTell(ctx, queries, epic, text, at)
}
