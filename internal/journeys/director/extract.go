package director

import (
	"context"
	"errors"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

const (
	RepairID     = "greeting-5e11a2b/check-nonempty"
	RepairTitle  = "Replace the vacuous TestNonempty assertion"
	RepairPrompt = Prompt + " Also make TestNonempty reject an empty greeting."
)

// ProposeRepair keeps both needs in the same acceptance. The repair does
// not need the new word, and the word does not need the test repair.
func ProposeRepair(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		c.Intent = RepairPrompt
		c.Approach += " Also correct TestNonempty in nonempty_test.go to reject an empty greeting."
		c.Exclusions = []string{"Only edit greeting.go, greeting_test.go and nonempty_test.go. Preserve TestGreeting."}
		return c
	})
}

func ExtractRepair(ctx context.Context, call Call, repo string) error {
	current, err := readSummary(ctx, call)
	if err != nil || current.version != 1 || current.plan != 1 || current.pendingSeq != 0 {
		return errors.New("repair request is not for the initial agreement")
	}
	body, err := readPart(ctx, call, planGetArgs{Contract: ContractID, Part: "body"})
	if err != nil || !strings.Contains(body, RepairPrompt) {
		return errors.New("missing original scope for the repair")
	}
	progress, err := tool(ctx, call, "plan_get", map[string]string{"part": "progress", "change": ChangeID})
	if err != nil || !strings.Contains(string(progress), ChangeID) ||
		!strings.Contains(string(progress), "model step starts") {
		return errors.New("missing live progress for the original Change")
	}
	c := specification(RepairID, repo)
	c.Title, c.Intent = RepairTitle, "TestNonempty must reject an empty greeting and accept either word."
	c.Exclusions = []string{"Only edit nonempty_test.go. Preserve TestGreeting."}
	c.Approach = "Prove that the vacuous assertion misses an empty greeting. Correct it and show both cases."
	req := c.Requirements[0]
	req.Text = c.Intent
	req.Item.Tests = []string{"nonempty_test.go"}
	req.Item.Capture = []string{envCommand, "go", "test", "-count=1", "-v", testRunFlag, "^TestNonempty$", "."}
	req.Item.Conclusion = c.Intent
	spec, err := protojson.Marshal(c)
	if err != nil {
		return err
	}
	const why = "The assertion can be corrected independently of the new word. Keep the original writer and proof."
	plan, err := protojson.Marshal(&v1.DeliveryPlan{Reason: why, Changes: []*v1.DeliveryChange{
		{Id: ChangeID},
		{Id: RepairID, Title: RepairTitle, Repository: repo, Host: "controller", Base: branch, Target: branch,
			Contributes: []string{requirement}, Specification: string(spec), Reason: why},
	}})
	if err != nil {
		return err
	}
	_, err = tool(
		ctx,
		call,
		"plan_decide",
		planDecideArgs{Contract: ContractID, Version: current.version, Plan: current.plan,
			Action: planAction, Reason: why, Proposed: plan},
	)
	return err
}
