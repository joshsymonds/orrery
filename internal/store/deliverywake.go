package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The last shipment supplies a durable wake, never a verdict. The Director is
// resolved when events are read, not when a Change is prepared or shipped.
func deliveryEnded(ctx context.Context, queries *sqlcgen.Queries, change string, at time.Time) error {
	peers, err := queries.ListDeliveryPeers(ctx, change)
	if err != nil {
		return fmt.Errorf("read delivery peers of %s: %w", change, err)
	}
	if len(peers) == 0 {
		return nil
	}
	plan := peers[0]
	next := sqlcgen.SetDeliveryAttentionParams{Contract: plan.Contract, State: PhaseVerifying,
		At: at.Unix()}
	for _, peer := range peers {
		if !FinalPhase(peer.Phase) {
			return nil
		}
		if !ShippedPhase(peer.Phase) {
			next.State, next.Words = deliveryNeedsWork, closedBrief(plan.Contract)
		}
	}
	if next.State == PhaseVerifying {
		ctx = withHousekeepMark(ctx, hookFulfillmentReady, change)
		return enterVerifying(ctx, queries, plan.Contract, plan.Version, plan.Revision, next.At, "")
	}
	return setDeliveryAttention(ctx, queries, next)
}

func closedBrief(contract string) string {
	return fmt.Sprintf(
		"Contract %s remains open: a Change closed without shipping. Read plan_get and the closure decision before planning corrective work. Respect any owner decision to stop.",
		contract,
	)
}

func setDeliveryAttention(
	ctx context.Context,
	queries *sqlcgen.Queries,
	next sqlcgen.SetDeliveryAttentionParams,
) error {
	if err := queries.SetDeliveryAttention(withEpicEvent(ctx), next); err != nil {
		return fmt.Errorf("record attention for %s: %w", next.Contract, err)
	}
	return nil
}

// Only reevaluate completed deliveries, and only when this verdict participates
// in the snapshot. Red runs, obsolete revisions and unrelated captures stay quiet.
func deliveryProofEnded(ctx context.Context, db sqlcgen.DBTX, run string, at time.Time) error {
	var contract string
	err := db.QueryRowContext(ctx, `SELECT a.contract FROM delivery_proofs p JOIN delivery_attention a ON a.contract=p.contract
 WHERE p.run=$1 AND a.state IN ($2,$3,$4) LIMIT 1`, run, PhaseVerifying, deliveryNeedsWork, deliveryFulfilled).
		Scan(&contract)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read delivery of proof %s: %w", run, err)
	}
	record, err := readDelivery(ctx, db, &v1.DeliveryGetRequest{Contract: contract})
	if err != nil {
		return err
	}
	if record.GetState() != PhaseVerifying {
		return nil
	}
	for _, requirement := range record.GetRequirements() {
		for _, proof := range requirement.GetEvidence() {
			if proof.GetRun() == run && proof.GetApplicable() {
				return updateDeliveryAttention(collectionWake(ctx, record), sqlcgen.New(db), record, at)
			}
		}
	}
	return nil
}

func compositionBrief(contract string, version, plan int64, observation string) string {
	return fmt.Sprintf("Contract %s v%d, Plan %d: verify the combined delivered result.%s "+
		"Read plan_get by contract, then each exact requirement, evidence and ownerBody. "+
		"Owner (2026-12-11) “Keeping prompts and context sizes small, with querying tools if the model wants to dig in further.” "+
		"Use proof_get context delivery by contract, then recordId. Check actual release revisions, "+
		"each contributor, joint sources and uncovered regression risks. "+
		"If a claim requires a running build, read change_get part releases. Verify the revision and behavior "+
		"at each required destination. A queued update leaves both unverified. "+
		"Report material effects of intervening commits outside the Plan separately, citing their revisions "+
		"and any gaps in attribution. Resolve failed interactions "+
		"or report fails or undetermined. Refresh the snapshot. "+
		"Use plan_decide judge with that snapshot, a reason and verdict per requirement citing applicable runs. "+
		"A shipment alone proves no claim.", contract, version, plan, observation)
}

func collectionWake(ctx context.Context, record *v1.DeliveryRecord) context.Context {
	if changes := record.GetPlan().GetChanges(); record.GetState() == PhaseVerifying && len(changes) != 0 {
		return withHousekeepMark(ctx, hookFulfillmentReady, changes[0].GetId())
	}
	return ctx
}

