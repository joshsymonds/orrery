package delivery

import (
	"context"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A plan's first marker identifies the comparison used for Reviewer diffs.
// Older plans start with a quoted path and retain their agreed comparison.
const reviewBaseMarker = "Review diff base "

func (s *state) reviewBase(ctx context.Context, r *v1.Review) (string, error) {
	k := s.candidate(r.Candidate)
	agreed, repo := k.Submission.Base, s.agreement().Repository
	for _, plan := range []*v1.ReviewPlan{r.Plan, r.Delta} {
		if plan == nil {
			continue
		}
		line, _, _ := strings.Cut(plan.Markers, "\n")
		base, ok := strings.CutPrefix(line, reviewBaseMarker)
		if !ok {
			return agreed, nil
		}
		if valid, err := exactAncestor(ctx, repo, base, agreed); err != nil || !valid {
			return "", fmt.Errorf("invalid Review base %q", base)
		}
		if valid, err := exactAncestor(ctx, repo, k.Revision, base); err != nil || !valid || base == k.Revision {
			return "", fmt.Errorf("unavailable Review base %q", base)
		}
		return base, nil
	}
	if r.Stage != planning || agreed == "" {
		return agreed, nil
	}
	return s.mergedReviewBase(ctx, k), nil
}

func (s *state) mergedReviewBase(ctx context.Context, k *v1.Candidate) string {
	agreed, repo := k.Submission.Base, s.agreement().Repository
	policy, err := loadPolicy(ctx, repo, agreed)
	if err != nil {
		return agreed
	}
	branch := "refs/heads/main"
	if policy != nil && policy.Base != "" {
		branch = policy.Base
	}
	inputs := make([]string, 0, len(k.Constituents)+len(k.Sources))
	for id, rev := range k.Constituents {
		if id != k.Assembler {
			inputs = append(inputs, rev)
		}
	}
	for _, source := range k.Sources {
		inputs = append(inputs, source.Revision)
	}
	return workspace.MergedBase(ctx, repo, branch, agreed, k.Revision, inputs)
}

func markReviewBase(plan *v1.ReviewPlan, agreed, base string) {
	if base != agreed {
		plan.Markers = reviewBaseMarker + base + "\n" + plan.Markers
	}
}
