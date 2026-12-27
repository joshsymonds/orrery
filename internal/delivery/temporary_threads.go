package delivery

import (
	"context"
	"errors"
)

type SchedulerHostStatus struct{ Name, Status string }

func (c *Controller) schedulerStatus(ctx context.Context) (string, []SchedulerHostStatus, error) {
	return "No configured hosts", nil, nil
}
func (c *Controller) schedulerTurn(ctx context.Context, id, text, history string) (string, error) {
	return "", errors.New("scheduler isolated")
}
