package enginehost

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Both reviewed reporters measure the ordered claims as an external input.
// A reporter ignoring the new field must never return the same reservation
// identity for commands with different output requirements.
func (exchange *projectExchange) verifyClaimIdentity(manifest *v1.ProofRecord_Manifest) error {
	claims := exchange.req.Claims
	if !slices.ContainsFunc(claims, func(c proof.RecipeClaim) bool { return len(c.Artifacts) > 0 }) {
		return nil
	}
	data, err := json.Marshal(claims)
	if err != nil {
		return fmt.Errorf("encode claims: %w", err)
	}
	identity := fmt.Sprintf("%x", sha256.Sum256(data))
	if !slices.ContainsFunc(manifest.External, func(in *v1.ProofRecord_Input) bool {
		return in.GetState() == proofIntact && in.Identity == identity
	}) {
		return fmt.Errorf("%w: reporter did not measure the accepted claims and named outputs", proof.ErrIntegrity)
	}
	return nil
}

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
			for _, want := range exchange.req.Expected {
				if !claimOutputLinked(report, want, refs[name]) {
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

func claimOutputLinked(report *v1.ProofRecord_Observation, want proof.RecipeExpected, out *v1.ProofRecord_Output) bool {
	for _, m := range report.Members {
		if m.Name != want.Member || m.Witness != want.Witness {
			continue
		}
		if m.State != proofIntact && report.Integrity != proofIntact {
			return true
		}
		// verifyMembers has already compared these references to the report.
		if out.GetKind() == proofArtifactKind && out.Integrity == proofIntact && out.Size != nil &&
			out.Sha256 != "" &&
			slices.ContainsFunc(m.Outputs, func(ref *v1.ProofRecord_Output) bool {
				return ref.Name == out.Name && ref.Run == out.Run
			}) {
			return true
		}
	}
	return false
}
