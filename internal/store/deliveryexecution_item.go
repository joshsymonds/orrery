package store

import (
	"fmt"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// The preparation step cannot substitute claims or proof material between
// review and execution, even if every canonical id still matches.
func validatePreparedRequirements(row ChangeRow, change *v1.DeliveryChange) error {
	spec, err := DeliverySpecification(change)
	if err != nil {
		return err
	}
	expected := make(map[string]ChangeRequirement, len(spec.GetRequirements()))
	for _, requirement := range spec.GetRequirements() {
		expected[requirement.GetId()] = RequirementOf(requirement)
	}
	for _, got := range row.Requirements {
		want, found := expected[got.ID]
		if !found || got.Text != want.Text || got.Evidence != want.Evidence || got.Kind != want.Kind ||
			!evidence.Current(listsAsNull(want.Item), listsAsNull(got.Item)) {
			return fmt.Errorf(
				"prepared change %s differs from the approved specification at %s; prepare it again",
				row.ID,
				got.ID,
			)
		}
		delete(expected, got.ID)
	}
	if len(expected) != 0 {
		return fmt.Errorf("prepared change %s is missing assigned requirements; prepare it again", row.ID)
	}
	return nil
}

// RequirementOf projects the executable fields of a requirement. Task ownership
// and captured state are derived by the engine rather than client input.
func RequirementOf(row *enginev1.EpicRequirement) ChangeRequirement {
	return ChangeRequirement{
		ID: row.GetId(), Text: row.GetText(), Evidence: row.GetEvidence(), Kind: row.GetKind(),
		Item: EvidenceItemOf(row.GetItem()),
	}
}

// EvidenceItemOf gives initial preparation, direct amendments and delivery
// revisions the same projection of a requirement's evidence item.
func EvidenceItemOf(item *enginev1.EvidenceItem) evidence.Item {
	var sources []evidence.Source
	if len(item.GetSources()) > 0 {
		sources = make([]evidence.Source, 0, len(item.GetSources()))
		for _, source := range item.GetSources() {
			sources = append(sources, evidence.Source{Path: source.GetPath(), Commit: source.GetCommit()})
		}
	}
	return evidence.Item{
		Capture:       item.GetCapture(),
		Limit:         item.GetLimit(),
		Artifacts:     item.GetArtifacts(),
		Supplied:      item.GetSupplied(),
		Conclusion:    item.GetConclusion(),
		Judge:         item.GetJudge(),
		Kind:          evidence.Kind(item.GetKind()),
		Tests:         item.GetTests(),
		Sources:       sources,
		AfterRelease:  item.GetAfterRelease(),
		BaselineShows: item.GetBaselineShows(),
	}
}
