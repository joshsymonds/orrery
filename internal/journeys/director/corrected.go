package director

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// CorrectiveChangeID is the Change the Director adds after rejecting the released pair. It takes over R2.
const CorrectiveChangeID = "greeting-5e11a2b/steady-goodbye"

// refusedSnapshot is the engine's refusal of a judgment on a combination that is no longer the delivered one.
const refusedSnapshot = "delivered revisions or proof changed"

// Judged is what one judgment decided on: the snapshot, and the runs cited for each Requirement.
type Judged struct {
	Snapshot            string
	Greeting, Farewells []string
}

func (j Judged) verdicts(farewell, reason string) []verdict {
	return []verdict{
		{Requirement: requirement, Verdict: evidence.VerdictHolds, Runs: j.Greeting,
			Reason: "TestGreeting passed at the greeting's released revision in each cited applicable run."},
		{Requirement: jointRequirement, Verdict: farewell, Runs: j.Farewells, Reason: reason},
	}
}

// readJudged gathers the current applicable proof of both Requirements at a shipped snapshot.
func readJudged(ctx context.Context, call Call) (summary, Judged, error) {
	current, err := readSummary(ctx, call)
	if err != nil {
		return summary{}, Judged{}, err
	}
	if current.state != store.PhaseVerifying || current.snapshot == "" {
		return summary{}, Judged{}, errors.New("director: the delivery is not verifying a shipped snapshot")
	}
	first, err := passing(ctx, call, requirement)
	if err != nil {
		return summary{}, Judged{}, err
	}
	second, err := passing(ctx, call, jointRequirement)
	if err != nil {
		return summary{}, Judged{}, err
	}
	return current, Judged{Snapshot: current.snapshot, Greeting: first, Farewells: second}, nil
}

// RejectFarewell records that the released pair does not fulfill the agreement, although every agreed test passed:
// found is what the Director observed the published program do. The greeting still holds.
func RejectFarewell(ctx context.Context, call Call, found string) (Judged, error) {
	current, seen, err := readJudged(ctx, call)
	if err != nil {
		return Judged{}, err
	}
	_, err = tool(ctx, call, "plan_decide", judgment(current,
		"The released pair does not fulfill the agreement. "+found, seen.verdicts(evidence.VerdictFails, found)...))
	return seen, err
}

// PlanCorrection answers the engine's wake about the open Contract. It reads the recorded failure, keeps both shipped
// Changes, moves R2 to a corrective Change and saves that Plan under the owner's existing agreement.
func PlanCorrection(ctx context.Context, call Call, repo, host string) error {
	current, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	claim, err := readClaim(ctx, call, jointRequirement)
	if err != nil {
		return err
	}
	if claim.GetVerdict().GetVerdict() != evidence.VerdictFails || claim.GetVerdict().GetReason() == "" {
		return errors.New("director: plan_get does not show why the farewell failed")
	}
	text, err := readPart(ctx, call, planGetArgs{Contract: ContractID, Part: "change", Key: JointChangeID})
	if err != nil {
		return err
	}
	shipped := new(orreryv1.DeliveryChange)
	if protojson.Unmarshal([]byte(text), shipped) != nil || shipped.GetId() != JointChangeID ||
		shipped.GetReleasedRevision() == "" {
		return errors.New("director: plan_get did not return the shipped farewell")
	}
	// The released farewell still contributes to R2. The correction answers for it.
	shipped.Owns, shipped.Contributes = nil, []string{jointRequirement}
	// The project checkout's main can still name the commit before the release. Pin the rejected release itself, so
	// the correction's proof policy and review start from what shipped.
	base := shipped.GetReleasedRevision()
	spec, err := protojson.Marshal(correctiveSpecification(repo, claim.GetVerdict().GetReason()))
	if err != nil {
		return fmt.Errorf("director: encode Change specification: %w", err)
	}
	const reason = "The released farewell repeats goodbye. Correct it in a new Change and keep what shipped."
	proposed, err := protojson.Marshal(&orreryv1.DeliveryPlan{
		Reason: reason,
		Changes: []*orreryv1.DeliveryChange{
			{Id: ChangeID},
			shipped,
			{
				Id: CorrectiveChangeID, Title: correctiveTitle, Repository: repo, Host: host, Base: base, Target: branch,
				Owns: []string{jointRequirement}, Specification: string(spec),
				Reason: "First safe use: once released, every farewell is the same; a revert on main undoes it.",
			},
		},
	})
	if err != nil {
		return fmt.Errorf("director: encode Plan: %w", err)
	}
	_, err = tool(ctx, call, "plan_decide", planDecideArgs{
		Contract: ContractID, Version: current.version, Plan: current.plan, PendingSeq: current.pendingSeq,
		Action: planAction, Proposed: proposed, Reason: reason,
	})
	return err
}

const correctiveTitle = "Farewell is the same every time"

func correctiveSpecification(repo, found string) *enginev1.EpicContract {
	c := specification(CorrectiveChangeID, repo)
	c.Title = correctiveTitle
	c.Intent = "The released farewell does not keep the agreement. " + found
	r := farewellRequirement()
	r.Item.Conclusion = "TestFarewell passes: repeated farewells append goodbye once to the current greeting"
	c.Requirements = []*enginev1.EpicRequirement{r}
	c.Approach = "Return greeting() + \", goodbye\" from " + farewellFile + " without keeping state between calls. " +
		"Make TestFarewell take leave twice and reproduce its failure on the released base."
	c.Exclusions = []string{"Only edit " + farewellFile + " and " + farewellTest + "."}
	return c
}

// JudgeUncorrected attempts to fulfill the agreement on the rejected pair's proof while the correction is unshipped.
func JudgeUncorrected(ctx context.Context, call Call, old Judged) error {
	current, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	return attempt(ctx, call, current, old, "uncorrected", refusedUnshipped)
}

// JudgeSuperseded attempts to fulfill the agreement on the corrected combination three times, each with one thing from
// the rejected one: its snapshot, the greeting's proof beside the farewell that has since changed, and the farewell's
// own proof. The engine must refuse each.
func JudgeSuperseded(ctx context.Context, call Call, old Judged) error {
	current, now, err := readJudged(ctx, call)
	if err != nil {
		return err
	}
	if old.Snapshot == now.Snapshot || shared(old.Greeting, now.Greeting) || shared(old.Farewells, now.Farewells) {
		return errors.New("director: the corrected combination reuses the rejected one's proof")
	}
	snapshot, greeting, farewell := now, now, now
	snapshot.Snapshot, greeting.Greeting, farewell.Farewells = old.Snapshot, old.Greeting, old.Farewells
	if err = attempt(ctx, call, current, snapshot, "old snapshot", refusedSnapshot); err != nil {
		return err
	}
	if err = attempt(ctx, call, current, greeting, "old greeting", fmt.Sprintf(refusedCitation, old.Greeting[0])); err != nil {
		return err
	}
	return attempt(ctx, call, current, farewell, "old farewell", fmt.Sprintf(refusedCitation, old.Farewells[0]))
}

func shared(a, b []string) bool {
	return len(a) == 0 || len(b) == 0 || slices.ContainsFunc(a, func(run string) bool { return slices.Contains(b, run) })
}

func attempt(ctx context.Context, call Call, current summary, on Judged, which, reason string) error {
	args := judgment(current, "The released greeting and farewell fulfill the agreement.",
		on.verdicts(evidence.VerdictHolds, "TestFarewell passed in each cited run.")...)
	args.Snapshot = on.Snapshot
	return refused(ctx, call, current, which, reason, args)
}
