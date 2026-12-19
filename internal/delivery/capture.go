package delivery

import (
	"context"
	"crypto/sha256"
	"fmt"
)

// Evidence couples the ledger to the host's authorized capture reader.
// ReadCapture reads the complete retained object for this delivery and
// attempt. Never resolve a path supplied by a reviewer.
type Evidence interface {
	Ledger
	ReadCapture(context.Context, Observation) (string, error)
}

// Capture gives the judge the immutable bytes actually checked, including
// any exit status and other metadata the host included in the capture.
type Capture struct {
	Observation
	Content string
}

// Digest identifies the exact bytes retained by the producer.
func Digest(content string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
}

func verified(ctx context.Context, source Evidence, obs Observation) (Capture, error) {
	content, err := source.ReadCapture(ctx, obs)
	if err != nil {
		return Capture{}, fmt.Errorf("read retained attempt %q: %w", obs.Attempt, err)
	}
	if Digest(content) != obs.Artifact {
		return Capture{}, fmt.Errorf("capture of attempt %q differs from receipt: %w", obs.Attempt, ErrCorrupt)
	}
	return Capture{Observation: obs, Content: content}, nil
}

// Current returns the findings and verified evidence for an active claim.
// Reading a historical receipt alone conveys no credit. Recheck the revision
// after reading external bytes. The controller still owns the final write fence.
func Current(ctx context.Context, source Evidence, claim Claim) (Assessment, Capture, error) {
	if source == nil || !claim.ValidAssignment() {
		return Assessment{}, Capture{}, ErrInvalid
	}
	a, err := source.Read(ctx, claim.Delivery, claim.ID, 0)
	if err != nil {
		return Assessment{}, Capture{}, fmt.Errorf("read current claim: %w", err)
	}
	if !a.active(claim) {
		return Assessment{}, Capture{}, ErrStale
	}
	if a.Observation == nil {
		return Assessment{}, Capture{}, ErrMissing
	}
	if a.Observation.Measurement != claim.Measurement {
		return Assessment{}, Capture{}, ErrStale
	}
	capture, err := verified(ctx, source, *a.Observation)
	if err != nil {
		return Assessment{}, Capture{}, err
	}
	current, err := source.Read(ctx, claim.Delivery, claim.ID, 0)
	if err != nil {
		return Assessment{}, Capture{}, fmt.Errorf("refresh current claim: %w", err)
	}
	if current.Revision != a.Revision || !current.active(claim) ||
		current.Observation == nil || *current.Observation != capture.Observation {
		return Assessment{}, Capture{}, ErrStale
	}
	return current, capture, nil
}

func (a Assessment) active(claim Claim) bool {
	return a.Revision > 0 && !a.Withdrawn && a.Claim.Equal(claim)
}
