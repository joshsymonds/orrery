package delivery

import (
	"cmp"
	"context"
	"slices"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// A staged request can spend time waiting for resume or recovery. Check
// revocations before accepting it, without changing any accepted execution.
func (c *Controller) dispatchAuthority(ctx context.Context, s *state, a *v1.CommandAttempt) *receipt {
	switch a.Origin {
	case deliveryRead, deliveryCommand:
		if err := c.authorizeDelivery(ctx, s, a, ""); err != nil {
			return lostReceipt("Dispatch withheld. " + err.Error())
		}
	case workspaceCapture, baseCapture, acceptedCapture, prepareRole, candidateCapture, priorCapture:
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
	if p.private() {
		if !c.currentBindings(p.Public) {
			return lostReceipt("Dispatch withheld. Private inputs changed. Start from the current environment.")
		}
		if err := c.checkPrivateHost(ctx, projectOf(p.Public), cmp.Or(a.Host, c.host)); err != nil {
			return lostReceipt("Dispatch withheld. " + err.Error())
		}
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
	if j.Attempt.Origin == operationOrigin {
		return c.operationRefusal(ctx, j), nil
	}
	if j.Source != nil || j.Design == "" {
		return nil, nil //nolint:nilnil // No additional direct grant to check.
	}
	s, err := c.load(ctx, j.Design)
	if err != nil {
		return nil, err
	}
	return c.dispatchAuthority(ctx, s, j.Attempt), nil
}

// Guarded operations carry a frozen binding instead of a Design command grant.
func (c *Controller) operationRefusal(ctx context.Context, j *job) *receipt {
	if _, err := c.nodeProfile(ctx, j); err != nil {
		return lostReceipt("Dispatch withheld. " + err.Error())
	}
	return nil
}
