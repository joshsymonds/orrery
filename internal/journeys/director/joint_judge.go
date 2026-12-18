package director

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/evidence"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The engine's refusals of a judgment, as plan_decide words them (internal/store/deliveryproof_judgment.go).
const (
	refusedUnshipped = "judge an unreviewed snapshot after all changes have shipped"
	refusedOmitted   = "give one verdict for each requirement in the agreement"
	// refusedCitation is followed by a quoted run.
	refusedCitation = "run %q is repeated or inapplicable"
)

// The joint judgments below attempt plan_decide judgments the engine must refuse. Each is given a call that, when a
// command fails, returns what it wrote on standard error as its output: /bin/orrery tool writes the engine's refusal
// there. A refusal counts only when the reply names the expected reason and the delivery reads as it did before;
// anything else, including a recorded judgment, is an error. No error repeats the reply.

// JudgePartial attempts, while only the greeting Change has shipped, to judge the agreement by that Change alone: R1
// on its applicable holding proof, R2 left out. The engine must refuse because not every Change has shipped.
func JudgePartial(ctx context.Context, call Call) error {
	current, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	claim, err := readClaim(ctx, call, requirement)
	if err != nil {
		return err
	}
	v := verdict{Requirement: requirement, Verdict: evidence.VerdictUndetermined,
		Reason: "No applicable proof of the greeting has been gathered at a delivered revision yet."}
	if runs := holding(claim); len(runs) > 0 {
		v = verdict{Requirement: requirement, Verdict: evidence.VerdictHolds, Runs: runs,
			Reason: "TestGreeting passed at the greeting's released revision."}
	}
	return refused(ctx, call, current, "partial", refusedUnshipped, judgment(current,
		"The greeting has shipped and fulfills its part of the agreement.", v))
}

// JudgeStale attempts the combined judgment citing for R1 a proof of an earlier candidate instead of the released one.
// The engine must refuse the citation.
func JudgeStale(ctx context.Context, call Call) error {
	current, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	first, err := readClaim(ctx, call, requirement)
	if err != nil {
		return err
	}
	stale, err := superseded(first)
	if err != nil {
		return err
	}
	second, err := passing(ctx, call, jointRequirement)
	if err != nil {
		return err
	}
	return refused(ctx, call, current, "stale", fmt.Sprintf(refusedCitation, stale), judgment(current,
		"Both Changes have shipped; the greeting passed on an earlier candidate.",
		verdict{Requirement: requirement, Verdict: evidence.VerdictHolds, Runs: []string{stale},
			Reason: "TestGreeting passed on an earlier candidate of the greeting."},
		farewellHolds(second)))
}

// JudgeWithoutEarlier attempts the combined judgment on the farewell's R2 alone, dropping the greeting Change's
// retained R1. The engine must refuse a judgment that leaves out a requirement.
func JudgeWithoutEarlier(ctx context.Context, call Call) error {
	current, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	second, err := passing(ctx, call, jointRequirement)
	if err != nil {
		return err
	}
	return refused(ctx, call, current, "earlier", refusedOmitted, judgment(current,
		"The farewell shipped last and fulfills the agreement.", farewellHolds(second)))
}

// JudgeJoint records that the combined result fulfills the agreement when the delivery is verifying a shipped snapshot
// of both Requirements and applicable proof at the delivered revisions shows each holds and none shows it fails.
// Otherwise it records nothing and returns an error.
func JudgeJoint(ctx context.Context, call Call) error {
	current, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	if current.state != store.PhaseVerifying || current.snapshot == "" {
		return errors.New("director: the delivery is not verifying a shipped snapshot")
	}
	const jointRequirements = 2
	if current.requirements != jointRequirements {
		return fmt.Errorf("director: delivery has %d Requirements, want %s and %s", current.requirements, requirement,
			jointRequirement)
	}
	first, err := passing(ctx, call, requirement)
	if err != nil {
		return err
	}
	second, err := passing(ctx, call, jointRequirement)
	if err != nil {
		return err
	}
	_, err = tool(ctx, call, "plan_decide", judgment(current,
		"The released greeting and farewell together fulfill the agreement at their delivered revisions.",
		verdict{Requirement: requirement, Verdict: evidence.VerdictHolds, Runs: first,
			Reason: "TestGreeting passed at the greeting's released revision in each cited applicable run."},
		farewellHolds(second)))
	return err
}

