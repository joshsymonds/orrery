package stage

import (
	"reflect"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// The decision the answer tests decide: decisionContract is proposed into stageDesign with decisionID open, which
// recommends decisionRecommendation and offers decisionOther as well.
const (
	decisionContract       = "contract-decision"
	decisionID             = "D1"
	decisionRecommendation = "Keep the scout"
	decisionOther          = "Drop the scout"
)

// answerTestDecisions returns the decisions the answer tests propose: decisionID, open, with decisionRecommendation.
func answerTestDecisions() []store.ContractDecision {
	return []store.ContractDecision{{
		ID: decisionID, Question: "Should the scout stay?", Options: []string{decisionRecommendation, decisionOther},
		Recommendation: decisionRecommendation, Reason: "The scout is cheap.", Row: "F1",
	}}
}

// proposeDecisionContract proposes decisionContract into stageDesign with decisions as its first version.
func proposeDecisionContract(t *testing.T, fx stageResearchFixture, decisions []store.ContractDecision) {
	t.Helper()
	if err := fx.store.ProposeContractInDesign(t.Context(), stageDesign, decisionContract, store.ContractVersion{
		Version: 1, Repository: "/repo", Title: "Contract decision", Care: "serious", Body: "{}",
		Decisions: decisions, Words: "Propose the contract", Writer: rowsSession, At: stageResearchNow().Unix(),
	}); err != nil {
		t.Fatalf("ProposeContractInDesign: %v", err)
	}
}

// answerDecisionAs answers msg through the service of fx, from the session header session, or from no session when
// session is "". It returns the reply AnswerDecision gives, or the error it returns.
func answerDecisionAs(
	t *testing.T,
	fx stageResearchFixture,
	session string,
	msg *v1.AnswerDecisionRequest,
) (*v1.AnswerDecisionResponse, error) {
	t.Helper()
	req := connect.NewRequest(msg)
	if session != "" {
		req.Header().Set(protocol.HeaderSession, session)
	}
	reply, err := fx.service.AnswerDecision(t.Context(), req)
	if err != nil {
		return nil, err
	}
	return reply.Msg, nil
}

// requireVersions fails t unless the contract decisionContract in the store of fx has want versions.
func requireVersions(t *testing.T, fx stageResearchFixture, want int) []store.ContractVersion {
	t.Helper()
	record, err := fx.store.Contract(t.Context(), decisionContract)
	if err != nil {
		t.Fatalf("Contract: %v", err)
	}
	if len(record.Versions) != want {
		t.Fatalf("contract has %d versions, want %d", len(record.Versions), want)
	}
	return record.Versions
}

func TestContractDecisionAnswerStageAnswersByWordsAsOwnerServe(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	proposeDecisionContract(t, fx, answerTestDecisions())

	reply, err := answerDecisionAs(t, fx, "", &v1.AnswerDecisionRequest{
		Contract: decisionContract, Decision: decisionID, Answer: decisionOther, Maker: ownerServe(),
	})
	if err != nil {
		t.Fatalf("AnswerDecision: %v", err)
	}
	if reply.GetVersion() != 2 || reply.GetAnswer() != decisionOther {
		t.Fatalf("AnswerDecision = %v, want the answer %q stored on version 2", reply, decisionOther)
	}
	versions := requireVersions(t, fx, 2)
	if got := versions[1].Decisions; len(got) != 1 || got[0].Answer != decisionOther || versions[1].Writer != "" {
		t.Fatalf("version 2 = %+v, want decision %s answered %q by the owner", versions[1], decisionID, decisionOther)
	}
	wantLog := []store.DesignLogLine{{
		Design: stageDesign, Seq: 1, At: stageResearchNow().Unix(), Maker: store.LogMakerOwner, What: "answered",
		IDs: []string{decisionContract, decisionID}, Words: decisionOther,
	}}
	if got := storedLog(t, fx); !reflect.DeepEqual(got, wantLog) {
		t.Fatalf("design log = %+v, want %+v", got, wantLog)
	}
}

func TestContractDecisionAnswerStageAcceptStoresRecommendation(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	proposeDecisionContract(t, fx, answerTestDecisions())

	reply, err := answerDecisionAs(t, fx, "", &v1.AnswerDecisionRequest{
		Contract: decisionContract, Decision: decisionID, Accept: true, Maker: ownerServe(),
	})
	if err != nil {
		t.Fatalf("AnswerDecision: %v", err)
	}
	if reply.GetAnswer() != decisionRecommendation {
		t.Fatalf("AnswerDecision answer = %q, want the recommendation %q", reply.GetAnswer(), decisionRecommendation)
	}
	versions := requireVersions(t, fx, 2)
	if got := versions[1].Decisions[0].Answer; got != decisionRecommendation {
		t.Fatalf("version 2 decision answer = %q, want the recommendation", got)
	}
	if log := storedLog(t, fx); len(log) != 1 || log[0].Words != decisionRecommendation {
		t.Fatalf("design log = %+v, want the answered line with the recommendation as its words", log)
	}
}

func TestContractDecisionAnswerStageRefusesInvalidAnswers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		msg  *v1.AnswerDecisionRequest
	}{
		{name: "accept with words", msg: &v1.AnswerDecisionRequest{
			Contract: decisionContract, Decision: decisionID, Accept: true, Answer: decisionOther,
		}},
		{name: "no accept and no words", msg: &v1.AnswerDecisionRequest{
			Contract: decisionContract, Decision: decisionID,
		}},
		{name: "no accept and blank words", msg: &v1.AnswerDecisionRequest{
			Contract: decisionContract, Decision: decisionID, Answer: " ",
		}},
		{name: "no contract", msg: &v1.AnswerDecisionRequest{Decision: decisionID, Answer: decisionOther}},
		{name: "no decision", msg: &v1.AnswerDecisionRequest{Contract: decisionContract, Answer: decisionOther}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := newStageResearchFixture(t)
			proposeDecisionContract(t, fx, answerTestDecisions())
			tc.msg.Maker = ownerServe()
			_, err := answerDecisionAs(t, fx, "", tc.msg)
			if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
				t.Fatalf("AnswerDecision code = %v, want %v (err %v)", code, connect.CodeInvalidArgument, err)
			}
			requireVersions(t, fx, 1)
			if log := storedLog(t, fx); len(log) != 0 {
				t.Fatalf("design log = %+v, want none after a refused answer", log)
			}
		})
	}
}

