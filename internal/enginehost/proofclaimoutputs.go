package enginehost

import (
	"fmt"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Reporters may predate named outputs. A successful claim must cite each
// requested file from this attempt. The regular file, size and digest are
// checked by retainOutputs before any of these references enter the ledger.
func (exchange *projectExchange) verifyClaimOutputs(
	report *v1.ProofRecord_Observation,
	refs map[string]*v1.ProofRecord_Output,
) error {
	for i, claim := range exchange.req.Claims {
		for _, path := range claim.Artifacts {
			name := fmt.Sprintf("claims/%d/%s", i, path)
			out := refs[name]
			for _, want := range exchange.req.Expected {
				if !slices.ContainsFunc(report.Members, func(m *v1.ProofRecord_Member) bool {
					if m.Name != want.Member || m.Witness != want.Witness {
						return false
					}
					if m.State != proofIntact && report.Integrity != proofIntact {
						return true
					}
					return out.GetKind() == proofArtifactKind && out.Integrity == proofIntact && out.Size != nil &&
						out.Sha256 != "" &&
						slices.ContainsFunc(m.Outputs, func(ref *v1.ProofRecord_Output) bool {
							return ref.Name == name && ref.Run == exchange.req.AttemptID
						})
				}) {
					return fmt.Errorf(
						"%w: claim %s missing %s for %s",
						proof.ErrIntegrity,
						claim.Requirement,
						name,
						want.Member,
					)
				}
			}
		}
	}
	return nil
}