func farewellHolds(runs []string) verdict {
	return verdict{Requirement: jointRequirement, Verdict: evidence.VerdictHolds, Runs: runs,
		Reason: "TestFarewell passed at the farewell's released revision in each cited applicable run."}
}

// judgment is a judge decision on the delivery current reads.
func judgment(current summary, reason string, verdicts ...verdict) planDecideArgs {
	return planDecideArgs{
		Contract: ContractID, Version: current.version, Plan: current.plan, PendingSeq: current.pendingSeq,
		Action: judgeAction, Snapshot: current.snapshot, Reason: reason, Verdicts: verdicts,
	}
}

// refused runs the judge decision args, which the engine must refuse for reason, the delivery having read as before.
func refused(ctx context.Context, call Call, before summary, which, reason string, args planDecideArgs) error {
	input, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("director: encode the %s judgment: %w", which, err)
	}
	if err = ctx.Err(); err != nil {
		return fmt.Errorf("director: %s judgment: %w", which, err)
	}
	out, callErr := call(input, orreryBin, "tool", "plan_decide")
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("director: %s judgment: %w", which, ctx.Err())
	case callErr == nil:
		return fmt.Errorf("director: the engine recorded the %s judgment", which)
	case !strings.Contains(string(out), reason):
		return fmt.Errorf("director: the %s judgment failed without the engine's refusal", which)
	}
	after, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	// Proof may still arrive and move the snapshot. A judgment would move the state or a version.
	if after.state != before.state || after.version != before.version || after.plan != before.plan ||
		after.pendingSeq != before.pendingSeq {
		return fmt.Errorf("director: the delivery changed across the refused %s judgment", which)
	}
	return nil
}

// readClaim reads requirement id with its proof.
func readClaim(ctx context.Context, call Call, id string) (*orreryv1.DeliveryRequirement, error) {
	text, err := readPart(ctx, call, planGetArgs{Contract: ContractID, Part: "requirement", Key: id})
	if err != nil {
		return nil, err
	}
	var part struct {
		Delivery json.RawMessage `json:"delivery"`
	}
	claim := new(orreryv1.DeliveryRequirement)
	if json.Unmarshal([]byte(text), &part) != nil || protojson.Unmarshal(part.Delivery, claim) != nil ||
		claim.GetId() != id {
		return nil, fmt.Errorf("director: plan_get did not return the proof of %s", id)
	}
	return claim, nil
}

// holding returns the runs of claim's applicable proof that holds, each once.
func holding(claim *orreryv1.DeliveryRequirement) []string {
	var runs []string
	for _, p := range claim.GetEvidence() {
		if p.GetApplicable() && p.GetVerdict() == evidence.VerdictHolds && !slices.Contains(runs, p.GetRun()) {
			runs = append(runs, p.GetRun())
		}
	}
	return runs
}

// passing reads requirement id and returns its applicable holding runs. It refuses when none holds or any applicable
// run fails.
func passing(ctx context.Context, call Call, id string) ([]string, error) {
	claim, err := readClaim(ctx, call, id)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(claim.GetEvidence(), func(p *orreryv1.DeliveryProof) bool {
		return p.GetApplicable() && p.GetVerdict() == evidence.VerdictFails
	}) {
		return nil, fmt.Errorf("director: applicable proof shows %s fails when delivered", id)
	}
	runs := holding(claim)
	if len(runs) == 0 {
		return nil, fmt.Errorf("director: no applicable proof shows %s holds when delivered", id)
	}
	return runs, nil
}

// superseded returns a run of claim's proof from a candidate no applicable proof was taken at.
func superseded(claim *orreryv1.DeliveryRequirement) (string, error) {
	runs, revisions := map[string]bool{}, map[string]bool{}
	for _, p := range claim.GetEvidence() {
		if p.GetApplicable() {
			runs[p.GetRun()], revisions[p.GetRevision()] = true, true
		}
	}
	for _, p := range claim.GetEvidence() {
		if !p.GetApplicable() && p.GetRun() != "" && p.GetRevision() != "" && !runs[p.GetRun()] &&
			!revisions[p.GetRevision()] {
			return p.GetRun(), nil
		}
	}
	return "", fmt.Errorf("director: %s has no proof from an earlier candidate to cite", claim.GetId())
}