func TestContractDecisionAnswerStageRefusesAcceptWithoutRecommendation(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	decisions := answerTestDecisions()
	decisions[0].Recommendation = ""
	proposeDecisionContract(t, fx, decisions)

	_, err := answerDecisionAs(t, fx, "", &v1.AnswerDecisionRequest{
		Contract: decisionContract, Decision: decisionID, Accept: true, Maker: ownerServe(),
	})
	requireRefusal(t, "accept without a recommendation", err, connect.CodeInvalidArgument, "recommendation")
	requireVersions(t, fx, 1)
}

func TestContractDecisionAnswerStageNamesUnknownContractAndDecision(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		msg  *v1.AnswerDecisionRequest
	}{
		{name: "unknown contract", msg: &v1.AnswerDecisionRequest{
			Contract: "contract-missing", Decision: decisionID, Answer: decisionOther,
		}},
		{name: "unknown decision", msg: &v1.AnswerDecisionRequest{
			Contract: decisionContract, Decision: "D9", Answer: decisionOther,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := newStageResearchFixture(t)
			proposeDecisionContract(t, fx, answerTestDecisions())
			tc.msg.Maker = ownerServe()
			_, err := answerDecisionAs(t, fx, "", tc.msg)
			if code := connect.CodeOf(err); code != connect.CodeNotFound {
				t.Fatalf("AnswerDecision code = %v, want %v (err %v)", code, connect.CodeNotFound, err)
			}
			requireVersions(t, fx, 1)
		})
	}
}

func TestContractDecisionAnswerStageAnsweredDecisionIsFailedPrecondition(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	proposeDecisionContract(t, fx, answerTestDecisions())
	if _, err := answerDecisionAs(t, fx, "", &v1.AnswerDecisionRequest{
		Contract: decisionContract, Decision: decisionID, Answer: decisionRecommendation, Maker: ownerServe(),
	}); err != nil {
		t.Fatalf("first AnswerDecision: %v", err)
	}

	_, err := answerDecisionAs(t, fx, "", &v1.AnswerDecisionRequest{
		Contract: decisionContract, Decision: decisionID, Answer: decisionOther, Maker: ownerServe(),
	})
	requireRefusal(t, "second AnswerDecision", err, connect.CodeFailedPrecondition, decisionID)
	versions := requireVersions(t, fx, 2)
	if got := versions[1].Decisions[0].Answer; got != decisionRecommendation {
		t.Fatalf("decision answer = %q, want the first answer kept", got)
	}
}

func TestContractDecisionAnswerStageNotProposedIsFailedPrecondition(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	proposeDecisionContract(t, fx, answerTestDecisions())
	if err := fx.store.SetAsideContract(t.Context(), decisionContract, store.ContractChange{
		Words: "Set it aside.", At: stageResearchNow().Unix(),
	}); err != nil {
		t.Fatalf("SetAsideContract: %v", err)
	}

	_, err := answerDecisionAs(t, fx, "", &v1.AnswerDecisionRequest{
		Contract: decisionContract, Decision: decisionID, Answer: decisionOther, Maker: ownerServe(),
	})
	requireRefusal(t, "AnswerDecision of a set aside contract", err, connect.CodeFailedPrecondition, "state")
	requireVersions(t, fx, 1)
}

func TestContractDecisionAnswerStageOwnerServeRefusedFromSession(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedRowsSession(t, fx)
	proposeDecisionContract(t, fx, answerTestDecisions())

	_, err := answerDecisionAs(t, fx, rowsSession, &v1.AnswerDecisionRequest{
		Contract: decisionContract, Decision: decisionID, Answer: decisionOther, Maker: ownerServe(),
	})
	if code := connect.CodeOf(err); code != connect.CodePermissionDenied {
		t.Fatalf("owner_serve from a session: code = %v, want %v (err %v)", code, connect.CodePermissionDenied, err)
	}
	requireVersions(t, fx, 1)
}