func updateDeliveryAttention(
	ctx context.Context,
	queries *sqlcgen.Queries,
	record *v1.DeliveryRecord,
	at time.Time,
) error {
	contract := record.GetContract()
	next := sqlcgen.SetDeliveryAttentionParams{
		Contract: contract,
		State:    record.GetState(),
		At:       at.Unix(),
	}
	decisions := record.GetDecisions()
	last := decisions[len(decisions)-1]
	switch next.State {
	case deliveryNeedsWork:
		if record.GetSnapshot() == "" {
			next.Words = closedBrief(contract)
			break
		}
		next.Words = fmt.Sprintf(
			"Contract %s remains open. Read plan_get for the verdicts. Repair evidence or plan a corrective Change "+
				"with plan_decide. Keep shipped history. If a fix replaces a group’s contribution, a successor based "+
				"on its released commit can take over and prove all its claims. Omit replaced members from the new Plan. "+
				"Owner 2026-12-12: involve me only if the agreement is meaningfully changed or threatened, "+
				"or implementation goes wildly out of scope.",
			contract,
		)
	case PhaseVerifying:
		return enterVerifying(ctx, queries, contract, record.GetVersion(), record.GetPlan().GetRevision(),
			next.At, observationBrief(record))
	case deliveryRunning:
		if last.GetActor() == MakerOwner && (last.GetAction() == deliveryReject || last.GetAction() == deliveryAccept) {
			next.Words = fmt.Sprintf(
				"Contract %s proposal %sed: %s. Read plan_get and proceed under the effective agreement.",
				contract,
				last.GetAction(),
				last.GetReason(),
			)
		}
	}
	return setDeliveryAttention(ctx, queries, next)
}

// Keep autonomous changes in the Design transcript. Only a real decision
// request or the combined result needs an owner notice.
func notifyDeliveryDecision(ctx context.Context, db sqlcgen.DBTX, record *v1.DeliveryRecord, at time.Time) error {
	decisions, changes := record.GetDecisions(), record.GetPlan().GetChanges()
	if len(decisions) == 0 || len(changes) == 0 || record.GetState() == ContractProposed {
		return nil
	}
	queries := sqlcgen.New(db)
	if err := updateDeliveryAttention(collectionWake(ctx, record), queries, record, at); err != nil {
		return err
	}
	last := decisions[len(decisions)-1]
	id := changes[0].GetId()
	contract := record.GetContract()
	switch {
	case last.GetAction() == deliveryAsk:
		if last.GetSnapshot() != "" {
			words := fmt.Sprintf(
				"Contract %s v%d awaits your observation. %s",
				contract,
				record.GetVersion(),
				last.GetReason(),
			)
			// The Director just asked. Only the owner needs this prompt.
			return insertDeliveredTell(ctx, queries, id, words, at)
		}
		return insertTell(
			ctx,
			queries,
			id,
			fmt.Sprintf(
				"Contract %s needs your decision: %s. Compare the proposal with your v%d agreement before answering.",
				contract,
				last.GetReason(),
				record.GetOwnerVersion(),
			),
			at,
		)
	case record.GetState() == deliveryFulfilled && last.GetAction() == deliveryJudge:
		// The Director supplied this judgment. Only the owner still needs the notice.
		words, err := fulfillmentNotice(record)
		if err != nil {
			return err
		}
		return insertDeliveredTell(ctx, queries, id, words, at)
	case last.GetActor() != MakerOwner && len(decisions) > 1 && last.GetVersion() != decisions[len(decisions)-2].GetVersion():
		return appendDesignLogLine(
			ctx,
			queries,
			DesignLogLine{
				Design:  record.GetDesign(),
				At:      at.Unix(),
				Maker:   LogMakerConversation,
				Session: last.GetSession(),
				What: fmt.Sprintf(
					"%s revised %s to v%d (owner agreement v%d)",
					last.GetActor(),
					contract,
					last.GetVersion(),
					record.GetOwnerVersion(),
				),
				IDs:   last.GetChangedRows(),
				Words: last.GetReason(),
			},
		)
	default:
		return nil
	}
}

