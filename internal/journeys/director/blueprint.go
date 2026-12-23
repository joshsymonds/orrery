package director

import (
	"context"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Terminal is the hand-authored example in the private project's initial commit.
func Terminal(commit string) *enginev1.DesignBlueprint {
	return &enginev1.DesignBlueprint{
		Id: "terminal", Title: "First launch", Revision: 1,
		References: []*enginev1.EvidenceSource{{Commit: commit, Path: "design/terminal.txt"}},
		Scenarios: []*enginev1.BlueprintScenario{
			{
				Id:           "print",
				Stimulus:     "Run greeting without arguments.",
				Expected:     "Match the demonstrated line, including punctuation.",
				Requirements: []string{requirement},
			},
			{Id: "color", Open: "Choose colors after trying a dark terminal."},
		},
		Clarifications: []string{"The shell prompt identifies the input. Only the next line is program output."},
	}
}

// ProposeTerminal keeps the example on the canonical agreement and projects the capture into the Change.
func ProposeTerminal(
	ctx context.Context,
	call Call,
	repo, host string,
	when time.Time,
	commit string,
	observe bool,
) error {
	return proposeTerminal(ctx, call, repo, host, when, commit, observe, false)
}

// CommissionTerminal leaves file discovery to the Engineer. Only the permission
// to extend the protected test is part of the agreement.
func CommissionTerminal(ctx context.Context, call Call, repo, host string, when time.Time, commit string) error {
	return proposeTerminal(ctx, call, repo, host, when, commit, false, true)
}

func proposeTerminal(
	ctx context.Context,
	call Call,
	repo, host string,
	when time.Time,
	commit string,
	observe, discover bool,
) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := commissionedGreeting(id, repo)
		if discover && c.Assignment != nil {
			c.Assignment.Files = nil
			c.Assignment.WriterReason = "Investigate the CLI and demonstrate the agreed output."
		}
		c.Requirements[0].Item.Artifacts = []string{"terminal.txt"}
		if id == ContractID {
			c.Blueprints = []*enginev1.DesignBlueprint{Terminal(commit)}
			c.Blueprints[0].Scenarios[0].OwnerJudgment = observe
		}
		return c
	})
}

// AskObservation submits a real pending question bound to the current evidence.
func AskObservation(ctx context.Context, call Call) error {
	current, err := readSummary(ctx, call)
	if err != nil {
		return err
	}
	_, err = tool(ctx, call, "plan_decide", planDecideArgs{
		Contract:   ContractID,
		Version:    current.version,
		Plan:       current.plan,
		PendingSeq: current.pendingSeq,
		Action:     "ask",
		Snapshot:   current.snapshot,
		Reason:     "Run the released greeting and compare it with the first launch example.",
	})
	return err
}
