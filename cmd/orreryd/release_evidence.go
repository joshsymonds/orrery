package main

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/proof"
)

// ReleaseEvidence retains each verdict's original receiver. Discovery belongs
// to this inspection only. A later launch must measure its inputs again.
func (p *productionStages) ReleaseEvidence(
	ctx context.Context, auth proof.RunAuthority, key proof.StageKey, due []string,
) (map[string]proof.StageProgress, error) {
	out := make(map[string]proof.StageProgress)
	auth.Access.Stage = key
	sources, err := p.st.ReleaseSources(ctx, auth, key)
	if err != nil {
		return nil, fmt.Errorf("read earlier release proof: %w", err)
	}
	var discovery proof.StageDiscovery = p.driver.StageService
	if p.driver.Inventory != nil {
		discovery = p.driver.Inventory()
	}
	for _, source := range sources {
		row, in := source.Progress, source.Inputs
		if !slices.Contains(due, row.Obligation) || len(proof.InputGaps(in.Requested)) != 0 {
			continue
		}
		live, readErr := discovery.DiscoverStage(ctx, auth, key, in)
		if readErr != nil {
			return nil, fmt.Errorf("recheck release inputs for %s: %w", row.Obligation, readErr)
		}
		if len(live.Unknowns) == 0 && proto.Equal(live.Receiver, in.Receiver) &&
			proto.Equal(live.Actual, in.Requested) {
			out[row.Obligation] = row
		}
	}
	return out, nil
}
