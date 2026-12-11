package enginehost

import (
	"context"
)

// Resume resumes the command runs the store records as open, after a restart. It is not implemented yet.
func (*CommandRuns) Resume(context.Context) error {
	return commandRunsUnsupported("resume command runs")
}
