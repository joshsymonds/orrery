package proof

import (
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// The reviewed reporter commits to all physical inputs, including effective
// selection, separately from the designation of the authorized receiver.
const (
	sealCount       = 2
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
