package enginehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// WitnessStepID binds the identification to the inputs before a claim exists.
// The step row survives the interval between the model return and either
// preparing the witness or parking the task. Neither outcome is proof credit.
func (m ProofModel) WitnessStepID(
	inputs proof.ActivationSpec, receiver *v1.ProofRecord_Consumer, after string, items []evidence.Item,
) (string, error) {
	// The blind question is about the pinned solution and authorized items. Never
	// share the physical activation, which still binds each overlay and receipt.
	fields := claimFields
	if len(items) > 1 {
		var err error
		receiver, err = claimTarget(receiver, len(items))
		if err != nil || after != "" {
			return "", proof.ErrInvalid
		}
		fields = identitiesField
		inputs.Slot, inputs.Overlay, inputs.EvidenceRun, inputs.EvidenceDigest = proto.Uint32(0), nil, "", ""
		inputs.InputDigest, err = questionDigest(items, receiver)
		if err != nil {
			return "", err
		}
	}
	activation, err := proof.FreezeActivation(inputs)
	if err != nil {
		return "", fmt.Errorf("freeze witness inputs: %w", err)
	}
	// Pin the substantive question, excluding volatile proof index entries and session tokens.
	id := identificationID(strings.Join([]string{
		activation.Key(), m.Start.Agent, m.Start.Role, m.Start.Workspace, m.claimQuestion(receiver), fields,
	}, "\x00"))
	if after != "" {
		id = identificationID(id + "\x00after\x00" + after)
	}
	return id, nil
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
		if row.ID != id || row.Epic != m.Start.Epic || !m.witnessRevision(row.Revision) ||
			row.Workspace != m.Start.Workspace || row.Role != m.Start.Role || row.Agent != m.Start.Agent ||
			!row.ReadOnly || !row.Unjudged {
			return "", false, &WitnessStepError{
				Step: id, End: "unusable", Reason: "stored verifier does not match the requested checkout or authority",
			}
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

// StepStart accepts an abbreviated commit. The stored checkout has the
// full object id. The exact submitted spelling is bound into the step id.
func (m ProofModel) witnessRevision(commit string) bool {
	return m.Start.Revision != "" && strings.HasPrefix(commit, m.Start.Revision)
}

// WitnessStepError reports a verifier that cannot supply a decision for this
// request. A transient failure to observe a running process remains resumable.
type WitnessStepError struct {
	Step, End, Fault, Reason string
}

func (e *WitnessStepError) Error() string {
	return fmt.Sprintf("witness verifier %s ended %s: %s", e.Step, e.End, strings.TrimSpace(e.Fault+" "+e.Reason))
}

func identificationFailure(row store.StepRow) error {
	return &WitnessStepError{Step: row.ID, End: row.End, Fault: row.Fault, Reason: row.Reason}
}

func (m ProofModel) judgeFailure(row store.StepRow) error {
	if m.Start.ID != "" && row.End != stepStoppedEnd && row.End != stepRestartedEnd {
		return identificationFailure(row)
	}
	return fmt.Errorf("%w: %s", proof.ErrUnavailable, row.Reason)
}

// A concurrent start can win after the read. A launch can also store
// its own final failed row before returning an error. Reconcile both
// outcomes before reporting a start failure.
func (m ProofModel) startJudge(ctx context.Context, start StepStart) (string, error) {
	id, err := m.Steps.Start(ctx, start)
	if err == nil {
		return id, nil
	}
	// A paused launch has no attempt to reconcile or decision to classify.
	if errors.Is(err, store.ErrChangePaused) {
		return "", fmt.Errorf("start proof judge: %w: %w", proof.ErrUnavailable, err)
	}
	if m.Start.ID != "" && (errors.Is(err, ErrStepExists) || id == start.ID) {
		existing, found, readErr := m.witnessStep(ctx)
		if readErr != nil {
			return "", readErr
		}
		if found {
			return existing, nil
		}
	}
	if m.Start.ID != "" && ctx.Err() == nil && !errors.Is(err, ErrStepExists) {
		return "", &WitnessStepError{Step: start.ID, End: "unstarted", Reason: err.Error()}
	}
	return "", fmt.Errorf("start proof judge: %w", err)
}
