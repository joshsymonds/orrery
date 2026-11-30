package server_test

import (
	"testing"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestAnswerSaysWhereServeStoresAndServesPlace(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDesignQuestion(t, st)
	clock := &sayClock{}
	clock.set(sayTime)
	client := designsClient(t, designsAnswerHandler(t, store.NewReader(path), serveSayStageEngine(t, st, clock)))

	if _, err := client.Answer(t.Context(), connect.NewRequest(&orreryv1.DesignsAnswerRequest{
		Design: designAnswerDesign, Question: 1, Answer: "Keep the scout", Place: store.PlacePhone,
	})); err != nil {
		t.Fatalf("Answer: %v", err)
	}

	stored, err := st.DesignQuestions(t.Context(), designAnswerDesign)
	if err != nil {
		t.Fatalf("DesignQuestions: %v", err)
	}
	if len(stored) != 1 || stored[0].Place != store.PlacePhone || stored[0].Maker.Kind != store.StageMakerOwnerServe {
		t.Fatalf("stored questions = %+v, want the answer made through serve and stored at the phone", stored)
	}

	get, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.DesignsGetRequest{Id: designAnswerDesign}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	questions := get.Msg.GetStage().GetQuestions()
	if len(questions) != 1 || questions[0].GetPlace() != store.PlacePhone {
		t.Fatalf("Get stage questions = %v, want the answer served at the phone", questions)
	}
}

func TestAnswerSaysWhereServeWithoutPlaceStoresNone(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDesignQuestion(t, st)
	clock := &sayClock{}
	clock.set(sayTime)
	client := designsClient(t, designsAnswerHandler(t, store.NewReader(path), serveSayStageEngine(t, st, clock)))

	// The owner said in the thread at the contract, and an older client answers without naming a place. The answer
	// takes no place from the thread, since it names no line.
	if _, err := client.Say(t.Context(), connect.NewRequest(&orreryv1.DesignsSayRequest{
		Design: designAnswerDesign, Question: 1, Words: sayWords, Place: store.PlaceContract,
	})); err != nil {
		t.Fatalf("Say: %v", err)
	}
	if _, err := client.Answer(t.Context(), connect.NewRequest(&orreryv1.DesignsAnswerRequest{
		Design: designAnswerDesign, Question: 1, Answer: "Keep the scout",
	})); err != nil {
		t.Fatalf("Answer: %v", err)
	}

	stored, err := st.DesignQuestions(t.Context(), designAnswerDesign)
	if err != nil {
		t.Fatalf("DesignQuestions: %v", err)
	}
	if len(stored) != 1 || stored[0].Place != "" {
		t.Fatalf("stored questions = %+v, want the answer stored with no place", stored)
	}

	get, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.DesignsGetRequest{Id: designAnswerDesign}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	questions := get.Msg.GetStage().GetQuestions()
	if len(questions) != 1 || questions[0].GetPlace() != "" {
		t.Fatalf("Get stage questions = %v, want the answer served with no place", questions)
	}
}

func TestAnswerSaysWhereServeSayStoresPlaceOnLine(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDesignQuestion(t, st)
	clock := &sayClock{}
	clock.set(sayTime)
	client := designsClient(t, designsAnswerHandler(t, store.NewReader(path), serveSayStageEngine(t, st, clock)))

	if _, err := client.Say(t.Context(), connect.NewRequest(&orreryv1.DesignsSayRequest{
		Design: designAnswerDesign, Question: 1, Words: sayWords, Place: store.PlaceContract,
	})); err != nil {
		t.Fatalf("Say: %v", err)
	}

	lines, err := st.DesignLog(t.Context(), designAnswerDesign)
	if err != nil {
		t.Fatalf("DesignLog: %v", err)
	}
	if len(lines) != 1 || lines[0].Place != store.PlaceContract {
		t.Fatalf("stored log = %+v, want the said line stored at the contract", lines)
	}

	get, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.DesignsGetRequest{Id: designAnswerDesign}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	log := get.Msg.GetLog()
	if len(log) != 1 || log[0].GetWhat() != "said" || log[0].GetPlace() != store.PlaceContract {
		t.Fatalf("Get log = %v, want the said line served at the contract", log)
	}
}
