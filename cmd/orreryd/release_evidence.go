package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Only merge gate lookup and a private discovery pass may read the pinned
// objects here. Neither the stage identity nor execution placement changes.
func (p *productionStages) releaseReadHosts(member string, controller bool) (hostexec.Hosts, error) {
	if !controller {
		return p.hosts, nil
	}
	// The daemon configures contracts and the release runner with the
	// same controller name. Never take a replacement host from the request.
	if p.host == nil || p.host.contracts == nil || p.host.contracts.Host == "" || p.hosts == nil {
		return nil, proof.ErrUnavailable
	}
	host, err := p.hosts.Host(p.host.contracts.Host)
	if err != nil {
		return nil, fmt.Errorf("controller release checkout: %w", err)
	}
	return hostexec.Map{member: host}, nil
}

// ReleaseEvidence retains each verdict's original receiver. Discovery belongs
// to this inspection only. A later launch must measure its inputs again.
func (p *productionStages) ReleaseEvidence(
	ctx context.Context, plan interpret.ReleasePlan, key proof.StageKey, due []string, drive bool,
) (map[string]proof.StageProgress, error) {
	out := make(map[string]proof.StageProgress)
	auth := plan.Authority
	auth.Access.Stage = key
	sources, err := p.st.ReleaseSources(ctx, auth, key)
	if err != nil {
		return nil, fmt.Errorf("read earlier release proof: %w", err)
	}
	if len(sources) == 0 {
		return out, nil
	}
	var discovery proof.StageDiscovery
	if plan.ReadOnController {
		hosts, hostErr := p.releaseReadHosts(plan.Spec.Host, true)
		if hostErr != nil {
			return nil, hostErr
		}
		discovery = p.newInventory(hosts)
	} else {
		discovery = p.driver.NewInventory()
	}
	for _, source := range sources {
		row, in := source.Progress, source.Inputs
		if !slices.Contains(due, row.Obligation) || len(proof.InputGaps(in.Requested)) != 0 {
			continue
		}
		live, readErr := discovery.DiscoverStage(ctx, auth, key, in)
		if readErr != nil {
			if failure := releaseProbeFailure(ctx, row.Obligation, readErr, drive); failure != nil {
				return nil, failure
			}
			continue
		}
		if mismatch := checkReleaseInputs(row.Obligation, in, live); mismatch == nil {
			out[row.Obligation] = row
		} else if !drive {
			return nil, mismatch
		}
	}
	return out, nil
}

// A failed probe supplies no credit. Only the decision pass can obtain
// new proof. Preserve cancellation, ownership and integrity failures.
func releaseProbeFailure(ctx context.Context, obligation string, readErr error, drive bool) error {
	if ctx.Err() != nil || errors.Is(readErr, proof.ErrForbidden) ||
		errors.Is(readErr, proof.ErrStale) || errors.Is(readErr, proof.ErrIntegrity) {
		return fmt.Errorf("recheck release inputs for %s: %w", obligation, readErr)
	}
	if drive {
		return nil
	}
	return fmt.Errorf("could not measure release inputs for %s (%w): %w", obligation, proof.ErrStale, readErr)
}

func checkReleaseInputs(id string, in proof.InputRequest, live proof.ResolvedInputs) error {
	if len(live.Unknowns) != 0 {
		return fmt.Errorf("could not measure release inputs for %s (%w): %s",
			id, proof.ErrStale, strings.Join(live.Unknowns, ", "))
	}
	if !proto.Equal(live.Receiver, in.Receiver) || !proto.Equal(live.Actual, in.Requested) {
		return fmt.Errorf("measured release inputs differ for %s: %w", id, proof.ErrStale)
	}
	return nil
}
