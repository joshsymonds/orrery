package planner

import (
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// SteeringLines indexes the contract and summarizes decisions for a new or transferred steering
// session. Both summaries point to the change_get calls that read the full records.
func SteeringLines(row store.ChangeRow) ([]string, error) {
	lines, err := CompactContractLines(row)
	if err != nil {
		return nil, fmt.Errorf("contract lines of epic %s: %w", row.ID, err)
	}
	return append(append(lines, "Log:"), DecisionsSummary(row, 0, "")...), nil
}
