package store

import (
	"context"
	"fmt"
)

// costPath is the path of the cost node, the top-level node whose checks run the base run of the epic's first Done
// gate, which is kept for reviewers that set gate_output.
const costPath = "cost"

// CostChecks returns the checks of the cost node among checks that ended, ran and did not exit EnvironmentExit, in
// their given order. Those are the base runs of the first Done gate kept for reviewers that set gate_output. It returns
// none when no check qualifies.
func CostChecks(checks []NodeCheck) []NodeCheck {
	var cost []NodeCheck
	for _, check := range checks {
		if check.Path == costPath && check.State == NodeEnded && check.NotRun == "" &&
			!EnvironmentExited(check.Exit, check.TimedOut) {
			cost = append(cost, check)
		}
	}
	return cost
}

// BaseCost returns CostChecks of the checks of epic, ordered by created, then id: the base runs of the epic's first
// Done gate kept for reviewers that set gate_output.
func (s *Store) BaseCost(ctx context.Context, epic string) ([]NodeCheck, error) {
	checks, err := s.NodeChecks(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("base cost of epic %s: %w", epic, err)
	}
	return CostChecks(checks), nil
}
