package enginehost

import (
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestAssessmentFindsSecondDeltaAtUnchangedHead(t *testing.T) {
	t.Parallel()
	f := assessmentFixture(t, func(map[string]any) {})
	j := &f.claims[1].Judgment
	app := j.Request.GetRequest().GetApplicability()
	source := &v1.ProofRecord_Manifest{Environment: []*v1.ProofRecord_Input{{Name: "mode", Identity: "private value"}}}
	target := &v1.ProofRecord_Manifest{Sources: []*v1.ProofRecord_Input{{Name: "new.conf"}}}
	j.Citations = append(j.Citations,
		&proof.Record{Id: app.SourceManifestId, Payload: &v1.ProofRecord_Manifest_{Manifest: source}},
		&proof.Record{Id: app.ReceiverManifestId, Payload: &v1.ProofRecord_Manifest_{Manifest: target}})
	if _, err := f.model.AssessProofs(t.Context(), f.claims); err != nil {
		t.Fatal(err)
	}
	prompt := f.probe.starts[0].Prompt
	if !strings.Contains(prompt, "environment") || !strings.Contains(prompt, "new.conf") ||
		!strings.Contains(prompt, "reopen") || strings.Contains(prompt, "private value") {
		t.Fatalf("missing or unbounded comparison for %s", app.ReceiverManifestId)
	}
}
