package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// A snapshot on ask requests the owner's own observation. Never derive this
// authority from the wording of an ordinary question or an agreement change.
func askBlueprintJudgment(req *v1.DeliveryDecideRequest, current *v1.DeliveryRecord) error {
	if req.GetProposed() != nil || req.GetBody() != "" {
		return errors.New("ask about the delivered snapshot separately from any agreement or plan edits")
	}
	if current.GetState() != PhaseVerifying || req.GetSnapshot() != current.GetSnapshot() {
		return fmt.Errorf("read the current unjudged delivery snapshot before asking the owner: %w", ErrContractVersion)
	}
	blueprints, err := reviewedBlueprints(current)
	if err != nil {
		return err
	}
	var observations []string
	for _, b := range blueprints {
		for _, scenario := range b.GetScenarios() {
			if scenario.GetOwnerJudgment() && scenario.GetOpen() == "" {
				observations = append(observations, observationText(b, scenario))
			}
		}
	}
	if len(observations) == 0 {
		return errors.New("no agreed scenario requires owner judgment; omit snapshot for an ordinary question")
	}
	req.Reason = "Fulfillment waits on this. Accept only if you personally observed all of the following " +
		"in this delivery. Reject to leave them unconfirmed.\n" + strings.Join(observations, "\n") + "\n" + req.GetReason()
	return nil
}

func observationText(b *enginev1.DesignBlueprint, scenario *enginev1.BlueprintScenario) string {
	text := fmt.Sprintf("%q revision %d, scenario %q — %q → %q", b.GetId(), b.GetRevision(),
		scenario.GetId(), scenario.GetStimulus(), scenario.GetExpected())
	if scenario.GetSimulated() != "" {
		text += fmt.Sprintf(" (simulated input %q)", scenario.GetSimulated())
	}
	return text
}

// The owner answers the immutable pending sequence. Only the store copies the
// reviewed snapshot into the answer. A stale question can always be dismissed.
func answerBlueprintJudgment(req *v1.DeliveryDecideRequest, current *v1.DeliveryRecord) error {
	decisions := current.GetDecisions()
	question := decisions[len(decisions)-1]
	if question.GetSnapshot() == "" {
		return nil
	}
	if req.GetAction() == deliveryAccept && !sameDeliveredRevisions(question.GetSnapshot(), current.GetSnapshot()) {
		return fmt.Errorf(
			"delivery changed; reject the stale question and review the new snapshot: %w",
			ErrContractVersion,
		)
	}
	req.Snapshot = question.GetSnapshot()
	return nil
}

func checkBlueprintJudgment(current, judged *v1.DeliveryRecord) error {
	blueprints, err := reviewedBlueprints(current)
	if err != nil {
		return err
	}
	if len(blueprints) == 0 || OwnerObservedDelivery(current) {
		return nil
	}
	holds := make(map[string]bool)
	for _, r := range judged.GetRequirements() {
		holds[r.GetId()] = r.GetVerdict().GetVerdict() == evidence.VerdictHolds
	}
	for _, b := range blueprints {
		for _, scenario := range b.GetScenarios() {
			if !scenario.GetOwnerJudgment() || scenario.GetOpen() != "" {
				continue
			}
			for _, id := range scenario.GetRequirements() {
				if holds[id] {
					return fmt.Errorf("requirement %s needs owner judgment for blueprint %q scenario %q; "+
						"use ask with the current snapshot and no edits, or report fails or undetermined",
						id, b.GetId(), scenario.GetId())
				}
			}
		}
	}
	return nil
}

// OwnerObservedDelivery reports the owner's latest answer for this combination.
// Evidence can change the Director's verdict without changing what the owner saw.
func OwnerObservedDelivery(current *v1.DeliveryRecord) bool {
	for _, d := range slices.Backward(current.GetDecisions()) {
		if d.GetActor() == MakerOwner && sameDeliveredRevisions(d.GetSnapshot(), current.GetSnapshot()) &&
			(d.GetAction() == deliveryAccept || d.GetAction() == deliveryReject) {
			return d.GetAction() == deliveryAccept
		}
	}
	return false
}

func sameDeliveredRevisions(a, b string) bool {
	left, _, _ := strings.Cut(a, ".")
	right, _, _ := strings.Cut(b, ".")
	return left != "" && left == right
}

// A collector can resume after the owner replies. Use the decision from the
// current read so the combined wake carries the answer that resumed verification.
func observationBrief(record *v1.DeliveryRecord) string {
	decisions := record.GetDecisions()
	if len(decisions) == 0 {
		return ""
	}
	last := decisions[len(decisions)-1]
	if last.GetActor() != MakerOwner || last.GetSnapshot() == "" {
		return ""
	}
	switch last.GetAction() {
	case deliveryAccept:
		if sameDeliveredRevisions(last.GetSnapshot(), record.GetSnapshot()) {
			return " Owner accepted the Blueprint observation. " + last.GetReason()
		}
	case deliveryReject:
		return " Owner rejected the Blueprint observation. " + last.GetReason()
	}
	return ""
}
