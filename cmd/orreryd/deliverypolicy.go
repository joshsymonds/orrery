package main

import (
	"fmt"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// CheckDeliveryPolicy verifies the complete reviewed execution before the controller commissions a Change.
func (*productionStages) CheckDeliveryPolicy(row store.ChangeRow) error {
	if err := enginehost.ValidateDeliveryPolicy(row); err != nil {
		return fmt.Errorf("delivery policy for %s: %w", row.ID, err)
	}
	return nil
}
