package enginehost

import (
	"context"
	"time"
)

// Start queues a command run for caller and returns its id. It is not implemented yet.
func (*CommandRuns) Start(context.Context, string, []string, time.Duration, string) (string, error) {
	return "", commandRunsUnsupported("start command run")
}
