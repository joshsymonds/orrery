package enginehost

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/proof"
)

type linkedBaselines interface {
	LinkedBaseline(context.Context, proof.RunAuthority) (proof.LinkedCapture, bool, error)
}

// ReviewLinkedBaseline judges a capture that another Requirement of the same
// Task already took for this baseline. This Requirement keeps its own inputs,
// applicability decision, review and progress. It returns false when nothing
// can be shared or the verifier refuses the capture, and RunBinding then takes
// this Requirement's own.
func (d ProofStageDriver) ReviewLinkedBaseline(
	ctx context.Context,
	auth proof.RunAuthority,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
	pin proof.Pin,
	claim string,
	rows []proof.StageProgress,
) (bool, error) {
	key := auth.Access.Stage
	ob, phase, due := baselineObligation(pin, binding)
	if !due || !linkedReader(auth, spec, rows) || !matchesBinding(key, spec, binding, pin) {
		return false, nil
	}
	capture, found, err := d.linkedCapture(ctx, auth)
	if err != nil || !found {
		return false, err
	}
	declaration, err := stageDeclaration(pin)
	if err != nil {
		return false, err
	}
	driver := runDriver{host: d.Runs, auth: auth}
	member, err := d.prepareMember(
		ctx, d.NewInventory(), &driver, spec, spec.Scope(), pin, ob, phase, claim, declaration,
	)
	if err != nil {
		return false, err
	}
	if len(member.Set.Inputs.Unknowns) > 0 || !proto.Equal(member.Set.Inputs.Actual, capture.Manifest) {
		return false, nil
	}
	progress, settled, err := driver.reviewLinked(ctx, member, capture.RecordedObservation)
	if err != nil || !settled {
		return false, err
	}
	if err = d.CompleteStage(ctx, auth, progress); err != nil {
		return false, fmt.Errorf("settle linked baseline: %w", err)
	}
	return true, nil
}

func linkedReader(auth proof.RunAuthority, spec proof.ActivationSpec, rows []proof.StageProgress) bool {
	return auth.Access.Stage.Stage == TaskBaseline && spec.Requirement != "" && len(rows) == 0 &&
		!auth.Fresh && !auth.Independent && auth.FreshnessID == ""
}

func (d ProofStageDriver) linkedCapture(
	ctx context.Context,
	auth proof.RunAuthority,
) (proof.LinkedCapture, bool, error) {
	var none proof.LinkedCapture
	ledger, ok := d.Runs.Ledger.(linkedBaselines)
	if !ok {
		return none, false, nil
	}
	// A run this Requirement already owns finishes under its own reservation.
	attached, err := d.attachedObligations(ctx, auth)
	if err != nil || len(attached) > 0 {
		return none, false, err
	}
	capture, found, err := ledger.LinkedBaseline(ctx, auth)
	if err != nil {
		return none, false, fmt.Errorf("find linked baseline: %w", err)
	}
	return capture, found, nil
}

// baselineObligation returns the binding's obligation if it has exactly one
// and that one does not ask for a sample of its own.
func baselineObligation(pin proof.Pin, binding proof.StageBinding) (proof.Obligation, string, bool) {
	var due proof.Obligation
	var phase string
	count := 0
	for _, ob := range pin.Effective.Obligations {
		at := slices.IndexFunc(
			ob.Scope.Phases, func(p string) bool { return slices.Contains(binding.Scope.Phases, p) },
		)
		if at >= 0 {
			due, phase = ob, ob.Scope.Phases[at]
			count++
		}
	}
	return due, phase, count == 1 && !due.Scope.Fresh && !due.Scope.Always && !due.Scope.AfterRelease
}

// reviewLinked returns false when the verifier refuses the capture for this
// receiver. The refusal stays on file.
func (driver *runDriver) reviewLinked(
	ctx context.Context,
	member StageMember,
	capture proof.RecordedObservation,
) (proof.StageProgress, bool, error) {
	var none proof.StageProgress
	owner := proof.Ownership{
		Receiver:    member.Set.Inputs.Receiver,
		Request:     driver.execution(member.Set),
		Obligation:  member.Obligation,
		Expectation: member.Expectation,
	}
	source := priorConsumer(capture, owner.Receiver)
	if source == nil {
		return none, false, nil
	}
	driver.work.Source = member.Set
	driver.work.Source.Inputs.Receiver = source
	req, err := driver.applicationRequest(owner, capture.Observation)
	if err != nil {
		return none, false, err
	}
	applied, assessed, err := driver.assess(ctx, owner, req)
	if err != nil {
		return none, false, err
	}
	app := applied.GetResult().GetApplicability()
	if !proto.Equal(app.GetReceiver(), owner.Receiver) {
		return none, false, proof.ErrIntegrity
	}
	if applied.GetState() != proofIntact {
		return none, false, nil
	}
	if !slices.Equal(app.ObservationIds, []string{capture.Observation.Id}) {
		return none, false, proof.ErrIntegrity
	}
	if reviewErr := driver.review(ctx, owner, capture.Observation, applied, assessed); reviewErr != nil {
		return none, false, reviewErr
	}
	// A joint judgment measured the inputs on both sides of the model call.
	// A review that was already on file needs them measured now.
	if assessed == nil {
		if checkErr := driver.checkApplication(ctx, owner, applied.Id); checkErr != nil {
			return none, false, checkErr
		}
	}
	return driver.linkedVerdict(ctx, owner, applied.Id)
}

func (driver *runDriver) linkedVerdict(
	ctx context.Context,
	owner proof.Ownership,
	application string,
) (proof.StageProgress, bool, error) {
	result, err := driver.host.Ledger.ProofDelivery(
		ctx, driver.auth, owner.Receiver.GetScope().GetChange(), application+"/review",
	)
	if err != nil {
		return proof.StageProgress{}, false, fmt.Errorf("read linked review: %w", err)
	}
	if !proto.Equal(result.GetResult().GetReview().GetReceiver(), owner.Receiver) {
		return proof.StageProgress{}, false, proof.ErrIntegrity
	}
	return proof.StageProgress{
		Key:           driver.auth.Access.Stage,
		Obligation:    owner.Receiver.Obligation,
		Revision:      1,
		Disposition:   proof.Settled,
		RequestID:     result.RequestId,
		DecisionID:    result.GetResult().DecisionId,
		ApplicationID: application,
		VerdictID:     result.Id,
		Explanation:   result.Reason,
	}, true, nil
}
