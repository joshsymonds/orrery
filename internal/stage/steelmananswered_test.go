package stage

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/contracttext"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestStageSteelmanPacketGivesAnsweredDecisions checks that a pass's packet gives the tested contract's answered
// decisions after the contract, each with its answer and who gave it, so a pass reads what the owner has already
// decided: a decision the owner answered through serve names the owner, a decision the conversation answered for the
// owner names the conversation with its reason, and a decision whose answer was stored with the contract's text, with
// no answer call or row write, says no record names who gave it. The contract's own Decisions section still asks only
// the decision that is open.
func TestStageSteelmanPacketGivesAnsweredDecisions(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	seedRowsSession(t, fx)
	contract := steelmanFixtureContract(steelmanIDA, "Contract A")
	decisions := []store.ContractDecision{
		{ID: "D1", Question: "Which queue?", Options: []string{"fifo", "lifo"}, Recommendation: "fifo",
			Reason: "ordering", Row: "R1"},
		{ID: "D2", Question: "Which cap?", Options: []string{"10", "20"}, Recommendation: "10", Reason: "load",
			Row: "R2"},
		{ID: "D3", Question: "Keep the\nfixed limit?", Recommendation: "no", Reason: "the principle",
			Answer: "Yes,\nkeep it"},
		{ID: "D4", Question: "Which host?"},
	}
	if err := fx.store.ProposeContractInDesign(t.Context(), stageDesign, contract.GetId(), store.ContractVersion{
		Version: 1, Repository: contract.GetRepository(), Title: contract.GetTitle(), Care: contract.GetCare(),
		Body: steelmanBody(t, contract), Decisions: decisions, Words: "words", Writer: "conversation-one",
		At: stageResearchNow().Unix(),
	}); err != nil {
		t.Fatalf("ProposeContractInDesign: %v", err)
	}
	if _, err := answerDecisionAs(t, fx, "", &v1.AnswerDecisionRequest{
		Contract: contract.GetId(), Decision: "D2", Answer: "20",
		Maker: &v1.StageMaker{Kind: store.StageMakerOwnerServe},
	}); err != nil {
		t.Fatalf("AnswerDecision D2: %v", err)
	}
	if _, err := answerDecisionAs(t, fx, rowsSession, &v1.AnswerDecisionRequest{
		Contract: contract.GetId(), Decision: "D4", Answer: "the first", Maker: conversationMaker(),
	}); err != nil {
		t.Fatalf("AnswerDecision D4: %v", err)
	}

	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: contract.GetId()}); err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	open := []*v1.ContractDecision{{
		Id: "D1", Question: "Which queue?", Options: []string{"fifo", "lifo"}, Recommendation: "fifo",
		Reason: "ordering", Row: "R1",
	}}
	answered := "## Decisions already answered\n\n" +
		"- D2 Which cap? Options: 10, 20 (concerns R2)\n" +
		"  Answer: 20\n" +
		"  Answered by: the owner\n" +
		"- D3 Keep the fixed limit?\n" +
		"  Answer: Yes, keep it\n" +
		"  Answered by: no record names who gave this answer, which was stored with the contract's text\n" +
		"- D4 Which host?\n" +
		"  Answer: the first\n" +
		"  Answered by: the conversation, deciding for the owner: The owner decided\n"
	want := steelmanContract + discoveryContract + "Pass: discovery\n\n" +
		steelmanRepositories("- /repo (your working directory is a checkout of it): "+steelmanIDA) +
		contracttext.Render(contract, open) + "\n" + answered
	if len(fx.starter.starts) != 1 {
		t.Fatalf("starts = %d, want one discovery start", len(fx.starter.starts))
	}
	if got := fx.starter.starts[0].Prompt; got != want {
		t.Fatalf("the discovery prompt ends %q, want it to end %q",
			got[max(0, len(got)-len(answered)-80):], want[max(0, len(want)-len(answered)-80):])
	}
}

