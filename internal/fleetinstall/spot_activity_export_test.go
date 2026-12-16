package fleetinstall

import (
	"context"

	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// SyntheticSpotSite installs the destination Site that SpotRecord.localSite
// builds for claim, through the production localSite path. The claim is a
// test-supplied value, so Site checks against its intent are real checks.
// Verification always refuses, so only the claim's intent comparison can pass.
func SyntheticSpotSite(
	root string,
	binding fleettransport.SpotBinding,
	measured *MeasuredService,
	claim SpotClaim,
) (fleettransport.Authority, error) {
	record := SpotRecord{Binding: binding, Claim: &claim}
	local, err := record.localSite(LocalServices{Root: root}, measured, func(context.Context) (Runtime, error) {
		return Runtime{}, errSpot
	})
	if err != nil {
		return nil, err
	}
	return local.Site, nil
}
