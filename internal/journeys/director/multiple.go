package director

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// MultiplePrompt asks for two results the owner can check apart.
const MultiplePrompt = Prompt + " Also have one greeting ready before the first request."

const (
	readyRequirement     = "R2"
	multipleRequirements = 2
)

// CommissionMultiple assigns both accepted Requirements to one Engineer as one Change. Each has its own failing test.
// The passing control supports the contribution and stands in for neither.
func CommissionMultiple(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := commissionedGreeting(id, repo)
		c.Title = "Greeting says hello and is ready"
		c.Intent += " The owner also asked for one greeting to be ready before the first request. ready() returns 0."
		c.Requirements = append(c.Requirements, &enginev1.EpicRequirement{
			Id: readyRequirement, Text: "One greeting is ready before the first request: ready() returns 1.",
			Item: &enginev1.EvidenceItem{
				Kind: string(evidence.KindTest), Tests: []string{greetingTestPath}, Judge: proofJudge,
				Capture:    namedTestCapture("TestReady"),
				Limit:      proofLimit,
				Conclusion: "TestReady passes: ready returns 1",
			},
		})
		c.Approach += " Make ready() return 1, which TestReady expects. Keep recipient() working. Preserve all three tests."
		if c.Assignment != nil {
			c.Assignment.WriterReason = "Two constants and one example in a single file."
			c.Assignment.AdditionalEvidence = []*enginev1.EvidenceItem{nonEmptyControl()}
		}
		return c
	})
}

// JudgeMultiple judges each Requirement on its own applicable proof at the delivered revision.
func JudgeMultiple(ctx context.Context, call Call) error {
	current, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	if current.state != store.PhaseVerifying || current.snapshot == "" {
		return errors.New("director: the delivery is not verifying a shipped snapshot")
	}
	if current.requirements != multipleRequirements {
		return fmt.Errorf("director: delivery has %d Requirements, want %s and %s", current.requirements, requirement,
			readyRequirement)
	}
	greeted, err := passing(ctx, call, requirement)
	if err != nil {
		return err
	}
	prepared, err := passing(ctx, call, readyRequirement)
	if err != nil {
		return err
	}
	_, err = tool(ctx, call, "plan_decide", judgment(current,
		"The one released Change delivers both results at the delivered revision.",
		verdict{Requirement: requirement, Verdict: evidence.VerdictHolds, Runs: greeted,
			Reason: "TestGreeting passed at the delivered revision in each cited applicable run."},
		verdict{Requirement: readyRequirement, Verdict: evidence.VerdictHolds, Runs: prepared,
			Reason: "TestReady passed at the delivered revision."}))
	return err
}
