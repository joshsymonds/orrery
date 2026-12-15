//go:build proofreplay

package interpret

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// ReplaySelection exposes the production release decision to the opt-in
// private-origin fixture before its controlled integrator commits the merge.
func (r *Runner) ReplaySelection(ctx context.Context, epic store.ChangeRow) (kinds.ReleaseResult, error) {
	return r.decideRelease(ctx, epic)
}

// ReplayPublication uses the same proof and live-input check as the release
// step, with drive false at the final launch check.
func (r *Runner) ReplayPublication(
	ctx context.Context,
	id string,
	run store.NodeRun,
	position int64,
	head, branch string,
	drive bool,
) (string, error) {
	policy, err := r.store.ReleasePolicy(ctx, id)
	if err != nil {
		return "", fmt.Errorf("replay release policy: %w", err)
	}
	return r.proveRelease(ctx, id, run, position, head, branch, policy, drive)
}

// ReplayComposition returns the recorded report for the requested composition.
func (r *Runner) ReplayComposition(
	ctx context.Context,
	epic store.ChangeRow,
	run store.NodeRun,
	stage, head string,
	task, round int64,
) (string, bool, error) {
	report, err := r.compositionProof(
		ctx,
		epic,
		Action{Path: run.Path, Run: run},
		compositionTarget{stage: stage, commit: head, task: task, round: round},
	)
	return report.text, !report.failed && !report.waiting, err
}

// ReplayPush starts the configured first release step using its durable work ID.
func (r *Runner) ReplayPush(ctx context.Context, flow store.EpicFlow, run store.NodeRun, head string) error {
	id := store.ReleaseStepRunID(run, flow.Releases, 1, 0)
	act := Action{Path: run.Path, Run: run, Items: []string{"", head}, IDs: []string{id}}
	return r.startKindStep(ctx, flow.Epic, act, 1, flow.Epic.ReleaseSteps[0], r.now())
}

// ReplayLaunch revalidates the exact check received at the holder boundary.
func (r *Runner) ReplayLaunch(ctx context.Context, check store.NodeCheck) (string, error) {
	return r.releaseLaunch(ctx, check)
}

// ReplayLanding executes the production after-release barrier and ending.
func (r *Runner) ReplayLanding(ctx context.Context, epic store.ChangeRow, run store.NodeRun) error {
	return r.endEpic(ctx, epic, Action{Path: run.Path, Run: run, Outcome: phaseReleased, Output: "shipped"}, r.now())
}
