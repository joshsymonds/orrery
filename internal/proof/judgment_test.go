package proof

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestProofJudgmentInterfaces(t *testing.T) {
	t.Run("context_page", func(t *testing.T) {
		req := &v1.ProofsGetRequest{
			Version: Version,
			Root:    &v1.ProofsGetRequest_Change{Change: "c"},
			Selector: &v1.ProofsGetRequest_Context{
				Context: &v1.ProofsGetRequest_ContextSelector{Section: "claims", Focus: "k"},
			},
		}
		page := &v1.ProofsGetResponse{
			Version:      Version,
			Snapshot:     "s",
			Continuation: "next",
			Context: &v1.ProofsGetResponse_ContextPage{
				Availability: v1.ProofRecord_OUTCOME_MIXED, Entries: []*v1.ProofsGetResponse_Entry{
					{
						Key:          "k",
						Availability: v1.ProofRecord_OUTCOME_SUCCEEDED,
						RelatedKeys:  []string{"base"},
						Consumer: &v1.ProofRecord_Consumer{
							Scope: &v1.ProofRecord_Scope{Change: "c", Candidate: "tip"},
						},
						Fact: &v1.ProofsGetResponse_Entry_Claim{
							Claim: &v1.ProofsGetResponse_Claim{Id: "R", Text: "exact\nclaim"},
						},
					},
				}},
		}
		got := new(v1.ProofsGetResponse)
		judgmentRoundTrip(t, page, got)
		if !ContextAnswered(req, got) || ContextAnswered(req, &v1.ProofsGetResponse{Version: Version}) {
			t.Fatal("context page presence lost")
		}
	})
	t.Run("consumer_slots", func(t *testing.T) {
		keys := map[string]bool{}
		for _, slot := range []*uint32{nil, proto.Uint32(0), proto.Uint32(1), proto.Uint32(2)} {
			receiver := &v1.ProofRecord_Consumer{Scope: &v1.ProofRecord_Scope{Change: "c"}, Task: "T1", Slot: slot}
			got := new(v1.ProofRecord_Verdicts)
			judgmentRoundTrip(t, &v1.ProofRecord_Verdicts{Receiver: receiver}, got)
			key, err := ConsumerKey(got.GetReceiver())
			if err != nil || keys[key] {
				t.Fatalf("lost slot presence or identity %v (%v)", receiver, err)
			}
			keys[key] = true
		}
	})
	t.Run("selection_and_review", testSelectionAndReview)
	t.Run("unknown_cost", func(t *testing.T) {
		entry := &v1.ProofsGetResponse_Entry{
			Fact: &v1.ProofsGetResponse_Entry_History{History: &v1.ProofsGetResponse_History{
				Cost: &v1.ProofRecord_Cost{CpuMicros: proto.Int64(0), MeasuredBy: "host"},
			}},
		}
		got := new(v1.ProofsGetResponse_Entry)
		judgmentRoundTrip(t, entry, got)
		cost := got.GetHistory().GetCost()
		if cost.CpuMicros == nil || cost.UsdMicros != nil || cost.ElapsedMicros != nil {
			t.Fatal(cost)
		}
	})
	t.Run("unavailable_reader", func(t *testing.T) {
		var reader Reader = Unavailable{}
		var selector Selector = Unavailable{}
		var reviewer WitnessReviewer = Unavailable{}
		if page, err := reader.ReadProofs(t.Context(), Access{}, nil); page != nil || !errors.Is(err, ErrUnavailable) {
			t.Fatal(page, err)
		}
		if choice, err := selector.Select(
			t.Context(),
			SelectionInput{},
		); choice != nil ||
			!errors.Is(err, ErrUnavailable) {
			t.Fatal(choice, err)
		}
		if result, err := reviewer.Review(
			t.Context(),
			ReviewInput{},
		); result != nil ||
			!errors.Is(err, ErrUnavailable) {
			t.Fatal(result, err)
		}
	})
}

func judgmentRoundTrip(t *testing.T, src, dst proto.Message) {
	t.Helper()
	data, err := proto.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	if err = proto.Unmarshal(data, dst); err != nil || !proto.Equal(src, dst) {
		t.Fatalf("round trip %v: %v (%v)", src, dst, err)
	}
}

type controlledJudge struct{}

func (controlledJudge) Select(_ context.Context, in SelectionInput) (*SelectionReturn, error) {
	return &SelectionReturn{Decision: &v1.ProofRecord_SelectionDecision{Dispositions: []*v1.ProofRecord_Disposition{{
		ObligationId: in.Obligations[0].GetId(), Action: "recover", Reason: "missing overlay",
	}}}, Recovery: []*v1.ProofRecord_Recovery{{AttemptId: in.Evidence[0].Observation.GetObservation().GetAttemptId()}}}, nil
}

func (controlledJudge) Review(_ context.Context, in ReviewInput) (*ReviewReturn, error) {
	a := in.Assertions[0]
	return &ReviewReturn{Verdicts: []*v1.ProofRecord_Verdicts{{
		Receiver:  a.Receiver,
		Execution: &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_FAILED, Reason: "nonzero exit"},
		Assertion: &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_SUCCEEDED, Reason: "expected red",
			ExpectationIds: []string{a.ExpectationID}, ObservationIds: []string{a.Observations[0].Observation.GetId()}},
	}}}, nil
}

func testSelectionAndReview(t *testing.T) {
	var selector Selector = controlledJudge{}
	var reviewer WitnessReviewer = controlledJudge{}
	observations := []RecordedObservation{
		{
			Observation: &Record{
				Id:      "obs",
				Payload: &v1.ProofRecord_Observation_{Observation: &v1.ProofRecord_Observation{AttemptId: "attempt"}},
			},
		},
	}
	selected, err := selector.Select(
		t.Context(),
		SelectionInput{Obligations: []*Record{{Id: "o"}}, Evidence: observations},
	)
	if err != nil || selected.Decision.GetDispositions()[0].GetObligationId() != "o" ||
		selected.Recovery[0].GetAttemptId() != "attempt" {
		t.Fatal(selected, err)
	}
	receiver := &v1.ProofRecord_Consumer{Slot: proto.Uint32(0), Phase: "red"}
	reviewed, err := reviewer.Review(
		t.Context(),
		ReviewInput{Assertions: []Assertion{{Receiver: receiver, ExpectationID: "e", Observations: observations}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	pair := new(v1.ProofRecord_Verdicts)
	judgmentRoundTrip(t, reviewed.Verdicts[0], pair)
	if !proto.Equal(pair.GetReceiver(), receiver) ||
		pair.GetExecution().GetOutcome() != v1.ProofRecord_OUTCOME_FAILED ||
		pair.GetAssertion().GetOutcome() != v1.ProofRecord_OUTCOME_SUCCEEDED ||
		pair.GetAssertion().GetObservationIds()[0] != "obs" ||
		pair.GetAssertion().GetExpectationIds()[0] != "e" {
		t.Fatal(pair)
	}
}
