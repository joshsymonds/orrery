package enginehost

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Decision 0009. A matching invocation is not proof that the edit is immaterial.
const changedInputs = "A change to an input, assertion, interaction, freshness or independence requirement reopens the affected work."

// Index each shared observation once, even when many readers can cite it.
func selectionRevisions(js []proof.Judgment) string {
	byID := map[string]string{}
	target := js[0].Request.GetScope().GetCandidate()
	for _, j := range js {
		for _, r := range j.Citations {
			source := r.GetScope().GetCandidate()
			if r.GetObservation() != nil && source != "" && source != target {
				byID[r.Id] = source
			}
		}
	}
	if len(byID) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(
		&b,
		" Compare these prior revisions with %q. Eligibility permits comparison only. A matching invocation can have different source and tests. Inspect the diff before proposing reuse. %s",
		target,
		changedInputs,
	)
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		fmt.Fprintf(&b, " %q from %q.", id, byID[id])
	}
	return b.String()
}

// The path index is a preview only. Keep the manifests and both revisions
// available for the actual comparison, including any non-file inputs.
func sourceChanges(records []*proof.Record, before, after string) string {
	var a, b *v1.ProofRecord_Manifest
	for _, r := range records {
		switch r.Id {
		case before:
			a = r.GetManifest()
		case after:
			b = r.GetManifest()
		}
	}
	if a == nil || b == nil {
		return "Inspect both complete manifests."
	}
	left := make(map[string]*v1.ProofRecord_Input, len(a.Sources))
	for _, in := range a.Sources {
		left[in.GetName()] = in
	}
	for _, in := range b.Sources {
		name := in.GetName()
		if proto.Equal(left[name], in) {
			delete(left, name)
		} else {
			left[name] = in
		}
	}
	if len(left) == 0 {
		return "No difference indexed in Sources. Check both complete manifests."
	}
	paths := slices.Sorted(maps.Keys(left))
	return fmt.Sprintf(
		"Changed Sources (%d, preview): %s.",
		len(paths),
		JudgeText(fmt.Sprintf("%q", firstRows(paths)), judgeLineBytes),
	)
}
