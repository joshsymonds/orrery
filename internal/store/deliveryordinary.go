package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ordinary"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The private ordinary delivery gives its Director one combined wake per
// verification. Proof refreshes change the snapshot, never the wake: attention
// keeps no snapshot there, and entering verifying again keeps the words the
// Director was already given. A delivery that collects fulfillment proof is
// held, with no words, until the collector reports the combination ready or a
// gap. Gaps, needs_work, owner answers and revocations still wake.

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
	if err := queries.EnterDeliveryAttention(withEpicEvent(ctx), sqlcgen.EnterDeliveryAttentionParams{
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

// FulfillmentReady gives the working Director its combined wake once the collector has registered the receivers of
// delivery's combination. It is the release of the hold enterOrdinaryVerifying records, and replaces a gap the same
// combination reported earlier. A decision or a newer combination since the pass is left as it is. Outside the private
// ordinary delivery the wake was given on entry, so this does nothing.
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
		return setDeliveryAttention(ctx, sqlcgen.New(db), sqlcgen.SetDeliveryAttentionParams{
			Contract: delivery.GetContract(),
			State:    PhaseVerifying,
			Words: compositionBrief(delivery.GetContract(), delivery.GetVersion(), delivery.GetPlan().GetRevision()) +
				" Before judging, read proof_get context=assessment by contract. Answer each from its cited snapshot " +
				"with plan_decide action=assess. Read again until collection settles. Surface any gaps.",
			At: at.Unix(),
		})
	})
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