// TestStageSteelmanPacketNamesWhoWroteAnAnsweredRow checks that an answer a row write gave names the write's maker in
// the packet: the conversation deciding for the owner with its reason and delegation, the owner with the words the
// conversation quotes, the conversation on its own account for a session's write that names no maker, and the owner
// for a write through serve, which no session makes. A row written again with the same answer names both writers,
// oldest first, and a row whose write holds no answer is not listed.
func TestStageSteelmanPacketNamesWhoWroteAnAnsweredRow(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	seedRowsSession(t, fx)
	writes := []struct {
		session string
		write   *v1.WriteRowRequest
	}{
		{rowsSession, &v1.WriteRowRequest{
			Row: "repository", Value: `"/repo"`, Words: "Base it", Maker: conversationMaker(),
		}},
		{rowsSession, &v1.WriteRowRequest{
			Row: "D1", Value: `{"question":"Which cap?","options":["10","20"],"answer":"20"}`, Words: "Cap it",
			Maker: conversationMaker(),
		}},
		{rowsSession, &v1.WriteRowRequest{
			Row: "D1", Value: `{"question":"Which cap is it?","options":["10","20"],"answer":"20"}`, Words: "Reword",
		}},
		{rowsSession, &v1.WriteRowRequest{
			Row: "D2", Value: `{"question":"Keep the limit?","answer":"Keep it"}`, Words: "Keep it",
			Maker: &v1.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: "keep the limit, I want it"},
		}},
		{rowsSession, &v1.WriteRowRequest{
			Row: "D3", Value: `{"question":"Which host?","answer":"the first"}`, Words: "Pick the host",
		}},
		{rowsSession, &v1.WriteRowRequest{
			Row: "D4", Value: `{"question":"Which name?","recommendation":"short"}`, Words: "Ask the name",
		}},
		{"", &v1.WriteRowRequest{
			Row: "D5", Value: `{"question":"Which port?","answer":"8080"}`, Words: "Use 8080",
			Maker: &v1.StageMaker{Kind: store.StageMakerOwnerServe},
		}},
		{"", &v1.WriteRowRequest{
			Row: "D6", Value: `{"question":"Which zone?","answer":"the nearest"}`, Words: "The nearest",
		}},
	}
	for _, row := range writes {
		if _, err := writeRowFrom(t, fx, row.session, row.write); err != nil {
			t.Fatalf("WriteRow %s: %v", row.write.GetRow(), err)
		}
	}

	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{Contract: rowsContract}); err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	if len(fx.starter.starts) != 1 {
		t.Fatalf("starts = %d, want one discovery start", len(fx.starter.starts))
	}
	prompt := fx.starter.starts[0].Prompt
	answered := "## Decisions already answered\n\n" +
		"- D1 Which cap is it? Options: 10, 20\n" +
		"  Answer: 20\n" +
		"  Answered by: the conversation, deciding for the owner: The owner decided (delegation: Decide the rows); " +
		"then the conversation, on its own account\n" +
		"- D2 Keep the limit?\n" +
		"  Answer: Keep it\n" +
		"  Answered by: the owner, whose words the conversation quotes: \"keep the limit, I want it\"\n" +
		"- D3 Which host?\n" +
		"  Answer: the first\n" +
		"  Answered by: the conversation, on its own account\n" +
		"- D5 Which port?\n" +
		"  Answer: 8080\n" +
		"  Answered by: the owner\n" +
		"- D6 Which zone?\n" +
		"  Answer: the nearest\n" +
		"  Answered by: the owner\n"
	if !strings.HasSuffix(prompt, answered) {
		t.Fatalf("the discovery prompt ends %q, want it to end %q",
			prompt[max(0, len(prompt)-len(answered)-80):], answered)
	}
	if !strings.Contains(prompt, "| D4 Which name? | short |") {
		t.Errorf("the discovery prompt does not ask the open decision D4 in the contract's Decisions section")
	}
}
