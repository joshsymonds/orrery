package proof

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// The reviewed reporter commits to all physical inputs, including effective
// selection, separately from the designation of the authorized receiver.
const (
	sealCount       = 2
	PeerPhaseSeal   = "peer-phase/v1"
	MeasurementSeal = "measurement/v1"
	ReceiverSeal    = "review and selection"
)

// Measurement returns canonical bytes solely for finding physical matches.
// Never use it to replace either receiver's signed inventory or review.
func Measurement(m *v1.ProofRecord_Manifest) []byte {
	if m.GetDigest() == "" || len(m.RequestedOverlays)+len(m.ActualOverlays) > 0 || len(m.Config) < sealCount ||
		len(InputGaps(m)) != 0 {
		return nil
	}
	i := len(m.Config) - sealCount
	physical, review := m.Config[i], m.Config[i+1]
	if physical.GetName() != MeasurementSeal || review.GetName() != ReceiverSeal || !digestOK(physical.Identity) ||
		!digestOK(review.Identity) ||
		slices.ContainsFunc(m.Config[:i], func(c *v1.ProofRecord_Input) bool {
			return c.GetName() == MeasurementSeal || c.GetName() == ReceiverSeal
		}) {
		return nil
	}
	digest, err := ManifestDigest(m)
	if err != nil || digest != m.Digest {
		return nil
	}
	physicalOnly := proto.CloneOf(m)
	physicalOnly.Config = physicalOnly.Config[:i+1]
	physicalOnly.Digest = ""
	b, err := (proto.MarshalOptions{Deterministic: true}).Marshal(physicalOnly)
	if err != nil {
		return nil
	}
	return b
}

// PeerChecks requires either an explicit project command mapping or the
// reviewed reporter's opt-in for this exact phase. The declaration can bind
// several phases to the same recipe, including ones that require fresh work.
// Callers must still verify the complete measurement before sharing.
func (binding StageBinding) PeerChecks(phase string, m *v1.ProofRecord_Manifest) ([]BoundCheck, bool) {
	checks, ok := binding.CompositionChecks(phase)
	if !ok || phase == "" || phase != m.GetCoverage().GetKind() {
		return nil, false
	}
	if len(checks) != 0 {
		return checks, true
	}
	return nil, sealedPhase(phase, m)
}

func sealedPhase(phase string, m *v1.ProofRecord_Manifest) bool {
	return slices.ContainsFunc(m.GetConfig(), func(in *v1.ProofRecord_Input) bool {
		return in.GetName() == PeerPhaseSeal && in.Identity == phase && in.State == verified &&
			in.Sha256 == fmt.Sprintf("%x", sha256.Sum256([]byte(phase)))
	})
}

// RepeatsCheck reports whether another activation can supply this check. A
// composition follows PeerChecks. A release accepts only an ordinary phase the
// reporter sealed, and callers limit its source to the same release binding.
// Callers must still compare the complete measurement.
func (binding StageBinding) RepeatsCheck(phase string, m *v1.ProofRecord_Manifest) bool {
	if _, ok := binding.PeerChecks(phase, m); ok {
		return true
	}
	return binding.Stage == releaseStage && binding.Gate == "" && binding.Scope.Required &&
		binding.AllowsCheckObservers(nil) && slices.Contains(binding.Scope.Phases, phase) &&
		ordinaryCheckPhase(phase) && phase == m.GetCoverage().GetKind() && sealedPhase(phase, m)
}

// PeerObligation never replaces an independent sample or a claim judgment.
func PeerObligation(ob *v1.ProofRecord_Obligation) bool {
	return ob.GetRequired() && !ob.Fresh && !ob.Always && !ob.AfterRelease && ob.Claim == ""
}