// Fulfillment covers the agreed Requirements. Keep any open areas explicit
// in the owner's receipt even when the Director gives a terse judgment.
func fulfillmentNotice(record *v1.DeliveryRecord) (string, error) {
	body, err := decodeEpicContract(record.GetBody())
	if err != nil {
		return "", err
	}
	words := fmt.Sprintf("Contract %s v%d fulfilled (owner agreement v%d): %s",
		record.GetContract(), record.GetVersion(), record.GetOwnerVersion(), record.GetJudgment())
	var open []string
	for _, b := range body.GetBlueprints() {
		for _, scenario := range b.GetScenarios() {
			if scenario.GetOpen() != "" {
				open = append(open, fmt.Sprintf("%q / %q (%s)", b.GetId(), scenario.GetId(), scenario.GetOpen()))
			}
		}
	}
	if len(open) != 0 {
		words += "\nStill open: " + strings.Join(open, ", ")
	}
	return words, nil
}

// The outbox holds current work only. A mark belongs to the recipient of that
// generation, so a continued Design gets its outstanding judgment or hold
// even if the old session saw the signal immediately before it stopped.
func deliveryEvents(ctx context.Context, queries *sqlcgen.Queries) ([]DesignEvent, error) {
	rows, err := queries.ListDeliveryAttention(ctx)
	if err != nil {
		return nil, fmt.Errorf("list delivery attention: %w", err)
	}
	var events []DesignEvent
	for _, row := range rows {
		// Leave a question that arrives between assessment reads owed
		// until the Director serves it or finishes the working turn.
		if row.State == PhaseVerifying && row.Kind == KindEngine &&
			row.SessionState == string(protocol.StateWorking) && !row.SessionHeld {
			continue
		}
		ids := []string{row.Contract}
		if row.Held != "" {
			ids = append(ids, row.Held)
		}
		events = append(events, DesignEvent{
			ID: row.Event,
			Recipient: CallerSession{
				ID:     row.ID,
				Kind:   row.Kind,
				Server: row.Server,
				Pane:   row.Pane,
				State:  row.SessionState,
			},
			Line: DesignLogLine{
				Design: row.Design, Maker: LogMakerOrreryd, What: deliveryKey, IDs: ids, Words: row.Words, At: row.At,
			},
		})
	}
	return buildEvents(ctx, queries, events)
}

// PendingFulfillments is a boot and wake index. A marked Director event does
// not remove a shipment from the collector's recovery pass.
func (s *Store) PendingFulfillments(ctx context.Context, changes ...string) (ids []string, err error) {
	rows, err := s.read.QueryContext(ctx, `SELECT a.contract FROM delivery_attention a WHERE a.state IN ($1,$2)
 AND EXISTS (SELECT 1 FROM delivery_changes d JOIN proof_pins p ON p.change_id=d.change_id
 WHERE d.contract=a.contract AND (convert_from(p.pin_json,'UTF8')::json #>> '{stages}') IS NOT NULL)
 AND (COALESCE(cardinality($3::text[]),0)=0 OR EXISTS (
 SELECT 1 FROM delivery_changes m WHERE m.contract=a.contract AND m.change_id=ANY($3::text[])))
 ORDER BY a.contract`, PhaseVerifying, deliveryNeedsWork, changes)
	if err != nil {
		return nil, fmt.Errorf("read pending fulfillment: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("pending contract: %w", err)
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list pending contracts: %w", err)
	}
	return ids, nil
}

// FulfillmentGap leaves recovery with the working Director. Do not overwrite
// a decision or a newer combination while a recipe is finishing.
func (s *Store) FulfillmentGap(ctx context.Context, delivery *v1.DeliveryRecord, reason string, at time.Time) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		current, err := readDelivery(ctx, db, &v1.DeliveryGetRequest{Contract: delivery.Contract})
		if err != nil {
			return err
		}
		if !sameCombination(current, delivery) {
			return nil
		}
		return setDeliveryAttention(ctx, sqlcgen.New(db), sqlcgen.SetDeliveryAttentionParams{
			Contract: delivery.Contract,
			State:    PhaseVerifying,
			At:       at.Unix(),
			Words: compositionBrief(
				delivery.Contract,
				delivery.Version,
				delivery.Plan.Revision, observationBrief(current),
			) + " Collection gap: " + reason +
				". Inspect the run and its inputs. Repair evidence or plan corrective work before claiming fulfillment.",
		})
	})
}
