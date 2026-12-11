package enginehost

import (
	"context"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// guidanceFile is the file, in a repository, that holds the owner's priorities for that repository.
const guidanceFile = ".orrery/guidance.md"

// guidanceHeading opens the section of a judging prompt that carries the owner's priorities.
const guidanceHeading = "## Your owner's priorities"

// guidanceBound is the most bytes of guidance a section shows; longer guidance is noted (see recordLongGuidance).
const guidanceBound = 2000

// judgesWithGuidance reports whether a step of role gets the owner's guidance section. The five roles that run work
// (implementer, agent-node, release-step, test-runner and evidence-gatherer) get none, and so does a step with no role.
// Every other role gets one, including a role this build does not know.
func judgesWithGuidance(role string) bool {
	switch role {
	case "", "implementer", "agent-node", "release-step", "test-runner", "evidence-gatherer":
		return false
	}
	return true
}

// GuidanceSource names a repository on a host by its path there. Host is resolved as Steps' Hosts resolve host names.
type GuidanceSource struct {
	Host       string
	Repository string
}

// GuidanceSources lists the repositories whose guidance a step reads, in the order they are listed (see StepStart.Guidance).
type GuidanceSources struct {
	Repositories []GuidanceSource
}

// guidanceText is what one read of a repository's guidance file found. CommonDir is the absolute common git directory of
// the repository, Blob is the file's blob id, and Data is the file's bytes.
type guidanceText struct {
	CommonDir string
	Blob      string
	Data      []byte
}

// readGuidance reads the guidance file of the repository at dir on host. It returns what the read found, and whether the
// file exists.
func (s *Steps) readGuidance(ctx context.Context, host hostexec.Host, dir string) (guidanceText, bool, error) {
	return guidanceText{}, false, nil
}

// guidanceBody returns the text a section shows for read, and false when read has none to show.
func guidanceBody(read guidanceText) (string, bool) {
	return "", false
}

// withGuidance returns start with the owner's guidance section added to its prompt, when its role judges with guidance
// (see judgesWithGuidance). The guidance is read from the repositories start names (see StepStart.Guidance), or from the
// step's own workspace repository when it names none.
func (s *Steps) withGuidance(ctx context.Context, hostName string, host hostexec.Host, start StepStart) StepStart {
	return start
}

// withoutGuidance returns prompt with the guidance section withGuidance added taken out, so the judge reads the step's own
// prompt.
func withoutGuidance(prompt string) string {
	return prompt
}

// noteGuidance records the guidance read found for the repository on hostName, and calls GuidanceChanged when its blob is
// not the one last recorded for that repository.
func (s *Steps) noteGuidance(ctx context.Context, hostName string, read guidanceText) {}

// recordLongGuidance notes that read's guidance is longer than guidanceBound, so a section shows only its start.
func (s *Steps) recordLongGuidance(ctx context.Context, read guidanceText) {}

// sourcesGuidance returns the guidance section for the repositories sources lists, each under a line naming it, or "" when
// none of them has guidance to show.
func (s *Steps) sourcesGuidance(ctx context.Context, sources []GuidanceSource) string {
	return ""
}
