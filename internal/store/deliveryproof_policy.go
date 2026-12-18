package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Read under the judgment lock. The combination digest fences the evidence
// but says nothing about which members were prepared for fulfillment.
type deliveryDuty struct{ gate, obligation string }
type deliveryCredit struct{ change, claim, run string }

type deliveryAuthority struct {
	gates    map[string][]deliveryDuty
	reviewed map[deliveryCredit][]deliveryDuty
	measured bool
}

func (a *deliveryAuthority) addBinding(row ChangeRow, binding proof.StageBinding) {
	for _, ob := range row.ProofPin.Effective.Obligations {
		if slices.ContainsFunc(
			ob.Scope.Phases,
			func(phase string) bool { return slices.Contains(binding.Scope.Phases, phase) },
		) {
			a.gates[row.ID] = append(a.gates[row.ID], deliveryDuty{binding.Gate, ob.ID})
		}
	}
}

func deliveryPolicies(ctx context.Context, db sqlcgen.DBTX, current *v1.DeliveryRecord) (*deliveryAuthority, error) {
	a := &deliveryAuthority{gates: map[string][]deliveryDuty{}, reviewed: map[deliveryCredit][]deliveryDuty{}}
	q := sqlcgen.New(db)
	for _, member := range current.Plan.Changes {
		row := ChangeRow{ID: member.Id}
		if err := loadProofPin(ctx, q, &row); err != nil {
			return nil, err
		}
		if row.ProofStages == nil {
			continue
		}
		policy, err := row.ProofStages.Policy(row.ProofPin)
		if err != nil {
			return nil, fmt.Errorf("delivery policy: %w", err)
		}
		for _, binding := range policy.Bindings {
			if binding.Stage == fulfillmentStage {
				a.addBinding(row, binding)
			}
		}
	}
	err := a.inspect(ctx, db, current)
	return a, err
}

func (a *deliveryAuthority) inspect(ctx context.Context, db sqlcgen.DBTX, current *v1.DeliveryRecord) error {
	for _, claim := range current.Requirements {
		for _, p := range claim.Evidence {
			if p.Applicable && isMeasurement(p) {
				a.measured = true
			}
			if len(a.gates[p.Change]) == 0 {
				continue
			}
			excluded := p.Phase == regressionDisposition && p.Verdict == string(proof.Inapplicable)
			observed := p.Applicable && isMeasurement(p) && p.Task == "" && p.Verdict == evidence.VerdictHolds
			if !excluded && !observed {
				continue
			}
			if err := a.credit(ctx, db, p, excluded); err != nil {
				return err
			}
		}
	}
	return nil
}

func isMeasurement(p *v1.DeliveryProof) bool {
	return p.Phase == jointObservation || p.Phase == afterObservation || p.Phase == localObservation
}

