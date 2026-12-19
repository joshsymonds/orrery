package store

import (
	"context"
	"fmt"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// FulfillmentServed records the outstanding requests with the receipt of the page that carried them.
// A question posted during a read may have had no wake, or the Director may still hold an old gap.
// Give that read a receipt too, so its turn end can recover a lost answer.
func (s *Store) FulfillmentServed(
	ctx context.Context, delivery *v1.DeliveryRecord, director string, requests []string, at time.Time,
) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		contract := delivery.GetContract()
		current, err := readDelivery(ctx, db, &v1.DeliveryGetRequest{Contract: contract})
		if err != nil || !sameCombination(current, delivery) {
			return err
		}
		queries := sqlcgen.New(db)
		working, err := readDesignConversation(ctx, queries, current.GetDesign())
		if err != nil || working != director {
			return err
		}
		event, err := ensureAssessmentEvent(ctx, db, current, at)
		if err != nil {
			return err
		}
		if err = queries.InsertCallerEvent(ctx, sqlcgen.InsertCallerEventParams{
			Event: event, Session: director, At: at.Unix(),
		}); err != nil {
			return fmt.Errorf("mark assessment page of %s: %w", contract, err)
		}
		_, err = db.ExecContext(ctx, `INSERT INTO pending_work (session,kind,work,event,started)
 SELECT $1, 'fulfillment', request, $2, $3 FROM unnest($4::text[]) AS request
 ON CONFLICT (kind,work) DO UPDATE SET session=excluded.session, event=excluded.event`,
			director, event, at.Unix(), requests)
		if err != nil {
			return fmt.Errorf("record pending assessments of %s: %w", contract, err)
		}
		return nil
	})
}

// CloseFulfillmentAssessment removes the pending question on answer or withdrawal. Its receipt
// belongs to the page and remains consumed. Only collection can publish the next event.
func (s *Store) CloseFulfillmentAssessment(ctx context.Context, director, request string) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		_, err := db.ExecContext(ctx, `DELETE FROM pending_work WHERE kind='fulfillment' AND work=$1 AND session=$2`,
			request, director)
		if err != nil {
			return fmt.Errorf("remove pending assessment %s: %w", request, err)
		}
		return nil
	})
}

// reportUnanswered leaves the Director's request open. Only a served question on the still-current
// generation warrants an owner notice. The tell itself is the durable receipt, even after delivery.
func reportUnanswered(
	ctx context.Context, db sqlcgen.DBTX, current *v1.DeliveryRecord, session string,
	wake sqlcgen.ListConsumedDeliveryWakesRow, at time.Time,
) error {
	var requests string
	err := db.QueryRowContext(ctx, `SELECT COALESCE(string_agg(w.work, ', ' ORDER BY w.work), '')
 FROM pending_work w JOIN delivery_attention d ON w.event='delivery:' || d.contract || ':' || d.generation
 WHERE d.contract=$1 AND d.generation=$2 AND d.state='verifying' AND d.words=$3 AND d.snapshot=$4
 AND w.session=$5 AND w.kind='fulfillment' AND w.ended=0`,
		wake.Contract, wake.Generation, wake.Words, wake.Snapshot, session).Scan(&requests)
	if err != nil {
		return fmt.Errorf("read pending assessments of %s: %w", wake.Contract, err)
	}
	if requests == "" {
		return nil
	}
	change := current.GetPlan().GetChanges()[0].GetId()
	words := fmt.Sprintf("Contract %s is still verifying. The Director read assessment %s and left it unanswered. "+
		"The evidence is unchanged and the combined judgment is pending.", wake.Contract, requests)
	var reported bool
	if err = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM epic_tells WHERE epic=$1 AND text=$2)`,
		change, words).Scan(&reported); err != nil {
		return fmt.Errorf("read assessment notice of %s: %w", wake.Contract, err)
	}
	if reported {
		return nil
	}
	return insertDeliveredTell(ctx, sqlcgen.New(db), change, words, at)
}
