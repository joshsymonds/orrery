package fleettransport

import "google.golang.org/protobuf/proto"

// admittedReviewed is the destination owner's reviewed gate for one frame. With
// no approved binding in the Site's current policy, the work is ordinary and
// must carry no descriptor, permission or binding at all. With a binding, the
// Site's current permission must equal the one the Site answered with, and the
// transferred manifest must reproduce that binding exactly: its descriptor,
// its source tree (attached from the transferred code), the grant request, the
// fence's attempt and the permission's transfer commitment.
func admittedReviewed(in Intent, access Access) bool {
	manifest, policy := in.Plan.Manifest, access.Policy
	if manifest == nil {
		return false
	}
	if policy.Reviewed == nil {
		if access.Reviewed != nil {
			// Without a preloaded binding only the released pre-install approval admits.
			_, ok := preinstallApproval(in, access)
			return ok
		}
		return authorizeReviewed(in.Plan, policy) == nil
	}
	permission := policy.ReviewedPermission
	if access.Reviewed == nil || permission == nil || *access.Reviewed != *permission {
		return false
	}
	if authorizeReviewed(in.Plan, policy) != nil ||
		policy.Reviewed.Authorize(in.Grant, in.Plan.Fence, access.Reviewed) != nil {
		return false
	}
	// The descriptor must be the one this binding derives from the transferred tree.
	derived := proto.CloneOf(manifest)
	derived.Reviewed = nil
	return attachReviewed(derived, policy.Reviewed) == nil && proto.Equal(derived.Reviewed, manifest.GetReviewed())
}
