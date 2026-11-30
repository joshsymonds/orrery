package stage

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestAnswerSaysWhereConversationAnswerKeepsSessionAndQuote(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedQuestionSession(t, fx)
	askQuestion(t, fx)
	const quote = "Keep the scout; it answers the question."
	got, err := answer(t, fx, questionSession, &v1.StageAnswerRequest{
		Question: 1, Answer: questionRecommendation, Place: store.PlaceContract,
		Maker: &v1.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: quote},
	})
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got.GetPlace() != store.PlaceContract || got.GetMaker().GetQuote() != quote {
		t.Fatalf("Answer = %v, want the contract place with the owner's quote", got)
	}
	stored := storedQuestions(t, fx)
	if len(stored) != 1 || stored[0].Answerer != questionSession || stored[0].Maker.Quote != quote ||
		stored[0].Place != store.PlaceContract {
		t.Fatalf("stored questions = %+v, want the answer from %s with its quote and place", stored, questionSession)
	}
}

func TestAnswerSaysWhereSettledFromSaidLineCarriesLinePlace(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	seedQuestionSession(t, fx)
	askQuestion(t, fx)
	said, err := sayInThread(t, fx, &v1.StageSayRequest{
		Design: stageDesign, Question: 1, Words: threadWords, Place: store.PlaceContract,
	})
	if err != nil {
		t.Fatalf("Say: %v", err)
	}

	// The request names the phone, but the answer settles from the said line, so it keeps the line's contract place.
	got, err := answer(t, fx, questionSession, &v1.StageAnswerRequest{
		Question: 1, Answer: questionRecommendation, Line: said.GetSeq(), Place: store.PlacePhone,
		Maker: &v1.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: threadWords},
	})
	if err != nil {
		t.Fatalf("Answer from the said line: %v", err)
	}
	if got.GetPlace() != store.PlaceContract {
		t.Fatalf("Answer place = %q, want the said line's place %q", got.GetPlace(), store.PlaceContract)
	}
	stored := storedQuestions(t, fx)
	if len(stored) != 1 || stored[0].Place != store.PlaceContract {
		t.Fatalf("stored questions = %+v, want the answer stored at the said line's place", stored)
	}
}

func TestAnswerSaysWhereGetStageLogShowsSaidPlace(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	askQuestion(t, fx)
	if _, err := sayInThread(t, fx, &v1.StageSayRequest{
		Design: stageDesign, Question: 1, Words: threadWords, Place: store.PlaceDesign,
	}); err != nil {
		t.Fatalf("Say: %v", err)
	}

	// The asked line is seq 1 and holds no place, and the said line after it is seq 2 and holds its place.
	log := ledgerStage(t, fx).GetLog()
	if len(log) != 2 || log[0].GetPlace() != "" {
		t.Fatalf("GetStage log = %v, want the asked line with no place and one said line", log)
	}
	if said := log[1]; said.GetWhat() != "said" || said.GetPlace() != store.PlaceDesign {
		t.Fatalf("GetStage said line = %v, want it served at the design place", said)
	}
}

func TestAnswerSaysWhereUnknownPlaceRefused(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	askQuestion(t, fx)
	before := len(storedLog(t, fx))
	_, err := answer(t, fx, "", &v1.StageAnswerRequest{
		Question: 1, Answer: questionRecommendation, Maker: ownerServe(), Place: "email",
	})
	if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
		t.Fatalf("Answer code = %v, want %v (err %v)", code, connect.CodeInvalidArgument, err)
	}
	if !strings.Contains(err.Error(), "place") {
		t.Fatalf("Answer error = %v, want it to name the place", err)
	}
	if stored := storedQuestions(t, fx); len(stored) != 1 || !stored[0].Answered.IsZero() {
		t.Fatalf("stored questions = %+v, want the question still open", stored)
	}
	if after := len(storedLog(t, fx)); after != before {
		t.Fatalf("log has %d lines after a refused Answer, want %d", after, before)
	}
}
