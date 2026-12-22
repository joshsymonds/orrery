package director

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// ChallengeCitations submits otherwise valid verdicts with one wrong input
// at a time. Both Changes shipped the same commit. No new proof is needed.
func ChallengeCitations(ctx context.Context, call Call, prior string) error {
	now, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	if prior == "" || now.snapshot == "" || prior == now.snapshot || now.state != store.PhaseVerifying {
		return errors.New("expected a new snapshot after the assessments")
	}
	first, err := passing(ctx, call, requirement)
	if err != nil {
		return err
	}
	second, err := passing(ctx, call, jointRequirement)
	if err != nil {
		return err
	}
	if len(first) < 2 || slices.Contains(first, second[0]) {
		return errors.New("expected independent measurements of both requirements")
	}
	for _, probe := range []struct {
		name, snapshot, reason string
		runs                   []string
	}{
		{"obsolete snapshot", prior, "delivered revisions or proof changed", first},
		{"other Change", now.snapshot, fmt.Sprintf(refusedCitation, second[0]), []string{second[0]}},
		{"duplicate", now.snapshot, fmt.Sprintf(refusedCitation, first[0]), append(slices.Clone(first), first[0])},
		{"incomplete", now.snapshot, "cite current supporting evidence from " + ChangeID, first[:1]},
	} {
		req := judgment(now, "Judge both releases together.", verdict{Requirement: requirement,
			Verdict: evidence.VerdictHolds, Runs: probe.runs, Reason: "The greeting passed."}, farewellHolds(second))
		req.Snapshot = probe.snapshot
		if refusalErr := refused(ctx, call, now, probe.name, probe.reason, req); refusalErr != nil {
			return refusalErr
		}
	}
	return nil
}
