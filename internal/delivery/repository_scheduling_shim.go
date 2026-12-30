package delivery

import "context"

// Isolated contribution only. Remove when integrating co-machines.
func (c *Controller) projectSchedulingFacts(context.Context, string) (string, error) {
	return "Project preferences unavailable.", nil
}

func (c *Controller) projectSchedulingTurn(context.Context, string, string, string, string) (string, error) {
	return "Scheduling unavailable. No scheduling change.", nil
}
