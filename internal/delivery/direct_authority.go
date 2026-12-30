package delivery

import (
	"context"
	"slices"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// A staged request can spend time waiting for resume or recovery. Check
// revocations before accepting it, without changing any accepted execution.
func (c *Controller) dispatchAuthority(ctx context.Context, s *state, a *v1.CommandAttempt) *receipt {
	if deliveryAttempt(a) {
		if err := c.authorizeDelivery(ctx, s, a, ""); err != nil {
			return lostReceipt("Dispatch withheld. " + err.Error())
		}
		return nil
	}
	switch a.Origin {
	case workspaceCapture, baseCapture, acceptedCapture, prepareRole:
	default:
		return nil
	}
	version := a.Manifest.GetEnvironment()
	if a.Schedule != nil || version == "" {
		return nil
	}
	// An existing workspace can still name the inputs it started under.
	// Keep those for public local commands. A superseded profile cannot
	// send its old private inputs or grant access to a different host.
	var p profile
	if readPrivate(profilePath(c.root, version), &p) != nil || p.Public.GetVersion() != version {
		r := lostReceipt("")
		r.missingBinding(version)
		r.Limit = r.Missing
		return r
	}
	if len(p.Files)+len(p.Values) != 0 && !c.currentBindings(p.Public) {
		return lostReceipt("Dispatch withheld. Private inputs changed. Start from the current environment.")
	}
	if a.Host != "" && a.Host != c.placementHost(s) {
		var current v1.ProjectEnvironment
		if readPrivate(profilePath(c.root, p.Source), &current) != nil ||
			!slices.Contains(current.GetRecipe().GetCommandHosts(), a.Host) {
			return lostReceipt("Dispatch withheld. The direct command host is no longer approved.")
		}
	}
	return nil
}

// Controller acceptance precedes remote contact. Recheck before copying the
// workspace, sending bindings and starting a staged job, even on reconnect.
// Scheduled transfers have their own grant and reservation fences.
func (c *Controller) transferAuthority(ctx context.Context, j *job) (*receipt, error) {
	if j.Source != nil || j.Design == "" {
		return nil, nil
	}
	s, err := c.load(ctx, j.Design)
	if err != nil {
		return nil, err
	}
	return c.dispatchAuthority(ctx, s, j.Attempt), nil
}
