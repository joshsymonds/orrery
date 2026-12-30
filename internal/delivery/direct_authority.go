package delivery

import (
	"context"
	"slices"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// A staged request can spend time waiting for resume or recovery. Check
// revocations before accepting it, without changing any accepted execution.
func (c *Controller) dispatchAuthority(ctx context.Context, s *state, a *v1.CommandAttempt) error {
	if deliveryAttempt(a) {
		return c.authorizeDelivery(ctx, s, a, "")
	}
	switch a.Origin {
	case workspaceCapture, baseCapture, acceptedCapture, prepareRole:
	default:
		return nil
	}
	if a.Schedule != nil || a.Manifest.GetEnvironment() == "" {
		return nil
	}
	// An existing workspace can still name the inputs it started under.
	// Keep those for public local commands. A superseded profile cannot
	// send its old private inputs or grant access to a different host.
	var p profile
	if readPrivate(profilePath(c.root, a.Manifest.Environment), &p) != nil || p.Public == nil {
		return stale("restore the approved environment before dispatch")
	}
	if len(p.Files)+len(p.Values) != 0 && !c.currentBindings(p.Public) {
		return stale("private inputs changed; start from the current environment")
	}
	if a.Host != "" && a.Host != c.placementHost(s) {
		var current v1.ProjectEnvironment
		if readPrivate(profilePath(c.root, p.Source), &current) != nil ||
			!slices.Contains(current.GetRecipe().GetCommandHosts(), a.Host) {
			return denied("direct command host is no longer approved")
		}
	}
	return nil
}
