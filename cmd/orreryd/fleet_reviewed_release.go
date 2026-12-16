package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/enginehost"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// reviewedRelease maps the reviewed roles of a project-source origin onto origin. A project rule maps only when the verified
// installed release at commit grants the identical transfer, reviewed roles included, and the rule names that transfer's
// own profile, argv and report. The working tree grants nothing alone. Without authority origin keeps a nil mapping. An
// installed project keeps its own verified path, and ceiling is read only when a rule declares reviewed roles.
func reviewedRelease(
	ctx context.Context,
	project fi.Project,
	commit string,
	ceiling func(context.Context, string) ([]fi.TransferRule, error),
	origin *enginehost.FleetOrigin,
) error {
	if project.Source != fv.FleetSource_FLEET_SOURCE_PROJECT || project.Release.Commit != "" || ceiling == nil ||
		!declaresReviewed(project.Rules) {
		return nil
	}
	granted, err := ceiling(ctx, commit)
	if err != nil {
		return fmt.Errorf("installed reviewed release: %w", err)
	}
	var rules []fi.Rule
	for _, rule := range project.Rules {
		if rule.Transfer != nil && rule.Transfer.Reviewed != nil && transferAgrees(rule) &&
			slices.ContainsFunc(granted, func(g fi.TransferRule) bool { return sameTransfer(g, *rule.Transfer) }) {
			rules = append(rules, rule)
		}
	}
	if len(rules) == 0 {
		return nil
	}
	outputs, err := reviewedOutputs(rules)
	if err != nil {
		return err
	}
	origin.ReviewedOutputs = outputs
	return nil
}

// transferAgrees reports whether a rule's transfer names the rule's own profile, argv and report. The reviewed mapping is
// keyed by the rule's profile, so only an agreeing transfer may speak for that profile.
func transferAgrees(rule fi.Rule) bool {
	return rule.Transfer != nil && rule.Transfer.Profile == rule.Profile &&
		slices.Equal(rule.Transfer.Argv, rule.Argv) && rule.Transfer.Report == rule.Report
}

func declaresReviewed(rules []fi.Rule) bool {
	return slices.ContainsFunc(rules, func(rule fi.Rule) bool {
		return rule.Transfer != nil && rule.Transfer.Reviewed != nil
	})
}

// sameTransfer compares the canonical encodings, which the release signs. Every field, including the reviewed roles,
// takes part, so a grant for one selection or role layout never covers another.
func sameTransfer(a, b fi.TransferRule) bool {
	x, errA := a.MarshalJSON()
	y, errB := b.MarshalJSON()
	return errA == nil && errB == nil && bytes.Equal(x, y)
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
