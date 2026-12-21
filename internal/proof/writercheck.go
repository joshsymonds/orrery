package proof

import (
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// ComparableWriterChecks admits a comparison, never a verdict. The reviewed
// selector (including resolved packages and tests), coverage and execution
// environment must still match. Keep both full checkouts for the judge to
// assess the actual source delta, including its effect on this witness.
func ComparableWriterChecks(base string, before, after ResolvedInputs) bool {
	if !measuredWriterCheck(base, before) || !measuredWriterCheck(base, after) {
		return false
	}
	a, b := before.Actual, after.Actual
	equal := func(x, y *v1.ProofRecord_Input) bool { return proto.Equal(x, y) }
	return !commandChanged(a, b) && proto.Equal(a.Coverage, b.Coverage) &&
		slices.EqualFunc(a.Config, b.Config, equal) &&
		slices.EqualFunc(a.Toolchain, b.Toolchain, equal) &&
		slices.EqualFunc(a.Environment, b.Environment, equal) &&
		slices.EqualFunc(a.External, b.External, equal) &&
		slices.EqualFunc(a.Dependencies, b.Dependencies, writerDependency)
}

func measuredWriterCheck(base string, in ResolvedInputs) bool {
	m, c := in.Actual, in.Receiver
	if base == "" || c.GetScope() == nil || c.Requirement != "" || !ordinaryCheckPhase(c.Phase) ||
		m.GetCoverage().GetKind() != c.Phase || m.Coverage.Basis != base ||
		len(in.Unknowns)+len(m.RequestedOverlays)+len(m.ActualOverlays) != 0 ||
		len(m.Config) == 0 || len(InputGaps(m)) != 0 || !measuredCandidate(m, c, base) {
		return false
	}
	seal := m.Config[len(m.Config)-1]
	digest, err := ManifestDigest(m)
	return err == nil && digest == m.Digest && seal.Name == ReceiverSeal && digestOK(seal.Identity)
}

// The Git index describes the checkout itself. Dependency locks, import
// graphs and other measurements are independent inputs and must match.
func writerDependency(a, b *v1.ProofRecord_Input) bool {
	return proto.Equal(a, b) || a.Name == "index" && b.Name == a.Name &&
		a.Provenance == "git ls-files --stage" && b.Provenance == a.Provenance
}
