package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// leaveRefused returns the refusal of a leave request for reason, which matches ErrLeaveRefused.
func leaveRefused(reason string) error {
	return fmt.Errorf("%w: %s", ErrLeaveRefused, reason)
}

// Leave leaves the briefs, the captured runs by id, unattached for the caller session, for reason, and returns the runs
// it left, as stored. Each ends not captured with the reason "left by evidence gatherer <caller>: <reason>", and the
// caller is marked as having made progress, so the briefs it still holds go back to waiting when it ends. A refused
// request matches ErrLeaveRefused and leaves nothing: no brief named, a reason that is empty or blank, briefs of more
// than one epic, a caller that is not the running gatherer of their epic, or a brief the store refuses, held by another
// step or answered by a queued or running capture.
func (e *Evidence) Leave(ctx context.Context, caller, reason string, briefs []string) ([]store.EvidenceRun, error) {
	defer e.calls.enter()()
	if e.briefs == nil {
		return nil, fmt.Errorf("leave evidence: no briefs store: %w", errors.ErrUnsupported)
	}
	if len(briefs) == 0 {
		return nil, leaveRefused("briefs: none named")
	}
	if strings.TrimSpace(reason) == "" {
		return nil, leaveRefused("reason: empty")
	}
	epic, err := e.leaveEpic(ctx, briefs)
	if err != nil {
		return nil, err
	}
	left, err := e.briefs.LeaveEvidenceBriefs(ctx, epic, caller, reason, briefs, e.now())
	switch {
	case errors.Is(err, store.ErrGathererNotRunning),
		errors.Is(err, store.ErrEvidenceState),
		errors.Is(err, store.ErrNoEvidenceRun):
		return nil, leaveRefused(err.Error())
	case err != nil:
		return nil, fmt.Errorf("leave evidence of epic %s: %w", epic, err)
	}
	return left, nil
}

// leaveEpic returns the epic the briefs belong to. A brief that names no stored run, and briefs of more than one epic,
// are refused.
func (e *Evidence) leaveEpic(ctx context.Context, briefs []string) (string, error) {
	var epic string
	for i, id := range briefs {
		run, err := e.store.EvidenceRun(ctx, id)
		if errors.Is(err, store.ErrNoEvidenceRun) {
			return "", leaveRefused(fmt.Sprintf("brief %s is no stored run", id))
		}
		if err != nil {
			return "", fmt.Errorf("leave evidence: brief %s: %w", id, err)
		}
		if i == 0 {
			epic = run.Epic
		}
		if run.Epic != epic {
			return "", leaveRefused(fmt.Sprintf("brief %s belongs to epic %s, not %s", id, run.Epic, epic))
		}
	}
	return epic, nil
}
