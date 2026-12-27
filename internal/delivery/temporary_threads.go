package delivery

import (
	"context"
	"errors"
)

// SchedulerHostStatus stands in for the incoming Scheduler implementation.
type SchedulerHostStatus struct{ Name, Status string }

func (c *Controller) schedulerStatus(_ context.Context) (string, []SchedulerHostStatus, error) {
	return "No configured hosts", nil, nil
}
func (c *Controller) schedulerTurn(_ context.Context, _, _, _ string) (string, error) {
	return "", errors.New("scheduler isolated")
}
