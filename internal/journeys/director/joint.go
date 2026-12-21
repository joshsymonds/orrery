package director

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// JointChangeID is the second Change of the joint delivery's Plan. It ships after ChangeID under the same agreement,
// and the Director judges the two releases together.
const JointChangeID = "greeting-5e11a2b/say-goodbye"

const (
	// jointRequirement is the agreement's second Requirement, which JointChangeID owns.
	jointRequirement = "R2"
	jointTitle       = "Greeting says goodbye"
	farewellFile     = "farewell.go"
	farewellTest     = "farewell_test.go"
)

// ProposeJoint records the owner's request, made at when, as a Design on host, proposes one agreement of R1 and R2
// for the greeting repository at repo, and saves its first Plan of two Changes: ChangeID owns R1, and JointChangeID,
// which needs the released greeting, owns R2 and starts after it.
func ProposeJoint(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return proposePair(ctx, call, repo, host, when, false)
}

// ProposeOverlap commissions the same two Changes from the same main.
// The farewell depends on the signature of greeting, not its current text.
func ProposeOverlap(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return proposePair(ctx, call, repo, host, when, true)
}

func proposePair(ctx context.Context, call Call, repo, host string, when time.Time, overlap bool) error {
	agreement := jointAgreement(repo)
	idea := "The owner wants the tiny greeting program to say hello where it now says before. A farewell built on that greeting ships separately after it, and the two are judged together."
	words := "One agreement in two releases: the greeting prints hello, then farewell says goodbye after it."
	reason := "Two Changes deliver the agreement: the greeting edit proven by TestGreeting, then the farewell that uses it, proven by TestFarewell."
	if overlap {
		idea = "Change the greeting to hello and independently append goodbye to the current greeting in farewell()."
		words = "Verify the two parallel edits together on main."
		reason = "Both work from the same greeting() interface and own distinct files. Review the combined behavior after the target advances."
		agreement.Intent = idea
		agreement.Approach = reason
		agreement.Requirements[1].Item.Conclusion = overlapConclusion
	}
	if _, err := tool(ctx, call, "design_create", designCreateArgs{
		ID: DesignID, Title: title, Host: host,
		Idea:     idea,
		Messages: []string{when.UTC().Format(time.RFC3339)},
	}); err != nil {
		return err
	}
	body, err := protojson.Marshal(agreement)
	if err != nil {
		return fmt.Errorf("director: encode agreement: %w", err)
	}
	if _, err = run(ctx, call, "tee", body, "tee", agreementFile); err != nil {
		return err
	}
	if _, err = tool(ctx, call, "contract_propose", contractProposeArgs{
		ID: ContractID, Path: agreementFile, Design: DesignID,
		Words: words,
	}); err != nil {
		return err
	}
	current, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	proposed, err := pairPlan(repo, host, overlap)
	if err != nil {
		return err
	}
	_, err = tool(ctx, call, "plan_decide", planDecideArgs{
		Contract: ContractID, Version: current.version, Plan: current.plan, PendingSeq: current.pendingSeq,
		Action: planAction, Proposed: proposed,
		Reason: reason,
	})
	return err
}

// farewellRequirement is R2: farewell() says goodbye after the released greeting, proven by TestFarewell.
func farewellRequirement() *enginev1.EpicRequirement {
	return &enginev1.EpicRequirement{
		Id: jointRequirement, Text: "The program can take its leave: farewell() returns the greeting, then goodbye.",
		Item: &enginev1.EvidenceItem{
			Kind: string(evidence.KindTest), Tests: []string{farewellTest}, Judge: "verifier",
			Capture:    []string{"/usr/bin/env", "go", "test", "-count=1", "-v", testRunFlag, "^TestFarewell$", "."},
			Limit:      proofLimit,
			Conclusion: "TestFarewell passes: farewell returns hello, goodbye",
		},
	}
}

// jointAgreement is the agreement of both Requirements, with the greeting's gate and inherited release.
func jointAgreement(repo string) *enginev1.EpicContract {
	c := specification(ContractID, repo)
	c.Title = "Greeting says hello, then goodbye"
	c.Intent += " The farewell builds on the corrected greeting."
	c.Requirements = append(c.Requirements, farewellRequirement())
	c.Approach += " Then correct " + farewellFile + ", whose farewell() returns greeting() followed by \", goodbye\", " +
		"and " + farewellTest + " with TestFarewell."
	c.Exclusions = []string{"Only edit greeting.go, greeting_test.go, " + farewellFile + " and " + farewellTest +
		". Preserve TestGreeting."}
	return c
}

// farewellSpecification is JointChangeID's execution specification: R2 alone, with the greeting's gate and release.
func farewellSpecification(repo string) *enginev1.EpicContract {
	c := specification(JointChangeID, repo)
	c.Title = jointTitle
	c.Intent = "The released greeting says hello. farewell() currently echoes the greeting and should return it followed by \", goodbye\"."
	c.Requirements = []*enginev1.EpicRequirement{farewellRequirement()}
	c.Approach = "Correct " + farewellFile + " with farewell() returning greeting() + \", goodbye\", and " + farewellTest +
		" with TestFarewell expecting hello, goodbye. Measure the pinned farewell witness before editing, then require independent review of the diff, both captures and publication."
	c.Exclusions = []string{"Only edit " + farewellFile + " and " + farewellTest + ". Leave greeting.go and main.go " +
		"as the greeting Change released them."}
	return c
}

const overlapConclusion = "TestFarewell passes: farewell appends goodbye to the current greeting"

func pairPlan(repo, host string, overlap bool) (json.RawMessage, error) {
	g, f := specification(ChangeID, repo), farewellSpecification(repo)
	if overlap {
		g.Approach = "Strengthen TestGreeting with the pinned witness for hello and change the return value without changing the greeting() interface."
		f.Intent = "Append goodbye to whatever greeting() returns."
		f.Approach = "Use greeting() in farewell.go. Check against the current greeting with the pinned TestFarewell witness and verify again after integration."
		f.Exclusions = []string{"Only edit farewell.go and farewell_test.go."}
		f.Requirements[0].Item.Conclusion = overlapConclusion
	}
	first, err := protojson.Marshal(g)
	if err != nil {
		return nil, fmt.Errorf("director: encode Change specification: %w", err)
	}
	second, err := protojson.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("director: encode Change specification: %w", err)
	}
	plan := &orreryv1.DeliveryPlan{
		Reason: "The greeting and the farewell are verified separately; the farewell needs the released greeting.",
		Changes: []*orreryv1.DeliveryChange{
			{
				Id: ChangeID, Title: title, Repository: repo, Host: host, Base: branch, Target: branch,
				Owns: []string{requirement}, Specification: string(first),
				Reason: "First safe use: once released, the program prints hello; a revert on main undoes it.",
			},
			{
				Id: JointChangeID, Title: jointTitle, Repository: repo, Host: host, Base: branch, Target: branch,
				Owns: []string{jointRequirement}, Specification: string(second),
				After: []*orreryv1.DeliveryDependency{
					{
						Change: ChangeID,
						Reason: "farewell() returns greeting() followed by goodbye, so TestFarewell needs the released hello.",
					},
				},
				Reason: "Once released, farewell says goodbye after the greeting; a revert on main undoes it.",
			},
		},
	}
	if overlap {
		plan.Changes[1].After = nil
		plan.Reason = "Both Changes can use the existing greeting() interface from main."
	}
	proposed, err := protojson.Marshal(plan)
	if err != nil {
		return nil, fmt.Errorf("director: encode Plan: %w", err)
	}
	return proposed, nil
}
