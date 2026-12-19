package store

import (
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/proof"
)

// OrdinaryMergePath groups the checks of one private release integrator step.
// Its step ID already distinguishes attempts and successive target movements.
// Keep the path stable if authority changes so an old check cannot silently
// become a request to run the same gate again.
func OrdinaryMergePath(step string) string { return "@ordinary-merge/" + step }

// IsOrdinaryMergeCheck distinguishes these checks when rebuilding a launch
// after restart. The interpreter still has to authenticate the entire request.
func IsOrdinaryMergeCheck(c NodeCheck) bool {
	return strings.HasPrefix(c.Path, "@ordinary-merge/")
}

// MatchesMergeGate compares the persisted invocation with the current request.
// Only a physical check in its own checkout can provide this evidence.
func (c NodeCheck) MatchesMergeGate(want NodeCheck) bool {
	return c.ID == want.ID && c.Epic == want.Epic && c.Path == want.Path && c.Revision == want.Revision &&
		c.Gate == want.Gate && c.Limit == want.Limit && slices.Equal(c.Argv, want.Argv) && slices.Equal(c.Needs, want.Needs) &&
		c.Step == "" && c.Sample == "" && !c.OnController
}

func (c NodeCheck) admittedEnd() bool {
	return c.State == NodeEnded && !c.Ended.IsZero() && c.NotRun == "" && c.Stopped == "" && c.Grant != "" &&
		c.Holder != ""
}

// MergeReceipt returns the one admitted result for want. A missing check may
// be requested only while the integrator's round is still unsettled.
func (f *EpicFlow) MergeReceipt(want NodeCheck) (NodeCheck, error) {
	var got NodeCheck
	for _, c := range f.Checks {
		if c.ID != want.ID && (c.Path != want.Path || c.Gate != want.Gate) {
			continue
		}
		if got.ID != "" || !c.MatchesMergeGate(want) {
			return NodeCheck{}, proof.ErrStale
		}
		got = c
	}
	switch {
	case got.ID == "":
		return NodeCheck{}, ErrNoNodeCheck
	case !got.admittedEnd():
		return NodeCheck{}, fmt.Errorf(
			"no completed admitted check %s (%s %s %s): %w",
			got.ID,
			got.State,
			got.NotRun,
			got.Stopped,
			proof.ErrUnavailable,
		)
	case got.TimedOut || got.Exit != 0:
		lines := slices.Clone(got.KeyLines)
		if tail := strings.TrimSpace(got.Stdout); tail != "" {
			lines = append(lines, "stdout tail:", tail)
		}
		if tail := strings.TrimSpace(got.Stderr); tail != "" {
			lines = append(lines, "stderr tail:", tail)
		}
		return NodeCheck{}, fmt.Errorf(
			"check %s exit %d, timed out %t: %w\n%s",
			got.ID,
			got.Exit,
			got.TimedOut,
			proof.ErrInvalid,
			strings.Join(lines, "\n"),
		)
	}
	return got, nil
}
