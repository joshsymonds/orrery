package enginehost

import (
	"context"
)

// Watch sends the events of the command run id that follow the offsets from, until the run ends. It is not implemented
// yet.
func (*CommandRuns) Watch(context.Context, string, CommandOffsets, func(CommandEvent) error) error {
	return commandRunsUnsupported("watch command run")
}

// publish sends ev to the watchers of the command run id. It is not implemented yet and does nothing.
func (*CommandRuns) publish(int64, CommandEvent) {}
