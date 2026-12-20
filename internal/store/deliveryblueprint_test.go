package store

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

const graphBlueprint = `"blueprints":[{"id":"display","revision":1,"title":"Output",
	"references":[{"path":"design/output.svg","commit":"1234567890123456789012345678901234567890"}],
	"clarifications":["Leave the count visible"],
	"scenarios":[{"id":"joined","stimulus":"Open both","expected":"Matching counts","requirements":["R7"],"ownerJudgment":true},
	{"id":"animation","open":"Timing undecided"}]}]`

func blueprintAgreement() string {
	return strings.TrimSuffix(graphAgreement, "}") + "," + graphBlueprint + "}"
}

func TestDeliveryBlueprintCoverage(t *testing.T) {
	t.Parallel()
	invalid := strings.Replace(blueprintAgreement(), `["R7"]`, `["R8"]`, 1)
	s := graphStoreWithAgreement(t, invalid)
	if _, err := s.DecideDelivery(
		t.Context(),
		graphProposal(),
		"director",
		"writer",
		epicCreated(),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("planned a scenario without a canonical requirement")
	}
	// A previously stored Plan must still pass the same checks at Begin.
	plan := graphProposal().Proposed
	plan.Version, plan.Revision = 1, 1
	proofMembership(t, s, &v1.DeliveryRecord{Contract: graphContractID, Plan: plan, Version: 1})
	begin := &v1.DeliveryDecideRequest{Contract: graphContractID, Version: 1, Plan: 1, Action: "begin", Reason: "Start"}
	if _, err := s.DecideDelivery(
		t.Context(),
		begin,
		MakerOwner,
		"",
		epicCreated(),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("began a saved plan with an unowned scenario")
	}
	if got := getGraph(
		t,
		s,
		&v1.DeliveryGetRequest{Design: graphDesignID},
	); got.AcceptedPlan != 0 ||
		len(got.Decisions) != 0 {
		t.Fatal("refusal left a decision")
	}
}

