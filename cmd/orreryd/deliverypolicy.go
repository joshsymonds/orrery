package main

import (
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// CheckDeliveryPolicy verifies the complete reviewed execution before the controller commissions a Change.
func (*productionStages) CheckDeliveryPolicy(row store.ChangeRow) error {
	return enginehost.ValidateDeliveryPolicy(row)
}
