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
func inputPreview(records []*proof.Record, before, after string) string {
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
	// Keep values in the cited manifests. A change of toolchain, overlays
	// or external inputs can matter even for the same Git revision.
	from, to := a.ProtoReflect(), b.ProtoReflect()
	fields := from.Descriptor().Fields()
	var names []string
	for i := range fields.Len() {
		field := fields.Get(i)
		if field.Name() != "digest" && !from.Get(field).Equal(to.Get(field)) {
			names = append(names, string(field.Name()))
		}
	}
	if len(names) == 0 {
		return ""
	}
	msg := "Changed inputs: " + strings.Join(names, ", ") + "."
	if !slices.Contains(names, "sources") {
		return msg
	}
	return msg + " " + sourceChanges(a, b)
}

func sourceChanges(a, b *v1.ProofRecord_Manifest) string {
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

// Each row may have a different receiving inventory. Describe each distinct
// difference once, bound to the citations the model can retrieve.
func comparisonQuestion(js []ReleaseClaim, question string) string {
	first := js[0].Judgment
	if first.Stage.Stage == TaskBaseline {
		question = "Judge applicability to the bare execution base. A faithful capture can apply even when the test is absent and the assertion fails. The isolated overlay and its named failures are judged later. Incomplete or unrelated evidence still blocks coverage.\n" + question
	}
	app := first.Request.GetRequest().GetApplicability()
	source := app.GetSource().GetScope().GetCandidate()
	target := first.Request.GetScope().GetCandidate()
	moved := source != "" && target != "" && source != target
	seen := map[string]bool{}
	var changes strings.Builder
	for _, claim := range js {
		j := claim.Judgment
		dest := j.Request.GetRequest().GetApplicability().GetReceiverManifestId()
		if seen[dest] || !moved && dest == app.SourceManifestId {
			continue
		}
		seen[dest] = true
		preview := inputPreview(j.Citations, app.SourceManifestId, dest)
		if preview != "" || moved {
			fmt.Fprintf(&changes, "\nPreview for manifests %q and %q. %s", app.SourceManifestId, dest, preview)
		}
	}
	if changes.Len() == 0 {
		return question
	}
	if moved {
		question += fmt.Sprintf("\nInspect the source diff from %q to %q.", source, target)
	}
	return question + changes.String() + " " + changedInputs +
		" Judge the delta once. For each witness explain in basis which inputs it relies on, why coverage survives " +
		"and what would reopen the finding. Check additions and absent inputs too. Matching selectors alone are " +
		"insufficient. If a relevant difference is unknown or the witness may change, choose MISSING."
}
