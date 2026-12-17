package enginehost

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/proof"
)

// observe rebuilds what the candidate observes of a managed projectExchange occurrence. It follows the same steps Resolve
// takes for a reviewed capture: the trusted origin, its mandatory profile for the approved argv, and the material resolveMaterial
// reads from the prepared workspace. Its inputs are the verified physical row, the actual launch and the trusted origin, never
// the selector. It reads the workspace the run prepared and never prepares one, so reopening starts nothing and writes no file.
// Ordinary resolution cannot supply these inputs: it reads the stored row, which exists only once the check starts.
func (p ReviewedProducer) observe(ctx context.Context, check *physicalCheck) (ReviewedSelector, error) {
	inv, in, err := p.occurrence(ctx, check)
	if err != nil {
		return ReviewedSelector{}, err
	}
	return reviewedObserved(inv, in, check.capture.row.Created)
}

// occurrence rebuilds the live occurrence of a managed check and the inputs its candidate observes. It is the same occurrence
// the candidate later reopens through Resolve, and it is built only from the reserved check, never from a caller's data.
// A reattached check recomputes its envelope, the reporter prefix over the approved argv, from its existing exchange directory,
// and only when its checkpoint names that directory. Before placement no directory exists and none is made here, so the
// occurrence is metadata only: its stable recipe and approved argv, with no envelope and never a launch.
func (p ReviewedProducer) occurrence(ctx context.Context, check *physicalCheck) (FleetInvocation, FleetInputs, error) {
	row := check.capture.row
	if row == nil || check.spec.exchange == nil {
		return FleetInvocation{}, FleetInputs{}, ErrReviewedAuthority
	}
	scope := check.work.Source.Inputs.Receiver.GetScope()
	captures := p.Physical.Captures
	field, err := recordHost(check.spec.AfterRelease, captures.controller)
	if err != nil {
		return FleetInvocation{}, FleetInputs{}, err
	}
	_, name, _, err := captures.captureOn(ctx, scope.GetChange(), field)
	if err != nil {
		return FleetInvocation{}, FleetInputs{}, err
	}
	trusted := &workAuthority{
		FleetInstallation: FleetInstallation{Hosts: captures.hosts, Controller: captures.controller},
		origins:           p.Origins,
	}
	origin, host, err := trusted.origin(ctx, name, row.Repository)
	if err != nil {
		return FleetInvocation{}, FleetInputs{}, err
	}
	if !origin.Authority.OriginPC {
		return FleetInvocation{}, FleetInputs{}, ErrFleetRoute
	}
	// The recipe is read before any placement, from the pinned base alone, so the producer and the check name one identity.
	recipe, err := check.spec.exchange.recipeLaunch(ctx, check.capture.host)
	if err != nil {
		return FleetInvocation{}, FleetInputs{}, err
	}
	inv := FleetInvocation{
		Kind:         grants.KindCapture,
		ID:           row.ID,
		Epic:         row.Epic,
		Host:         name,
		Repository:   row.Repository,
		Workspace:    check.dir,
		Revision:     row.Commit,
		Argv:         row.Argv,
		Launch:       row.Argv,
		Arrived:      row.Created,
		Limit:        time.Duration(row.Limit) * time.Second,
		Briefs:       row.Briefs,
		Material:     FleetMaterial{Files: row.Files},
		proofRequest: check.work.WardenRequest,
		proofWrapped: true,
		proofRecipe:  recipe,
	}
	switch {
	case len(check.spec.Prefix) > 0:
		// In-process: the run's own projectPrefix derived this envelope just now, exactly as invocation derives it for the gate.
		inv.proofLaunch = slices.Concat(check.spec.Prefix, inv.Argv)
		inv.Launch = inv.proofLaunch
	case check.exchangeDir != "":
		// Reattach: the checkpoint must name the exchange directory, and the envelope is recomputed from that directory exactly as
		// the placed check derives it. Nothing is written here.
		if check.saved.Initial == nil || check.saved.ExchangeDir != check.exchangeDir {
			return FleetInvocation{}, FleetInputs{}, ErrReviewedAuthority
		}
		var prefix []string
		prefix, err = check.spec.exchange.reporterPrefix(ctx, check.capture.host, check.exchangeDir)
		if err != nil {
			return FleetInvocation{}, FleetInputs{}, err
		}
		inv.proofLaunch = slices.Concat(prefix, inv.Argv)
		inv.Launch = inv.proofLaunch
	default:
		// Before placement no exchange directory exists and none is made. The reservation is metadata only.
		inv.proofMetadata = true
	}
	in := origin.inputs(row.Repository, row.Commit, fleet.Checkout{Host: name, Directory: check.dir})
	var out FleetProvenance
	err = resolveMaterial(ctx, host, origin, &in, &out, inv)
	if err != nil {
		return FleetInvocation{}, FleetInputs{}, err
	}
	return inv, in, nil
}

// reviewedWorkManifestDigest digests the ledger's execution identity with the actual manifest it resolved. Both are proof-only facts.
func reviewedWorkManifestDigest(work proof.RunWork) (string, error) {
	digest, err := proof.ManifestDigest(work.Source.Inputs.Actual)
	if err != nil {
		return "", fmt.Errorf("digest reviewed manifest: %w", err)
	}
	return signalIdentity("manifest", work.Source.Execution.GetManifestId(), digest), nil
}

// reviewedCapture is the capture ID the check runs under: proofCaptureID over the work resolve set up. A checkpointed first
// attempt replaces the work's attempt before setup, so the ID follows that attempt exactly as resolve does.
func reviewedCapture(auth proof.RunAuthority, check *physicalCheck) string {
	work := check.work
	if check.saved.Initial != nil {
		work.Attempt = check.saved.Initial
	}
	return proofCaptureID(auth, work)
}
