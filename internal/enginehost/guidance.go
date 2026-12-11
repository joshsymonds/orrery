package enginehost

import (
	"context"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// GuidanceSource names a repository on a host by its path there. Host is resolved as Steps' Hosts resolve host names.
type GuidanceSource struct {
	Host       string
	Repository string
}

// GuidanceSources lists the repositories whose guidance a step reads, in the order they are listed (see StepStart.Guidance).
type GuidanceSources struct {
	Repositories []GuidanceSource
}

// withGuidance returns start with the owner's guidance section added to its prompt, for a judging step. It is a stub
// until the guidance section is built.
func (s *Steps) withGuidance(_ context.Context, _ string, _ hostexec.Host, start StepStart) StepStart {
	return start
}

// withoutGuidance returns prompt with the guidance section taken out, so the judge reads the step's own prompt. It is a
// stub until the guidance section is built.
func withoutGuidance(prompt string) string {
	return prompt
}
