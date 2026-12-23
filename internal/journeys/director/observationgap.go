package director

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/evidence"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// refusedUnsupported names the Change whose current evidence a holds verdict leaves out.
const refusedUnsupported = "cite current supporting evidence from " + JointChangeID + " or report undetermined"

// Citations are the applicable holding runs of each joint Requirement.
type Citations struct {
	Greeting, Farewell []string
}

// JudgeUnobserved attempts to fulfill the agreement while the farewell's observation of the delivered combination is
// missing. It cites reviewed, the farewell run its release review approved at the very commit that shipped. The
// engine must refuse it, because that run observed the candidate and not the delivery.
func JudgeUnobserved(ctx context.Context, call Call, reviewed string) (Citations, error) {
	current, err := readSummary(ctx, call)
	if err != nil {
		return Citations{}, err
	}
	var held Citations
	if held.Greeting, err = passing(ctx, call, requirement); err != nil {
		return Citations{}, err
	}
	farewell, err := readClaim(ctx, call, jointRequirement)
	if err != nil {
		return Citations{}, err
	}
	if reviewed == "" || slices.ContainsFunc(farewell.GetEvidence(), (*orreryv1.DeliveryProof).GetApplicable) {
		return Citations{}, errors.New("director: expected a reviewed farewell without a delivered observation")
	}
	return held, refused(ctx, call, current, "unobserved", fmt.Sprintf(refusedCitation, reviewed),
		combined(current, held.Greeting, []string{reviewed}))
}

// JudgeUncited attempts the same judgment once every observation holds, leaving out the recovered farewell run.
// The evidence exists. Only its citation is missing.
func JudgeUncited(ctx context.Context, call Call, recovered string) (Citations, error) {
	current, err := readSummary(ctx, call)
	if err != nil {
		return Citations{}, err
	}
	var held Citations
	if held.Greeting, err = passing(ctx, call, requirement); err != nil {
		return Citations{}, err
	}
	if held.Farewell, err = passing(ctx, call, jointRequirement); err != nil {
		return Citations{}, err
	}
	rest := slices.DeleteFunc(slices.Clone(held.Farewell), func(id string) bool { return id == recovered })
	if len(rest) != len(held.Farewell)-1 || len(rest) == 0 {
		return Citations{}, errors.New("director: expected the recovered run beside another farewell run")
	}
	return held, refused(ctx, call, current, "uncited", refusedUnsupported, combined(current, held.Greeting, rest))
}

func combined(current summary, greeting, farewell []string) planDecideArgs {
	return judgment(current, "Both Changes have shipped and every cited run passed.",
		verdict{
			Requirement: requirement, Verdict: evidence.VerdictHolds, Runs: greeting,
			Reason: "TestGreeting passed at the delivered revision in each cited run.",
		},
		farewellHolds(farewell))
}
