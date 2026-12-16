package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// reviewedRelease maps the reviewed roles of a project-source origin. A project rule maps only when the verified installed
// release at commit grants the identical transfer, reviewed roles included. The working tree grants nothing alone. An
// installed project keeps its own verified path, and ceiling is read only when a rule declares reviewed roles.
func reviewedRelease(
	ctx context.Context,
	project fi.Project,
	commit string,
	ceiling func(context.Context, string) ([]fi.TransferRule, error),
) (map[string][]ft.ReviewedOutput, error) {
	if project.Source != fv.FleetSource_FLEET_SOURCE_PROJECT || project.Release.Commit != "" || ceiling == nil ||
		!declaresReviewed(project.Rules) {
		return nil, nil
	}
	granted, err := ceiling(ctx, commit)
	if err != nil {
		return nil, fmt.Errorf("installed reviewed release: %w", err)
	}
	var rules []fi.Rule
	for _, rule := range project.Rules {
		if rule.Transfer != nil && rule.Transfer.Reviewed != nil &&
			slices.ContainsFunc(granted, func(g fi.TransferRule) bool { return sameTransfer(g, *rule.Transfer) }) {
			rules = append(rules, rule)
		}
	}
	if len(rules) == 0 {
		return nil, nil
	}
	return reviewedOutputs(rules)
}

func declaresReviewed(rules []fi.Rule) bool {
	return slices.ContainsFunc(rules, func(rule fi.Rule) bool {
		return rule.Transfer != nil && rule.Transfer.Reviewed != nil
	})
}

// sameTransfer compares the canonical encodings, which the release signs. Every field, including the reviewed roles,
// takes part, so a grant for one selection or role layout never covers another.
func sameTransfer(a, b fi.TransferRule) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(x) == string(y)
}

// installedTransfers reads the transfer rules the verified installed release at commit grants, through the same service
// defaults and release tools the deployment publishes from. The reader must be the generation's validated reader.
func installedTransfers(ctx context.Context, reader fi.RuntimeReader, commit string) ([]fi.TransferRule, error) {
	release, err := reader.Release(ctx)
	if err != nil || release.Commit != commit {
		return nil, errors.New("verified installed release changed")
	}
	restrictions, err := reader.ServiceDefaults(ctx, release)
	if err != nil {
		return nil, fmt.Errorf("service restrictions: %w", err)
	}
	if _, err = deploymentTools(ctx, reader, release, &restrictions); err != nil {
		return nil, err
	}
	return restrictions.Transfers, nil
}

// transfers is the production ceiling: the generation's validated runtime reader, so it never reads an unvalidated release.
func (p *productionReaders) transfers(ctx context.Context, commit string) ([]fi.TransferRule, error) {
	return installedTransfers(ctx, p.runtime, commit)
}
