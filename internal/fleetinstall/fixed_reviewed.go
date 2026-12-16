package fleetinstall

import (
	"fmt"

	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// BindFixedReviewed binds the reviewed permission of one fixed final occurrence to this SiteWork. Ordinary work, with
// neither reviewed fact in the authenticated read, binds nothing and returns nil. Any reviewed fact is refused: the
// binding that checks it against the final fixed command is not implemented yet, so no permission is ever bound from a
// read. Site.Current carries a bound copy to Access.Reviewed once the binding exists.
func (s *SiteWork) BindFixedReviewed(read fleettransport.OwnerEvidence, _ DeploymentID) error {
	s.reviewed = nil
	if read.Reviewed == nil && read.ReviewedRevision == "" {
		return nil
	}
	return fmt.Errorf("%w: fixed reviewed binding is not implemented", fleettransport.ErrReviewedPermission)
}
