package interpret

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/compose"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// repro starts the reproduction each item of an integrate run's action names: a Requirement's test, or a supplementary
// test of an assigned task (kinds.ReproductionItem). A reproduction is the epic's base with the test files of that item
// taken from the run's candidate, pinned under the repro ref of its work. The item's capture runs at that overlay as a
// check under the work id, so its exit is what red is compared with.
func (r *Runner) repro(ctx context.Context, epic store.ChangeRow, act Action) error {
	if r.checks == nil {
		return missingService("checks")
	}
	host, hostErr := r.hostOf(epic)
	if hostErr != nil {
		return hostErr
	}
	for i, id := range act.IDs {
		item, err := kinds.ReproductionItem(epic, act.Items[i])
		if err != nil {
			return fmt.Errorf("find the test of reproduction %s: %w", id, err)
		}
		ref := fmt.Sprintf("refs/orrery/%s/repro/%s", build.Slug(epic.ID), id)
		overlay, err := compose.Overlay(
			ctx, host, epic.Repository, epic.Base, act.Run.Revision, item.Tests, ref,
		)
		if err != nil {
			return fmt.Errorf("make reproduction of %s: %w", act.Items[i], err)
		}
		check := store.NodeCheck{
			ID: id, Epic: epic.ID, Path: act.Path, Revision: overlay, Argv: item.Capture, Limit: item.Limit,
		}
		if _, err = r.checks.Run(ctx, check); err != nil {
			return fmt.Errorf("run reproduction of %s: %w", act.Items[i], err)
		}
	}
	return nil
}
