package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/proof"
)

// ReleaseEvidence retains each verdict's original receiver. Discovery belongs
// to this inspection only. A later launch must measure its inputs again.
func (p *productionStages) ReleaseEvidence(
	ctx context.Context, auth proof.RunAuthority, key proof.StageKey, due []string, drive bool,
) (map[string]proof.StageProgress, error) {
	out := make(map[string]proof.StageProgress)
	auth.Access.Stage = key
	sources, err := p.st.ReleaseSources(ctx, auth, key)
	if err != nil {
		return nil, fmt.Errorf("read earlier release proof: %w", err)
	}
	discovery := p.driver.NewInventory()
	for _, source := range sources {
		row, in := source.Progress, source.Inputs
		if !slices.Contains(due, row.Obligation) || len(proof.InputGaps(in.Requested)) != 0 {
			continue
		}
		live, readErr := discovery.DiscoverStage(ctx, auth, key, in)
		if readErr != nil {
			// A failed probe supplies no credit. Only the decision pass can
			// obtain a new proof. Preserve ownership and integrity failures.
			if ctx.Err() != nil || errors.Is(readErr, proof.ErrForbidden) ||
				errors.Is(readErr, proof.ErrStale) || errors.Is(readErr, proof.ErrIntegrity) {
				return nil, fmt.Errorf("recheck release inputs for %s: %w", row.Obligation, readErr)
			}
			if drive {
				continue
			}
			return nil, fmt.Errorf("could not measure release inputs for %s (%w): %w",
				row.Obligation, proof.ErrStale, readErr)
		}
		if mismatch := checkReleaseInputs(row.Obligation, in, live); mismatch == nil {
			out[row.Obligation] = row
		} else if !drive {
			return nil, mismatch
		}
	}
	return out, nil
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