func TestDeliveryBlueprintAuthority(t *testing.T) {
	t.Parallel()
	body := blueprintAgreement()
	s := graphStoreWithAgreement(t, body)
	active := beginGraph(t, s)
	startGraphOrchestrator(t, s)
	changed := strings.Replace(body, `"revision":1`, `"revision":2`, 1)
	for _, tc := range []struct{ action, replacement string }{
		{"revise", graphAgreement},
		{"accept", strings.Replace(changed, "output.svg", "other.svg", 1)},
		{"revise", strings.Replace(changed, "/work/example", "/work/other", 1)},
		{"accept", strings.Replace(changed, "Leave the count visible", "Hide the count", 1)},
		{"revise", strings.Replace(changed, "Matching counts", "Any counts", 1)},
		{"accept", strings.Replace(changed, "true", "false", 1)},
		{"ask", strings.Replace(body, "Matching counts", "Any counts", 1)},
		{"ask", strings.Replace(changed, `["R7"]`, `["R8"]`, 1)},
	} {
		req := &v1.DeliveryDecideRequest{
			Contract: graphContractID,
			Version:  1,
			Plan:     1,
			Action:   tc.action,
			Reason:   "Change the demonstration",
			Body:     tc.replacement,
		}
		for _, role := range [][2]string{{"director", "writer"}, {"orchestrator", "step"}} {
			if _, err := s.DecideDelivery(
				t.Context(),
				req,
				role[0],
				role[1],
				runEndedAt(),
				nil,
				emptyDeliveryStage,
			); err == nil {
				t.Fatalf(
					"%s %s changed the accepted blueprint or proposed an invalid replacement: %s",
					role[0],
					tc.action,
					tc.replacement,
				)
			}
		}
	}
	if got := getGraph(t, s, &v1.DeliveryGetRequest{Design: graphDesignID}); !proto.Equal(got, active) {
		t.Fatal("refused changes affected the accepted plan")
	}
	edit := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "revise",
		Reason:   "Explain the implementation",
		Body:     strings.Replace(body, "Two repositories", "Two components", 1),
	}
	next := decideGraph(t, s, edit)
	if next.OwnerBody != body || next.Body != edit.Body || next.Version != 2 {
		t.Fatal("delegated implementation change lost the baseline")
	}
	update := strings.Replace(
		changed,
		`"open":"Timing undecided"`,
		`"stimulus":"Join","expected":"Fade in","requirements":["R3"]`,
		1,
	)
	update = strings.Replace(update, "output.svg", "revised.svg", 1)
	update = strings.Replace(update, "Leave the count visible", "Keep both counts visible", 1)
	ask := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  2,
		Plan:     2,
		Action:   "ask",
		Body:     update,
		Reason:   "Agree the fade now?",
	}
	pending := decideGraph(t, s, ask)
	if pending.Body != edit.Body || pending.PendingBody != update || pending.PendingSeq == 0 {
		t.Fatal("question did not preserve the proposed and effective versions")
	}
	answer := &v1.DeliveryDecideRequest{
		Contract:   graphContractID,
		Version:    2,
		Plan:       2,
		PendingSeq: pending.PendingSeq,
		Action:     "accept",
		Reason:     "Use the revised drawing",
	}
	settled, err := s.DecideDelivery(t.Context(), answer, MakerOwner, "", runEndedAt(), nil, emptyDeliveryStage)
	if err != nil || settled.GetOwnerBody() != update || settled.GetOwnerVersion() != 3 ||
		settled.GetPlan().GetRevision() != 3 {
		t.Fatalf("owner change: %v, %v", settled, err)
	}
	if got := getGraph(
		t,
		s,
		&v1.DeliveryGetRequest{Design: graphDesignID, Version: 1},
	); got.Body != body ||
		got.OwnerBody != body {
		t.Fatal("lost original open area or acceptance")
	}
	ask.Version, ask.Plan, ask.Body = 3, 3, body
	if _, err = s.DecideDelivery(
		t.Context(),
		ask,
		"director",
		"writer",
		runEndedAt(),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("allowed a revision rollback")
	}
}

func TestDeliveryBlueprintCannotShadowAgreement(t *testing.T) {
	t.Parallel()
	s := graphStoreWithAgreement(t, blueprintAgreement())
	req := graphProposal()
	second := req.Proposed.Changes[1]
	second.Specification = strings.TrimSuffix(second.Specification, "}") + "," +
		strings.Replace(graphBlueprint, "Matching counts", "Any counts", 1) + "}"
	if _, err := s.DecideDelivery(
		t.Context(),
		req,
		"director",
		"writer",
		epicCreated(),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("accepted a conflicting demonstration in a Change specification")
	}
}

func TestDeliveryBlueprintReintroduction(t *testing.T) {
	t.Parallel()
	s := graphStoreWithAgreement(t, blueprintAgreement())
	beginGraph(t, s)
	ask := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "ask",
		Body:     graphAgreement,
		Reason:   "Withdraw the display?",
	}
	pending := decideGraph(t, s, ask)
	answer := &v1.DeliveryDecideRequest{
		Contract:   graphContractID,
		Version:    1,
		Plan:       1,
		Action:     "accept",
		PendingSeq: pending.PendingSeq,
		Reason:     "Withdraw it",
	}
	if _, err := s.DecideDelivery(
		t.Context(),
		answer,
		MakerOwner,
		"",
		runEndedAt(),
		nil,
		emptyDeliveryStage,
	); err != nil {
		t.Fatal(err)
	}
	ask.Version, ask.Plan, ask.Body = 2, 2, blueprintAgreement()
	if _, err := s.DecideDelivery(
		t.Context(),
		ask,
		"director",
		"writer",
		runEndedAt(),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("reused an earlier revision after withdrawing the display")
	}
	ask.Body = strings.Replace(ask.Body, `"revision":1`, `"revision":2`, 1)
	decideGraph(t, s, ask)
}
