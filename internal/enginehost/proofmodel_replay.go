package enginehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// WitnessStepID binds the identification to the inputs before a claim exists.
// The step row survives the interval between the model return and either
// preparing the witness or parking the task. Neither outcome is proof credit.
func WitnessStepID(inputs proof.ActivationSpec) (string, error) {
	activation, err := proof.FreezeActivation(inputs)
	if err != nil {
		return "", fmt.Errorf("freeze witness inputs: %w", err)
	}
	return identificationID(activation.Key()), nil
}

func identificationID(input string) string {
	digest := sha256.Sum256([]byte("witness-identification-v1\x00" + input))
	return fmt.Sprintf("%x", digest[:16])
}

// An interruption has no decision. Resume from a distinct identity after each
// interrupted step. A running or completed step is observed through Subscribe.
func (m ProofModel) witnessStep(ctx context.Context) (string, bool, error) {
	reader, ok := m.Reader.(interface {
		Step(context.Context, string) (store.StepRow, error)
	})
	if !ok {
		return "", false, proof.ErrInvalid
	}
	id := m.Start.ID
	for {
		row, err := reader.Step(ctx, id)
		if errors.Is(err, store.ErrNoStep) {
			return id, false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("read identification %s: %w", id, err)
		}
		if row.ID != id || row.Epic != m.Start.Epic || row.Revision != m.Start.Revision ||
			row.Workspace != m.Start.Workspace || row.Role != m.Start.Role || row.Agent != m.Start.Agent ||
			!row.ReadOnly || !row.Unjudged {
			return "", false, proof.ErrStale
		}
		switch row.End {
		case stepStoppedEnd, stepRestartedEnd:
			id = identificationID(id)
		case "", stepLoopEndDone:
			return id, true, nil
		default:
			return "", false, identificationFailure(row)
		}
	}
}

// A final step failure is durable too. Keep the underlying cause visible to
// the planner, which can choose a fresh attempt. Subscription errors have
// no final row and remain resumable.
func identificationFailure(row store.StepRow) error {
	return &ClaimIdentificationError{
		Reason: fmt.Sprintf(
			"verifier step %s ended %s before returning a usable identification: %s",
			row.ID,
			row.End,
			row.Reason,
		),
	}
}
