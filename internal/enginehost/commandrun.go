package enginehost

import (
	"context"

	"github.com/joshsymonds/orrery/internal/store"
)

// launch starts the command run on the machine its grant names. It is not implemented yet.
func (*CommandRuns) launch(context.Context, store.CommandRun) error {
	return commandRunsUnsupported("launch command run")
}

// Stop stops the command run id, recording reason. It is not implemented yet.
func (*CommandRuns) Stop(context.Context, string, string) error {
	return commandRunsUnsupported("stop command run")
}