// The projection already checked the exact review, activation and release vector.
// Recover the obligation for each review. Several obligations can share a run.
func (a *deliveryAuthority) credit(
	ctx context.Context,
	db sqlcgen.DBTX,
	p *v1.DeliveryProof,
	excluded bool,
) (err error) {
	var data []byte
	if err = db.QueryRowContext(ctx, "SELECT record_pb FROM proof_records WHERE id=$1", p.Run).Scan(&data); err != nil {
		return fmt.Errorf("delivery record: %w", err)
	}
	var record proof.Record
	if err = proto.Unmarshal(data, &record); err != nil {
		return fmt.Errorf("delivery record: %w", err)
	}
	if record.Scope.GetDeliverySnapshot() == "" {
		return nil
	}
	rows, err := db.QueryContext(ctx, `SELECT p.gate,p.obligation,r.record_pb FROM proof_stage_progress p
 JOIN proof_activations a USING(activation_key)
 LEFT JOIN proof_records r ON r.id=p.verdict_id
 WHERE a.retired_reason IS NULL AND a.change_id=$1 AND (convert_from(a.identity_json,'UTF8')::json #>> '{requirement}')=$2
 AND p.stage='fulfillment' AND NOT EXISTS(SELECT 1 FROM proof_stage_progress newer
 WHERE newer.stage_key=p.stage_key AND newer.obligation=p.obligation AND newer.revision>p.revision)
 AND (($3 AND p.disposition='inapplicable' AND p.decision_id=$4) OR
 (NOT $5 AND p.disposition='settled' AND EXISTS (
   SELECT 1 FROM proof_runs run
   JOIN proof_stage_progress src ON src.stage_key=(run.reservation::json #>> '{stage}')
   JOIN proof_activations producer ON producer.activation_key=src.activation_key
   WHERE run.attempt_id=$6 AND src.obligation=p.obligation AND src.gate=p.gate
   AND src.stage=p.stage AND producer.retired_reason IS NULL
   AND (src.stage_key=p.stage_key OR
       (convert_from(producer.identity_json,'UTF8')::jsonb - 'requirement') =
       (convert_from(a.identity_json,'UTF8')::jsonb - 'requirement')))))`,
		p.Change, p.Requirement, excluded, p.Run, excluded, record.GetObservation().GetAttemptId())
	if err != nil {
		return fmt.Errorf("delivery progress: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	key := deliveryCredit{p.Change, p.Requirement, p.Run}
	for rows.Next() {
		var duty deliveryDuty
		var raw []byte
		if err = rows.Scan(&duty.gate, &duty.obligation, &raw); err != nil {
			return fmt.Errorf("read delivery duty: %w", err)
		}
		if !excluded {
			var verdict proof.Record
			if err = proto.Unmarshal(raw, &verdict); err != nil {
				return fmt.Errorf("delivery verdict: %w", err)
			}
			pair := verdict.GetResult().GetReview()
			if pair.GetReceiver().GetObligation() != duty.obligation ||
				pair.GetReceiver().GetRequirement() != p.Requirement ||
				!slices.Equal(pair.GetAssertion().GetObservationIds(), []string{p.Run}) ||
				!slices.Equal(pair.GetExecution().GetObservationIds(), []string{p.Run}) {
				continue
			}
		}
		a.reviewed[key] = append(a.reviewed[key], duty)
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("read fulfillment progress: %w", err)
	}
	return nil
}

func retainedSupport(p *v1.DeliveryProof) bool {
	return isMeasurement(p) || p.Phase == evidence.PhaseGreen || p.Phase == ReleasePartAfterRelease
}

func (a *deliveryAuthority) supported(id string, r *v1.DeliveryRequirement, citations []*v1.DeliveryProof) bool {
	due := map[deliveryDuty]bool{}
	for _, duty := range a.gates[id] {
		due[duty] = true
	}
	for _, p := range r.Evidence {
		if p.Change == id && p.Phase == regressionDisposition && p.Verdict == string(proof.Inapplicable) {
			for _, duty := range a.reviewed[deliveryCredit{id, r.Id, p.Run}] {
				delete(due, duty)
			}
		}
	}
	covered := false
	for _, p := range citations {
		if p.Change != id {
			continue
		}
		if len(a.gates[id]) == 0 {
			covered = covered || retainedSupport(p)
			continue
		}
		for _, duty := range a.reviewed[deliveryCredit{id, r.Id, p.Run}] {
			covered = covered || due[duty]
			delete(due, duty)
		}
	}
	return covered && len(due) == 0
}

func (a *deliveryAuthority) contributions(r *v1.DeliveryRequirement, citations []*v1.DeliveryProof, joint bool) error {
	for _, id := range append([]string{r.Owner}, r.Contributors...) {
		if !a.supported(id, r, citations) {
			return fmt.Errorf("cite current supporting evidence from %s or report undetermined", id)
		}
	}
	if slices.ContainsFunc(citations, isMeasurement) && len(r.Contributors) > 0 && !joint {
		return errors.New("cite an interaction at the delivered combination or report undetermined")
	}
	return nil
}
