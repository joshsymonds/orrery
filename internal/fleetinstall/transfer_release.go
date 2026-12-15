package fleetinstall

import (
	"context"
	"slices"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// ReleasedTransfer reopens the accepted release for one requested selection.
// Its result is a ceiling only. Job, site and grant checks remain independent.
func (r RuntimeReader) ReleasedTransfer(
	ctx context.Context, id DeploymentID, pins *fv.FleetPins, argv []string, report string, out fleet.Outputs,
) (TransferRule, error) {
	tools, err := r.ReleasedTools(ctx, id.Commit, pins)
	if err != nil {
		return TransferRule{}, err
	}
	return tools.restrictedRule(id, pins, argv, report, out)
}

func (m ToolManifest) restrictedRule(
	id DeploymentID, pins *fv.FleetPins, argv []string, report string, out fleet.Outputs,
) (TransferRule, error) {
	rule, err := m.SelectTransfer(pins, argv, report)
	if err != nil {
		return TransferRule{}, err
	}
	release := m.transferRelease
	if release.commit != id.Commit || release.descriptor != id.DescriptorSHA256 ||
		!withinOutputs(out, rule.Outputs) || !allows(out.Return, out.Dump) ||
		(report != "" && !slices.Contains(out.Paths, report)) {
		return TransferRule{}, ErrApprovalStale
	}
	return rule, nil
}
